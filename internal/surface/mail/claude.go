package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ClaudeAdapter delivers into a running Claude Code session over its inbox
// socket, the path Anthropic documents for "a script or hook to post into a
// session".
//
// The documented part is the socket itself, its CLAUDE_CODE_MESSAGING_SOCKET
// export, and that an auth line is optional on macOS and Linux. The frame
// format and the session registry (<config>/sessions/<pid>.json) are not
// documented. They follow what
// github.com/PeterSR/claude-code-socket-transport read out of Claude Code
// v2.1.233 and moltenbits/sideband confirmed on v2.1.263. They are Claude Code
// internals with no compatibility promise, so every failure here is soft: the
// message stays queued with the reason.
type ClaudeAdapter struct {
	// ConfigDir is $CLAUDE_CONFIG_DIR, or ~/.claude.
	ConfigDir string
	// Timeout bounds one send, from dial to the receiver closing. Zero is 5s.
	Timeout time.Duration
}

// ClaudeConfigDir resolves Claude Code's config directory.
func ClaudeConfigDir(getenv func(string) string) (string, error) {
	if d := getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

type claudeSession struct {
	PID        int    `json:"pid"`
	SessionID  string `json:"sessionId"`
	CWD        string `json:"cwd"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	WaitingFor string `json:"waitingFor"`
	Socket     string `json:"messagingSocketPath"`
	Kind       string `json:"kind"`
}

type claudeContent struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type claudeFrame struct {
	MsgV     int           `json:"msgV"`
	MsgID    string        `json:"msg_id"`
	Type     string        `json:"type"`
	Message  claudeContent `json:"message"`
	Priority string        `json:"priority,omitempty"`
}

// claudeSentLimit is what a posted frame leaves open. A bypass-mode session
// without crossSessionInbound "accept" held one for 27 minutes with nothing
// written back (forgectl#1194).
const claudeSentLimit = "; claude does not report whether it shows, holds or drops it"

const claudeProbeTimeout = 250 * time.Millisecond

// Deliver posts text as a user frame. The frame carries no session_id: on
// 2.1.289 a frame stamped with any id but the receiver's current one is
// dropped without a word, and a /clear between the registry read and the post
// changes that id, while an unstamped frame reaches whatever session owns the
// socket (spike S1).
//
// Claude Code writes nothing back on the socket, so "posted" means the
// harness took the frame, not that the model read it.
func (a ClaudeAdapter) Deliver(ctx context.Context, w Worker, m Message, text string) (string, error) {
	s, err := a.resolve(ctx, w)
	if err != nil {
		return "", err
	}
	frame := claudeFrame{
		MsgV:     1,
		MsgID:    m.ID,
		Type:     "user",
		Message:  claudeContent{Role: "user", Content: text},
		Priority: string(m.Priority),
	}
	if err := a.post(ctx, s.Socket, frame); err != nil {
		return "", err
	}
	if s.PID > 0 {
		return fmt.Sprintf("posted to claude pid %d%s", s.PID, claudeSentLimit), nil
	}
	return "posted to claude inbox" + claudeSentLimit, nil
}

// State maps the registry's status: busy and shell are busy, waiting means the
// session is blocked on the operator (a permission prompt, a question).
func (a ClaudeAdapter) State(ctx context.Context, w Worker) (WorkerState, error) {
	s, err := a.resolve(ctx, w)
	if err != nil {
		if IsRetryable(err) {
			return StateAbsent, nil
		}
		return StateUnknown, err
	}
	switch s.Status {
	case "idle":
		return StateIdle, nil
	case "busy", "shell":
		return StateBusy, nil
	case "waiting":
		return StateWaiting, nil
	}
	return StateUnknown, nil
}

// resolve finds the live session for a worker: the socket the roster already
// knows, else, for a worker, the live registry entry whose cwd is the
// worker's worktree and whose name is the worker's. The name is required even when only one
// session is live there: an operator's own session opened in the worktree
// before the worker registers must not take the worker's mail.
//
// A worker's recorded socket is passed over when nothing answers on it (the
// session was restarted) or when the registry gives it to a session with
// another name in another directory (the path was reused).
func (a ClaudeAdapter) resolve(ctx context.Context, w Worker) (claudeSession, error) {
	sessions, err := a.sessions()
	if err != nil {
		return claudeSession{}, NotReady("read claude session registry: %v", err)
	}
	if w.Socket != "" {
		known := claudeSession{Socket: w.Socket}
		listed, reused := false, false
		for _, s := range sessions {
			if samePath(s.Socket, w.Socket) {
				known, listed = s, true
				reused = !w.Coordinator && s.Name != w.Name && !samePath(s.CWD, w.Worktree)
				break
			}
		}
		switch {
		case w.Coordinator && listed:
			return known, nil
		case !reused && probe(ctx, w.Socket, claudeProbeTimeout):
			return known, nil
		case w.Coordinator:
			return claudeSession{}, NotReady("claude inbox %s is not answering", w.Socket)
		}
	}

	want, err := canonicalPath(w.Worktree)
	if err != nil {
		return claudeSession{}, NotReady("worktree %s: %v", w.Worktree, err)
	}
	var live []claudeSession
	for _, s := range sessions {
		got, err := canonicalPath(s.CWD)
		if err != nil || got != want {
			continue
		}
		if !probe(ctx, s.Socket, claudeProbeTimeout) {
			continue
		}
		live = append(live, s)
	}
	var named []claudeSession
	for _, s := range live {
		if s.Name == w.Name {
			named = append(named, s)
		}
	}
	switch len(named) {
	case 0:
		if len(live) > 0 {
			return claudeSession{}, NotReady("%d live claude session(s) in %s, none named %s yet", len(live), w.Worktree, quoteTrunc(w.Name))
		}
		return claudeSession{}, NotReady("no live claude session in %s yet", w.Worktree)
	case 1:
		return named[0], nil
	}
	return claudeSession{}, fmt.Errorf("%d live claude sessions in %s are all named %s", len(named), w.Worktree, quoteTrunc(w.Name))
}

func (a ClaudeAdapter) sessions() ([]claudeSession, error) {
	dir := filepath.Join(a.ConfigDir, "sessions")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []claudeSession
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // G304: a registry entry ReadDir listed under the Claude config dir
		if err != nil {
			continue
		}
		var s claudeSession
		if json.Unmarshal(data, &s) != nil || s.Socket == "" {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

// post writes one frame, half-closes, and waits for the receiver to close its
// side.
//
// It sends no auth line. The documented token (CLAUDE_CODE_MESSAGING_TOKEN) is
// for a session's own child posting back to that session, and on macOS and
// Linux the line is optional. Replaying a token read out of the receiver's
// own files could pass forgectl off as the receiver's child, the one class of
// sender Claude Code delivers without applying its inbound controls. forgectl
// instead relies on the worker profile setting crossSessionInbound to accept,
// and on the receiver's own rules everywhere else.
func (a ClaudeAdapter) post(ctx context.Context, socket string, frame claudeFrame) error {
	timeout := a.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	var buf bytes.Buffer
	// termsafe:allow-raw-json an inbox socket frame; the receiving harness renders it, not a terminal
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(frame); err != nil {
		return err
	}
	if buf.Len() > maxRecord {
		return fmt.Errorf("frame is %d bytes, over the inbox's 1 MiB line cap", buf.Len())
	}

	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return NotReady("dial claude inbox %s: %v", socket, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(buf.Bytes()); err != nil {
		return NotReady("write claude inbox %s: %v", socket, err)
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	_, _ = io.Copy(io.Discard, conn)
	return nil
}

// probe reports whether something accepts connections on a unix socket.
func probe(ctx context.Context, socket string, timeout time.Duration) bool {
	if socket == "" {
		return false
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// canonicalPath makes two spellings of one directory compare equal, including
// macOS's /var and /private/var.
func canonicalPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return resolved, nil
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, errA := canonicalPath(a)
	cb, errB := canonicalPath(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ca == cb
}

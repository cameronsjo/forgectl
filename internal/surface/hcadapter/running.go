package hcadapter

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// Every hc command starts a core when none answers its selection (measured on
// hc 0.1.15), and hc has no option that stops it. A core started by a read or a
// close has none of the worker's terminals, so the adapter ForWorker returns
// looks for a listening core before it runs hc at all (forgectl#1448).

var (
	// ErrCoreNotRunning reports that the hc core a worker was launched on is
	// not running. It says nothing about whether the worker's terminal exists.
	ErrCoreNotRunning = errors.New("hc: the core this worker was launched on is not running, and forgectl did not start one; start it with hc server status, then try again")
	// ErrCoreElsewhere reports that the worker's core is running, but this
	// environment selects another one, which is not.
	ErrCoreElsewhere = errors.New("hc: the core this worker was launched on is running, but this environment selects another that is not; run this with the HC_SOCKET, XDG paths and HOME the worker was launched under")
)

// CoreDown returns ErrCoreNotRunning or ErrCoreElsewhere when err is one, and
// nil otherwise. A backend.StartCause renders only its class, so a caller that
// reports one asks here for the reason.
func CoreDown(err error) error {
	for _, down := range []error{ErrCoreNotRunning, ErrCoreElsewhere} {
		if errors.Is(err, down) {
			return down
		}
	}
	return nil
}

// coreGuard is what ForWorker knows about the worker's core.
type coreGuard struct {
	// socket is where the worker's core listened at launch, or "" for a row
	// that records none.
	socket string
	// selection is the SelectionDigest the launch recorded, or "".
	selection string
}

// ForWorker is a copy of the adapter for one worker that never starts a core:
// its WorkerScreen, WorkerPromptScreen, WorkerStatus, SendBrief, PressEscape,
// TerminalID, Probe and Close run hc only while a core listens for this
// environment, and otherwise fail with ErrCoreNotRunning or ErrCoreElsewhere.
// socket and selection are what the launch recorded (ListeningSocket and
// SelectionDigest); either may be "" for a row from before it was recorded.
//
// The check is a connect, so a core that exits between it and the hc call that
// follows can still be started by that call.
func (a *Adapter) ForWorker(socket, selection string) *Adapter {
	b := *a
	b.guard = &coreGuard{socket: socket, selection: selection}
	return &b
}

// checkCore refuses, before any hc call, when the call would start a core.
func (a *Adapter) checkCore(ctx context.Context) error {
	if a.guard == nil {
		return nil
	}
	recorded := a.recordedCoreAnswers(ctx)
	switch {
	case recorded && a.guard.selection == a.selection:
		// This environment reaches the core the socket belongs to, whether or
		// not its path is one SocketCandidates knows.
		return nil
	case CoreAnswers(ctx, a.getenv):
		// Which core this is, locate settles by its id. The recorded socket
		// may be gone while the same core listens elsewhere: hc 0.1.23 moved
		// it, and a core keeps its id across an update.
		return nil
	case recorded:
		return ErrCoreElsewhere
	}
	return ErrCoreNotRunning
}

// recordedCoreAnswers reports whether a core listens on the socket the launch
// recorded.
func (a *Adapter) recordedCoreAnswers(ctx context.Context) bool {
	return a.guard != nil && a.guard.socket != "" && socketAnswers(ctx, a.guard.socket)
}

// otherCore is the cause for a core whose id is not the reference's. When the
// worker's own core is known to be down, that is the reason to give: the core
// that answered is some other one.
func (a *Adapter) otherCore(ctx context.Context) (locateState, backend.StartCause) {
	if a.guard != nil && a.guard.socket != "" && !a.recordedCoreAnswers(ctx) {
		return locateUnreadable, backend.NewStartCause(backend.FailureUnavailable, ErrCoreNotRunning)
	}
	return locateMismatch, backend.NewStartCause(backend.FailureIdentityMismatch,
		errors.New("the hc core is not the one this reference was taken on"))
}

// maxSocketPathLen bounds a socket path worth recording; a unix socket path is
// about 100 bytes at most.
const maxSocketPathLen = 1024

// ListeningSocket is the socket the hc core getenv selects is listening on, or
// "" when none is found, without running hc. A launch records it for ForWorker.
//
// It takes HC_TERMINAL_SOCKET only when that socket is the selected session's,
// because forgectl drops the variable from its own hc calls and another
// session's core answering there says nothing about this one. It comes last:
// the other candidates are the paths those calls look at.
func ListeningSocket(ctx context.Context, getenv func(string) string) string {
	session := defaultSession
	if s := getenv("HC_SESSION"); s != "" {
		session = s
	}
	without := func(key string) string {
		if key == "HC_TERMINAL_SOCKET" {
			return ""
		}
		return getenv(key)
	}
	candidates := SocketCandidates(without)
	if sock := getenv("HC_TERMINAL_SOCKET"); filepath.Base(sock) == session+".sock" {
		candidates = append(candidates, SocketCandidates(getenv)...)
	}
	for _, p := range candidates {
		if len(p) <= maxSocketPathLen && filepath.IsAbs(p) && socketAnswers(ctx, p) {
			return p
		}
	}
	return ""
}

// CoreAnswers reports whether an hc core is listening for the selection getenv
// makes, without running hc: every hc command starts a core when none runs, so
// a read-only caller asks this first. It connects, so the socket a crashed core
// left behind is not a core.
//
// False means "no core was found", which is not proof that no terminal runs.
func CoreAnswers(ctx context.Context, getenv func(string) string) bool {
	return ListeningSocket(ctx, getenv) != ""
}

// socketAnswers reports whether path is a unix socket something listens on.
func socketAnswers(ctx context.Context, path string) bool {
	if fi, err := os.Stat(path); err != nil || fi.Mode().Type() != fs.ModeSocket {
		return false
	}
	conn, err := (&net.Dialer{Timeout: coreDialTimeout}).DialContext(ctx, "unix", path)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// coreDialTimeout bounds one connect to a local socket.
const coreDialTimeout = 500 * time.Millisecond

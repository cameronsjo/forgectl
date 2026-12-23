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
	// ErrCoreNotRunning reports that nothing listens where the hc core a worker
	// was launched on should. It says nothing about whether the worker's terminal exists.
	ErrCoreNotRunning = errors.New("hc: the core this worker was launched on is not running where forgectl looked, and forgectl did not start one; run hc server status in the environment the worker was launched from, or set HC_SOCKET to its socket")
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
	case findSocket(ctx, asHcSees(a.getenv)) != "":
		// Which core this is, locate settles by its id. The recorded socket
		// may be gone while the same core listens elsewhere: hc 0.1.23 moved
		// it, and a core keeps its id across an update. The caller's
		// HC_TERMINAL_SOCKET is no evidence here: hc never sees it, so it can
		// name another core while hc starts one at this environment's paths.
		return nil
	case ctx.Err() != nil:
		return ctx.Err() // the connects were cut short, so they prove nothing
	case recorded:
		return ErrCoreElsewhere
	}
	return ErrCoreNotRunning
}

// coreCause classifies a checkCore refusal.
func coreCause(err error) backend.StartCause {
	switch {
	case errors.Is(err, context.Canceled):
		return backend.NewStartCause(backend.FailureCanceled, err)
	case errors.Is(err, context.DeadlineExceeded):
		return backend.NewStartCause(backend.FailureTimeout, err)
	}
	return backend.NewStartCause(backend.FailureUnavailable, err)
}

// recordedCoreAnswers reports whether a core listens on the socket the launch
// recorded.
func (a *Adapter) recordedCoreAnswers(ctx context.Context) bool {
	return a.guard.socket != "" && socketAnswers(ctx, a.guard.socket)
}

// otherCore is the cause for a core whose id is not the reference's. When this
// environment is not the launch's and the worker's own socket is quiet, the
// reason to give is that the worker's core is down: the core that answered is
// some other one. Under the launch's own environment it is a mismatch, such as
// a core whose state was wiped.
func (a *Adapter) otherCore(ctx context.Context) (locateState, backend.StartCause) {
	if g := a.guard; g != nil && g.socket != "" && g.selection != a.selection && !a.recordedCoreAnswers(ctx) && ctx.Err() == nil {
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
// The paths asHcSees leaves out, the launcher's HC_TERMINAL_SOCKET among them,
// are the last resort, for a layout SocketCandidates does not know. Taken that way it may name another
// core of the same session name, and the worker's verbs could then still start
// one, as they did before the guard.
func ListeningSocket(ctx context.Context, getenv func(string) string) string {
	p := findSocket(ctx, asHcSees(getenv))
	if p == "" {
		p = findSocket(ctx, getenv)
	}
	if len(p) > maxSocketPathLen || !filepath.IsAbs(p) {
		return ""
	}
	return p
}

// CoreAnswers reports whether an hc core is listening for the selection getenv
// makes, without running hc: every hc command starts a core when none runs, so
// a read-only caller asks this first. It connects, so the socket a crashed core
// left behind is not a core.
//
// False means "no core was found", which is not proof that no terminal runs.
func CoreAnswers(ctx context.Context, getenv func(string) string) bool {
	return findSocket(ctx, getenv) != ""
}

// asHcSees is getenv narrowed to what decides where forgectl's own hc calls
// look: no HC_TERMINAL_SOCKET, which they drop, and no HOME when XDG_STATE_HOME
// is set, which hc uses in its place. A core elsewhere is no reason to think hc
// will not start one. With XDG_RUNTIME_DIR set, both it and the state home
// count, because which one hc uses changed between 0.1.15 and 0.1.23.
func asHcSees(getenv func(string) string) func(string) string {
	return func(key string) string {
		if key == "HC_TERMINAL_SOCKET" || (key == "HOME" && getenv("XDG_STATE_HOME") != "") {
			return ""
		}
		return getenv(key)
	}
}

// findSocket is the first of getenv's SocketCandidates something listens on, or
// "". It takes HC_TERMINAL_SOCKET only when that socket is the selected
// session's: another session's core answering there says nothing about this one.
func findSocket(ctx context.Context, getenv func(string) string) string {
	session := defaultSession
	if s := getenv("HC_SESSION"); s != "" {
		session = s
	}
	if filepath.Base(getenv("HC_TERMINAL_SOCKET")) != session+".sock" {
		all := getenv
		getenv = func(key string) string {
			if key == "HC_TERMINAL_SOCKET" {
				return ""
			}
			return all(key)
		}
	}
	for _, p := range SocketCandidates(getenv) {
		if socketAnswers(ctx, p) {
			return p
		}
	}
	return ""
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

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/events"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/surface"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// workerMail ties a worker to the Claude session that launches it, so
// `forgectl surface send coordinator` in the worker reaches that session. A
// nil *workerMail is a launch with no coordinator to message; its methods do
// nothing.
//
// debt: a ledger holds one entry per worker name, so two live workers of one
// name in different repos share it and the coordinator reaches only the
// newer; key entries by repo too when coordinators message workers routinely.
type workerMail struct {
	ledger      string
	name        string
	coordinator mail.Worker
	// self is the absolute path of this forgectl, which the worker's turn
	// hook runs.
	self string
	// launch is this launch's id, on the roster row and in the worker's
	// environment.
	launch string
	// owner is the launching session's id, or "" when it is unknown. The
	// worker's transitions go to that session's event feed.
	owner string
}

// checkWorkerMailName refuses a worker name the mail roster reserves: the
// coordinator's own, and forgectl's as the sender of notices. It applies to
// every launch, so whether a name works does not depend on who launches it.
func checkWorkerMailName(name string) error {
	if err := mail.ValidateName(name); err != nil {
		return WithExitCode(fmt.Errorf("--name: %w", err), exitUsage)
	}
	if name == mail.CoordinatorName {
		return WithExitCode(fmt.Errorf("--name: %q is reserved for the session that launches workers; pick another name", name), exitUsage)
	}
	return nil
}

// resolveWorkerMail finds the launching session's mail ledger. It writes
// nothing. A launcher that is not a Claude session has no inbox to reach, so
// it returns nil; any other failure is a note on warn and nil, because a
// worker can do its task without messaging.
func resolveWorkerMail(name, self string, warn io.Writer) *workerMail {
	m, err := newWorkerMail(name, os.Getenv)
	if err != nil {
		if !errors.Is(err, mail.ErrNoLedger) {
			noteWorkerMail(warn, err)
		}
		return nil
	}
	m.self = self
	return m
}

func newWorkerMail(name string, getenv func(string) string) (*workerMail, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	coordinator, err := mail.CoordinatorSelf(mail.CoordinatorName, cwd, getenv)
	if err != nil {
		return nil, err
	}
	base, err := config.LaunchUsageBase()
	if err != nil {
		return nil, err
	}
	ledger, err := mail.LedgerDir(filepath.Join(base, "forgectl"), getenv)
	if err != nil {
		return nil, err
	}
	owner := getenv(claudeSessionIDEnv)
	if !events.ValidSession(owner) {
		owner = ""
	}
	return &workerMail{ledger: ledger, name: name, coordinator: coordinator, launch: mail.NewLaunchID(), owner: owner}, nil
}

// env is what the worker needs to find the ledger and name itself in it.
func (m *workerMail) env() map[string]string {
	if m == nil {
		return nil
	}
	env := map[string]string{mail.EnvLedger: m.ledger, mail.EnvWorker: m.name, mail.EnvLaunch: m.launch}
	if m.self != "" {
		env[mail.EnvBin] = m.self
	}
	return env
}

// turnHook is the command a claude worker's turn hooks run. It names this
// forgectl by absolute path, because an older one first on the worker's PATH
// fails every report (forgectl#1193). A path that cannot be quoted for a
// shell is a note on warn and no hook: the worker still sends and receives,
// and only idle notices are missing.
func (m *workerMail) turnHook(warn io.Writer) string {
	if m == nil || m.self == "" {
		return ""
	}
	bin, err := surface.Quote(m.self)
	if err != nil {
		_, _ = fmt.Fprintln(warn, "forgectl: note: this worker will not report its turns, so send --watch gets no notice from it: "+termsafe.SafeLineMax(err.Error(), 300))
		return ""
	}
	return bin + " surface event --harness claude"
}

// noteForgectlOnPath warns when the forgectl a worker's shell would run is not
// this one. The worker replies with a bare `forgectl surface send`, so an
// older copy first on its PATH fails the reply (forgectl#1193).
func (m *workerMail) noteForgectlOnPath(env []string, warn io.Writer) {
	if m == nil || m.self == "" {
		return
	}
	found := forgectlOnPath(envValue(env, "PATH"))
	if found == "" {
		_, _ = fmt.Fprintln(warn, "forgectl: note: no forgectl is on this worker's PATH, so it cannot run surface send")
		return
	}
	a, errA := os.Stat(found)
	b, errB := os.Stat(m.self)
	if errA != nil || errB != nil || os.SameFile(a, b) {
		return
	}
	_, _ = fmt.Fprintf(warn, "forgectl: note: this worker's shell runs %s, not this forgectl (%s); if that one is older, the worker's surface send can fail\n", safePath(found), safePath(m.self))
}

// forgectlOnPath is the forgectl a shell with this PATH runs, or "". Relative
// entries are skipped: they depend on where the shell is.
func forgectlOnPath(path string) string {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, "forgectl")
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// register records the launcher and the worker in the ledger's roster. A
// failure is a note on warn: the worker still starts, and only its sends fail.
func (m *workerMail) register(inv launch.Invocation, warn io.Writer) {
	if m == nil {
		return
	}
	w := mail.Worker{Name: m.name, Harness: mail.Harness(inv.Harness), Worktree: inv.CWD, Launch: m.launch, OwnerSession: m.owner}
	if err := mail.RegisterLaunch(m.ledger, m.coordinator, w, time.Now()); err != nil {
		noteWorkerMail(warn, err)
	}
}

func noteWorkerMail(warn io.Writer, err error) {
	_, _ = fmt.Fprintln(warn, "forgectl: note: this worker cannot message its coordinator with surface send: "+termsafe.SafeLineMax(err.Error(), 300))
}

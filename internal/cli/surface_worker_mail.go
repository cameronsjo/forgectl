package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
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
func resolveWorkerMail(name string, warn io.Writer) *workerMail {
	m, err := newWorkerMail(name, os.Getenv)
	if err != nil {
		if !errors.Is(err, mail.ErrNoLedger) {
			noteWorkerMail(warn, err)
		}
		return nil
	}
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
	return &workerMail{ledger: ledger, name: name, coordinator: coordinator}, nil
}

// env is what the worker needs to find the ledger and name itself in it.
func (m *workerMail) env() map[string]string {
	if m == nil {
		return nil
	}
	return map[string]string{mail.EnvLedger: m.ledger, mail.EnvWorker: m.name}
}

// register records the launcher and the worker in the ledger's roster. A
// failure is a note on warn: the worker still starts, and only its sends fail.
func (m *workerMail) register(inv launch.Invocation, warn io.Writer) {
	if m == nil {
		return
	}
	w := mail.Worker{Name: m.name, Harness: mail.Harness(inv.Harness), Worktree: inv.CWD}
	if err := mail.RegisterLaunch(m.ledger, m.coordinator, w, time.Now()); err != nil {
		noteWorkerMail(warn, err)
	}
}

func noteWorkerMail(warn io.Writer, err error) {
	_, _ = fmt.Fprintln(warn, "forgectl: note: this worker cannot message its coordinator with surface send: "+termsafe.SafeLineMax(err.Error(), 300))
}

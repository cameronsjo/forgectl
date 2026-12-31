package cli

import (
	"path/filepath"
	"slices"
	"time"

	"github.com/cameronsjo/forgectl/internal/events"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
)

// This file writes a worker's transitions to the event feed of the Claude
// session that launched it, so that session hears of them without polling
// (forgectl#1613). The worker's name and its owner both come from the roster
// row the launch wrote. Nothing the worker printed reaches the feed: its
// report only picks which of three fixed kinds is written.

// claudeSessionIDEnv is the session id Claude Code gives its Bash commands.
const claudeSessionIDEnv = "CLAUDE_CODE_SESSION_ID"

// workerTransition is the event kind a turn event makes, or "" for none. A row
// with no owner has no feed to write to, so it makes none.
//
// A report counts once, by its brief's marker, so a later turn that repeats
// it is not a second finish. Idle is news only when the worker was not idle:
// a Stop hook that sends the worker on makes a second Stop with no prompt
// between them. Every wait is news, because two dialogs can open in one turn
// with no event in between.
func workerTransition(before, after mail.Worker) string {
	if after.Coordinator || after.OwnerSession == "" {
		return ""
	}
	switch after.State {
	case mail.StateWaiting:
		return events.KindWorkerBlocked
	case mail.StateIdle:
		if !slices.Equal(after.Reported, before.Reported) {
			return events.KindWorkerDone
		}
		if before.State != mail.StateIdle {
			return events.KindWorkerIdle
		}
	case mail.StateBusy, mail.StateUnknown, mail.StateAbsent:
	}
	return ""
}

// writeOwedEvents writes the events w's row owes its owner's feed, oldest
// first, and takes each off the row once the feed has it. It stops at the
// first failure, which leaves the rest for the next hook event or the worker's
// exit. A process killed between the two writes leaves an event owed that the
// feed already has: a repeat is better than a coordinator that never hears.
func writeOwedEvents(ledger string, w mail.Worker) error {
	for _, owed := range w.Owed {
		if err := recordWorkerEvent(ledger, w, owed.Kind); err != nil {
			return err
		}
		err := mail.FileRoster{Dir: ledger}.Update(w.Name, func(row *mail.Worker) error {
			row.Owed = slices.DeleteFunc(row.Owed, func(o mail.OwedEvent) bool { return o.ID == owed.ID })
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// recordWorkerEvent writes one event to the feed of w's owner. A row with no
// owner writes none.
func recordWorkerEvent(ledger string, w mail.Worker, kind string) error {
	if w.Coordinator || w.OwnerSession == "" {
		return nil
	}
	// The ledger is <state>/mail/<key> under the coordinator's state
	// directory. The worker's own XDG_STATE_HOME can name another one, whose
	// feeds the coordinator never reads.
	state := filepath.Dir(filepath.Dir(ledger))
	_, err := events.NewStore(state).RecordWorker(time.Now(), w.OwnerSession, kind, w.Name)
	return err
}

// Exit codes of a harness that someone ended from outside: SIGHUP (its
// terminal was closed) and SIGTERM, in the shell's 128+n form.
const (
	exitHangup     = 129
	exitTerminated = 143
)

// workerExitKind is the event kind a worker's program ending makes, or "" for
// none. exit 0 and 130 are a clean finish, as `surface wait` reads them, unless
// the worker was waiting: quitting at a dialog or a failed turn finishes
// nothing. A terminal someone closed is not news to the coordinator, which is
// who closes them, and neither is the end of a worker whose latest turn
// reported.
func workerExitKind(w mail.Worker, code int) string {
	switch {
	case code == exitHangup, code == exitTerminated:
		return ""
	case w.ReportedLast:
		return ""
	case w.State == mail.StateWaiting:
		return events.KindWorkerBlocked
	case code == 0, code == ExitCancelled:
		return events.KindWorkerDone
	}
	return events.KindWorkerBlocked
}

// workerExitWait bounds noteWorkerExit, so a held lock cannot keep a finished
// worker's terminal open.
const workerExitWait = 5 * time.Second

// noteWorkerExit records that a worker's program ended, after any event the
// worker's hooks still owed. env is the environment
// the launch built for it and exitErr is reap's result. A harness that is not
// a worker with a coordinator records nothing. It is best effort and silent:
// the trampoline's stderr is the terminal manager's pane.
func noteWorkerExit(env []string, exitErr error) {
	ledger, name := envValue(env, mail.EnvLedger), envValue(env, mail.EnvWorker)
	if !filepath.IsAbs(ledger) || name == "" {
		return
	}
	code := 0
	if exitErr != nil {
		code = ExitCode(exitErr) // which reads nil as 1
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w, err := mail.FileRoster{Dir: ledger}.Get(name)
		if err != nil || w.Launch != envValue(env, mail.EnvLaunch) {
			return
		}
		_ = writeOwedEvents(ledger, w)
		if kind := workerExitKind(w, code); kind != "" {
			_ = recordWorkerEvent(ledger, w, kind)
		}
	}()
	select {
	case <-done:
	case <-time.After(workerExitWait):
	}
}

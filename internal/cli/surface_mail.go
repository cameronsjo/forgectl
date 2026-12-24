package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// mailExitQueued is send's "in the mailbox, not delivered yet": a later flush
// retries it. It is the repo's try-again-later code, outside the ADR-0015
// table like desk watch's deadline.
const mailExitQueued = deskExitTempFail

// maxBodyInput bounds how much of a file or stdin send reads. The policy cap
// (32 KiB) is what refuses an oversized body; this only stops a mistaken
// `@/dev/zero` from reading forever before the policy can say so.
const maxBodyInput = 1 << 20

// mailSession is one ledger's mail service and who the caller is in it.
type mailSession struct {
	svc    *mail.Service
	ledger string
	getenv func(string) string
}

// self is the caller's roster name: FORGECTL_WORKER, else the coordinator.
func (s *mailSession) self() (string, error) {
	return mail.SelfName(s.svc.Roster, s.getenv)
}

// openMailSession finds the caller's ledger and wires the adapters. It is a
// variable so tests can hand the verbs a service over a temp ledger and fake
// adapters.
var openMailSession = defaultMailSession

func defaultMailSession(deps module.Deps, getenv func(string) string) (*mailSession, error) {
	base, err := config.LaunchUsageBase()
	if err != nil {
		return nil, err
	}
	ledger, err := mail.LedgerDir(filepath.Join(base, "forgectl"), getenv)
	if err != nil {
		return nil, err
	}
	claudeDir, err := mail.ClaudeConfigDir(getenv)
	if err != nil {
		return nil, err
	}
	// No pane adapter yet: the pane driver is the herdr worker verbs from
	// #536, so a pane worker's message fails with "no adapter" until then.
	adapters := map[mail.Harness]mail.Adapter{
		mail.HarnessClaude: mail.ClaudeAdapter{ConfigDir: claudeDir},
		mail.HarnessCodex:  mail.CodexAdapter{Runner: deps.Runner},
		mail.HarnessPi:     mail.PiAdapter{},
	}
	return &mailSession{
		svc: &mail.Service{
			Box:      mail.Mailbox{Dir: ledger},
			Roster:   mail.FileRoster{Dir: ledger},
			Adapters: adapters,
			Policy:   mail.DefaultPolicy(),
		},
		ledger: ledger,
		getenv: getenv,
	}, nil
}

// mailError gives a mail error its ADR-0015 class, terminal-safe: mail errors
// quote names and details that came from other agents. A malformed or unknown
// name, a missing ledger or sender, and a body the policy will never take are
// the caller's to fix; a peer-to-peer block is a safety rule. Anything else (a
// rate limit, a duplicate, a lock or mailbox error) failed.
func mailError(err error) error {
	class := classFailed
	switch {
	case errors.Is(err, mail.ErrPeerBlocked):
		class = classRefused
	case errors.Is(err, mail.ErrBadName), errors.Is(err, mail.ErrUnknownWorker),
		errors.Is(err, mail.ErrNoLedger), errors.Is(err, mail.ErrNoSelf),
		errors.Is(err, mail.ErrEmptyBody), errors.Is(err, mail.ErrTooLarge):
		class = classUsage
	}
	return WithExitCode(termsafe.Error(err), classExit(class))
}

// mailUsage tags err as a call the caller can fix.
func mailUsage(err error) error {
	return WithExitCode(termsafe.Error(err), classExit(classUsage))
}

func newSurfaceSendCmd(deps module.Deps) *cobra.Command {
	var (
		priority string
		text     string
		file     string
		watch    bool
		asJSON   bool
	)
	hasFlagBody := func(cmd *cobra.Command) bool {
		return cmd.Flags().Changed("text") || cmd.Flags().Changed("file")
	}
	cmd := &cobra.Command{
		Use:   "send <to> <text|@file|->",
		Short: "Send a message to the coordinator or a worker, whatever harness it runs",
		Long: `send hands a message to another agent in this coordinator's ledger:
a Claude Code worker through its inbox socket, a Codex worker through
codex queue, a pi worker through the forgectl extension.

The text is the second argument, @path to read a file, or - for stdin.
--text is never read as a file or stdin, so use it for text that may start
with @ or a dash. --file reads a file, or - for stdin. Each replaces the
second argument.

The sender is $FORGECTL_WORKER in a worker forgectl launched, else the
coordinator. Workers message the coordinator and the coordinator messages
any worker.

The recipient sees a header saying the text came from another agent, not
the operator, so it can never approve anything.

"sent" means the recipient's harness took the message. It does not mean the
agent read it, and forgectl cannot tell:

  claude  may hold the message for approval in its own window, or drop it,
          and reports neither. A bypass-mode session holds it unless its
          settings have crossSessionInbound set to "accept".
  codex   stores a message for a thread whose TUI has quit, and delivers it
          when the thread is resumed.
  pi      its forgectl extension accepted the message; pi may not have
          read it yet.

So do not resend a sent message only because no answer came. Ask for a reply
in the text if you need to know. A coordinator can also look at a worker's
screen with forgectl surface read <name>.

send first retries anything already queued. A message the recipient's
harness cannot take yet stays queued and later verbs retry it. So does one
for a Codex worker that may have moved to another thread, as /new does,
until a turn ends on the thread forgectl knows. If the worker did move,
relaunch it and resend: a relaunch fails what was queued for the old one.

Delivery is at least once. If forgectl hands a message over and then cannot
record that (a full disk, a kill), the message is still queued and a later
verb delivers it again, with the same id in its header.

Exit codes: 0 sent (taken by the harness, not proof it was read),
75 queued (not delivered yet; a later verb retries it), 1 failed (a delivery
that failed for good, a rate limit, a duplicate), 2 usage (a bad
call, an unknown or malformed name, no ledger here, an empty or oversized
body), 4 refused (worker-to-worker messages are off).
A --watch that does not register is a warning on stderr, not a new code.`,
		Example: `  forgectl surface send coordinator "tests pass on the branch"
  forgectl surface send coordinator --text '@alice asked for a rebase'
  forgectl surface send pi-2 --file notes.md --priority later
  git diff | forgectl surface send codex-1 - --watch`,
		Args: func(cmd *cobra.Command, args []string) error {
			if !hasFlagBody(cmd) {
				return cobra.ExactArgs(2)(cmd, args)
			}
			if len(args) == 2 || (cmd.Flags().Changed("text") && cmd.Flags().Changed("file")) {
				return errors.New("give the message once: as the second argument, --text or --file")
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		// A refusal or a queued exit is an outcome, not a usage mistake, and
		// --json must stay the only thing on stdout.
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			pri, err := mail.ParsePriority(priority)
			if err != nil {
				return mailUsage(err)
			}
			var body string
			switch {
			case cmd.Flags().Changed("text"):
				body = text
			case cmd.Flags().Changed("file"):
				body, err = readMailFile(file, cmd.InOrStdin())
			default:
				body, err = readMailBody(args[1], cmd.InOrStdin())
			}
			if err != nil {
				return mailUsage(err)
			}
			return runSurfaceSend(cmd, deps, os.Getenv, args[0], body, pri, watch, asJSON)
		},
	}
	cmd.Flags().StringVar(&priority, "priority", "next", "where it lands in the recipient's queue: now, next or later")
	cmd.Flags().StringVar(&text, "text", "", "the message, never read as a file or stdin (a leading @ or - is text)")
	cmd.Flags().StringVar(&file, "file", "", "read the message from this file, or - for stdin")
	cmd.Flags().BoolVar(&watch, "watch", false, "also get one notice from forgectl when the recipient next goes idle")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

// sendResult is send's --json shape.
type sendResult struct {
	ID       string `json:"id"`
	To       string `json:"to"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Watching bool   `json:"watching,omitempty"`
}

func runSurfaceSend(cmd *cobra.Command, deps module.Deps, getenv func(string) string, to, body string, pri mail.Priority, watch, asJSON bool) error {
	sess, err := openMailSession(deps, getenv)
	if err != nil {
		return mailError(err)
	}
	self, err := sess.self()
	if err != nil {
		return mailError(err)
	}
	ctx := cmd.Context()
	if _, err := sess.svc.Flush(ctx); err != nil {
		return mailError(fmt.Errorf("flush the queue first: %w", err))
	}
	res, err := sess.svc.Send(ctx, self, to, body, pri)
	if err != nil {
		return mailError(err)
	}
	out := sendResult{ID: res.ID, To: to, Status: string(res.Status), Detail: res.Detail}
	var watchErr error
	if watch && res.Status != mail.StatusFailed {
		if watchErr = sess.svc.Watch(to, self); watchErr == nil {
			out.Watching = true
		}
	}

	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), out); err != nil {
			return err
		}
	} else {
		verb := map[mail.Status]string{mail.StatusSent: "sent", mail.StatusQueued: "queued", mail.StatusFailed: "failed"}[res.Status]
		line := fmt.Sprintf("%s %s to %s", verb, res.ID, to)
		if res.Detail != "" {
			line += ": " + res.Detail
		}
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), safeText(line)); err != nil {
			return err
		}
	}

	// The message's status decides the exit; a watch that did not register
	// is only a warning, so a sent message never reads as a failed one.
	if watchErr != nil {
		if _, err := fmt.Fprintln(cmd.ErrOrStderr(), safeText(fmt.Sprintf("warning: message %s is %s, but --watch did not register: %v", res.ID, res.Status, watchErr))); err != nil {
			return err
		}
	}
	switch res.Status {
	case mail.StatusFailed:
		return WithExitCode(fmt.Errorf("message %s to %s failed", res.ID, safeLabel(to)), classExit(classFailed))
	case mail.StatusQueued:
		return newSilentCodedError(mailExitQueued)
	}
	return nil
}

// readMailBody resolves send's second argument: literal text, @path, or - for
// stdin.
func readMailBody(source string, stdin io.Reader) (string, error) {
	switch {
	case source == "-":
		return readMailFile("-", stdin)
	case strings.HasPrefix(source, "@") && len(source) > 1:
		return readMailFile(source[1:], stdin)
	}
	return source, nil
}

// readMailFile reads a message from path, or from stdin for -. Reads stop at
// maxBodyInput; the policy cap does the refusing.
func readMailFile(path string, stdin io.Reader) (string, error) {
	r := stdin
	if path != "-" {
		f, err := os.Open(path) //nolint:gosec // G304: the caller names the file to send
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBodyInput+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxBodyInput {
		return "", fmt.Errorf("message body is over %d bytes", maxBodyInput)
	}
	return string(data), nil
}

func newSurfaceInboxCmd(deps module.Deps) *cobra.Command {
	var (
		all    bool
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "inbox [name]",
		Short: "Show messages to and from an agent, and where each one is",
		Long: `inbox lists the messages in this coordinator's ledger that a name sent
or received, oldest first, with each one's status: queued, sent, failed or
expired. The name defaults to the caller; --all lists every message.

  queued   the harness has not taken it yet; a later verb retries it
  sent     the harness took it. Not proof the agent read it: Claude Code can
           hold or drop a message, and Codex keeps one for a TUI that quit
  failed   it will not be retried
  expired  it stayed queued too long; forgectl queues its sender a notice

--json's detail says how a sent message was handed over, and what its
harness does not report.

It only reads. Run flush, or any send, to retry what is queued.`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			if all && name != "" {
				return mailUsage(errors.New("--all lists every message; drop the name or the flag"))
			}
			return runSurfaceInbox(cmd, deps, os.Getenv, name, all, asJSON)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "list every message in the ledger")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the messages as JSON")
	return cmd
}

// inboxMessage is one message in inbox's --json shape.
type inboxMessage struct {
	ID        string    `json:"id"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Priority  string    `json:"priority"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail,omitempty"`
	Attempts  int       `json:"attempts"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Body      string    `json:"body"`
}

// inboxReport is inbox's --json shape. Ledger and Name make the inferred
// context printable (ADR-0008 rule 4): which ledger the environment selected
// and whose messages these are.
type inboxReport struct {
	Ledger   string         `json:"ledger"`
	Name     string         `json:"name,omitempty"`
	Messages []inboxMessage `json:"messages"`
}

func runSurfaceInbox(cmd *cobra.Command, deps module.Deps, getenv func(string) string, name string, all, asJSON bool) error {
	sess, err := openMailSession(deps, getenv)
	if err != nil {
		return mailError(err)
	}
	// A worker reads only its own messages. Like SelfName's refusals this is
	// a courtesy, not a boundary: the mailbox is a file the worker's user
	// owns.
	if getenv(mail.EnvWorker) != "" || getenv(mail.EnvDrainWorker) != "" {
		self, err := sess.self()
		if err != nil {
			return mailError(err)
		}
		if all || (name != "" && name != self) {
			return mailUsage(errors.New("a worker reads only its own messages: run inbox with no name"))
		}
		name = self
	}
	if !all && name == "" {
		if name, err = sess.self(); err != nil {
			return mailError(err)
		}
	}
	if name != "" {
		if err := mail.ValidateName(name); err != nil {
			return mailError(err)
		}
	}
	entries, err := sess.svc.Messages(func(e mail.Entry) bool {
		return all || e.Msg.From == name || e.Msg.To == name
	})
	if err != nil {
		return mailError(err)
	}

	report := inboxReport{Ledger: sess.ledger, Name: name, Messages: make([]inboxMessage, 0, len(entries))}
	for _, e := range entries {
		report.Messages = append(report.Messages, inboxMessage{
			ID: e.Msg.ID, From: e.Msg.From, To: e.Msg.To, Priority: string(e.Msg.Priority),
			Status: string(e.Status), Detail: e.Detail, Attempts: e.Attempts,
			CreatedAt: e.Msg.CreatedAt, UpdatedAt: e.UpdatedAt, Body: e.Msg.Body,
		})
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), report)
	}
	out := cmd.OutOrStdout()
	if len(report.Messages) == 0 {
		_, err := fmt.Fprintln(out, "no messages")
		return err
	}
	for _, m := range report.Messages {
		first, _, _ := strings.Cut(strings.TrimSpace(m.Body), "\n")
		line := fmt.Sprintf("%s  %-7s  %s -> %s  %s", m.CreatedAt.Local().Format("15:04:05"), m.Status, m.From, m.To, first)
		if m.Detail != "" && m.Status != string(mail.StatusSent) {
			line += "  (" + m.Detail + ")"
		}
		if _, err := fmt.Fprintln(out, termsafe.SafeLineMax(line, 200)); err != nil {
			return err
		}
	}
	return nil
}

func newSurfaceFlushCmd(deps module.Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "flush",
		Short: "Retry queued messages that are due and expire the stale ones",
		Long: `flush retries every queued message whose backoff has passed, fails
one that reached its attempt cap, and expires one older than the TTL,
sending its sender a notice. There is no daemon: send, event and flush
are what move the queue. Its sent count is messages a harness took, not
messages read (see forgectl surface send --help).

Exit 0 means the flush ran. A message still queued afterwards is counted,
not an error.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSurfaceFlush(cmd, deps, os.Getenv, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the counts as JSON")
	return cmd
}

// flushReport is flush's --json shape.
type flushReport struct {
	Sent     int `json:"sent"`
	Requeued int `json:"requeued"`
	Failed   int `json:"failed"`
	Expired  int `json:"expired"`
	// Skipped counts mailbox lines that could not be read.
	Skipped int `json:"skipped"`
}

func runSurfaceFlush(cmd *cobra.Command, deps module.Deps, getenv func(string) string, asJSON bool) error {
	sess, err := openMailSession(deps, getenv)
	if err != nil {
		return mailError(err)
	}
	rep, err := sess.svc.Flush(cmd.Context())
	if err != nil {
		return mailError(err)
	}
	out := flushReport{Sent: rep.Sent, Requeued: rep.Requeued, Failed: rep.Failed, Expired: rep.Expired, Skipped: rep.Skipped}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), out)
	}
	line := fmt.Sprintf("sent %d, still queued %d, failed %d, expired %d", out.Sent, out.Requeued, out.Failed, out.Expired)
	if out.Skipped > 0 {
		line += fmt.Sprintf(", %d unreadable mailbox lines skipped", out.Skipped)
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), line)
	return err
}

func newSurfaceEventCmd(deps module.Deps) *cobra.Command {
	var (
		harness string
		state   string
		asJSON  bool
	)
	cmd := &cobra.Command{
		Use:   "event --harness claude|codex|pi [payload]",
		Short: "Record a worker's turn boundary (called by harness hooks)",
		Long: `event is what each harness's own turn hook runs: Claude Code's Stop,
UserPromptSubmit, StopFailure and Notification hooks, Codex's notify program, and the forgectl pi
extension. surface launch sets the Claude Code hooks on a worker it starts
from a Claude session; nothing sets the other two yet. It records the
worker's state, a Codex thread id or a Claude worker's inbox socket, sends
the one-shot --watch notices, and flushes the queue when the worker goes
idle. The harness waits for it, so that flush sends notices first and starts
no delivery after 5 seconds; the rest stays queued. An event from an earlier
worker of the same name is ignored.

It also writes the worker's transition to the event feed of the session that
launched it (forgectl events feed): worker.done when the turn's final
message ends with a new REPORT line or its last paragraph starts with one,
worker.idle when a turn ends without one, and worker.blocked when a dialog waits or an API error
ended the turn. A transition whose feed write failed is written by the next
event or the worker's exit.

  claude  reads the hook's JSON from stdin (or the payload argument)
  codex   reads the notify JSON codex passes as the last argument
  pi      takes --state idle|busy|waiting

A payload that is not a turn boundary is ignored. A Codex turn on a thread
other than the worker's marks the worker detached, which holds messages to
it, and is otherwise ignored. event prints nothing
without --json, because Claude Code adds a UserPromptSubmit hook's stdout
to the prompt. It exits 0 or 1, never 2: exit 2 from a Claude Code hook
blocks the stop or erases the prompt.`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			payload := ""
			if len(args) == 1 {
				payload = args[0]
			}
			return runSurfaceEvent(cmd, deps, os.Getenv, harness, state, payload, asJSON)
		},
	}
	cmd.Flags().StringVar(&harness, "harness", "", "the harness reporting: claude, codex or pi (required)")
	cmd.Flags().StringVar(&state, "state", "", "the new state, for pi: idle, busy or waiting")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print what was recorded as JSON")
	return cmd
}

// eventResult is event's --json shape. Ignored is set, with the rest empty,
// for a payload that is not a turn boundary.
type eventResult struct {
	Worker   string   `json:"worker,omitempty"`
	State    string   `json:"state,omitempty"`
	ThreadID string   `json:"thread_id,omitempty"`
	Notified []string `json:"notified,omitempty"`
	Ignored  string   `json:"ignored,omitempty"`
}

func runSurfaceEvent(cmd *cobra.Command, deps module.Deps, getenv func(string) string, harness, stateFlag, payload string, asJSON bool) error {
	var (
		st       mail.WorkerState
		threadID string
		report   string
		parseErr error
	)
	switch mail.Harness(harness) {
	case mail.HarnessClaude, mail.HarnessCodex:
		if stateFlag != "" {
			return fmt.Errorf("--state is for pi; %s reports its state in the payload", harness)
		}
		data := []byte(payload)
		if payload == "" {
			if mail.Harness(harness) == mail.HarnessCodex {
				return errors.New("codex passes its notify JSON as the last argument; none was given")
			}
			var err error
			if data, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxBodyInput)); err != nil {
				return fmt.Errorf("read the hook payload: %w", err)
			}
		}
		if mail.Harness(harness) == mail.HarnessClaude {
			st, parseErr = mail.ParseClaudeHook(data)
		} else {
			st, threadID, parseErr = mail.ParseCodexNotify(data)
		}
		if parseErr == nil && st == mail.StateIdle {
			report = mail.ReportMarker(data)
		}
	case mail.HarnessPi:
		if payload != "" {
			return errors.New("pi reports with --state, not a payload")
		}
		if stateFlag == "" {
			return errors.New("pi needs --state idle, busy or waiting")
		}
		st, parseErr = mail.ParseState(stateFlag)
	default:
		return fmt.Errorf("--harness %q: want claude, codex or pi", safeLabel(harness))
	}
	if parseErr != nil {
		// A hook fires for more than turn boundaries; those are not errors.
		// A payload that is not JSON at all still is.
		if errors.Is(parseErr, mail.ErrNotTurnEvent) {
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), eventResult{Ignored: parseErr.Error()})
			}
			return nil
		}
		return termsafe.Error(parseErr)
	}

	sess, err := openMailSession(deps, getenv)
	if err != nil {
		return termsafe.Error(err)
	}
	self, err := sess.self()
	if err != nil {
		return termsafe.Error(err)
	}
	ev := mail.Event{Worker: self, State: st, ThreadID: threadID, Launch: getenv(mail.EnvLaunch), Report: report}
	if mail.Harness(harness) == mail.HarnessClaude {
		ev.Socket = mail.ClaudeSocket(getenv)
	}
	var feedErr error
	sess.svc.Transition = workerTransition
	sess.svc.Recorded = func(after mail.Worker) { feedErr = writeOwedEvents(sess.ledger, after) }
	notified, err := sess.svc.ApplyEvent(cmd.Context(), ev)
	// A feed that could not be written fails the event only now, once the
	// mail has moved. RecordWorker waits a few seconds at most, and what it
	// did not write stays owed for the next event.
	err = errors.Join(err, feedErr)
	if errors.Is(err, mail.ErrNotTurnEvent) {
		if asJSON {
			return writeJSON(cmd.OutOrStdout(), eventResult{Ignored: err.Error()})
		}
		return nil
	}
	if err != nil {
		return termsafe.Error(err)
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), eventResult{Worker: self, State: string(st), ThreadID: threadID, Notified: notified})
	}
	return nil
}

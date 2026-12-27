// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/tui"
)

// deskModule declares `desk`: the operator queue for scripts Claude stages but
// will not run itself, which the operator approves and runs. The threat model
// is docs/adr/0012-desk-threat-model.md; the protocol is docs/commands/desk.md.
var deskModule = module.Manifest{
	Name:      "desk",
	Tier:      module.TierExtension,
	ConfigKey: "desk",
	New:       newDeskCmd,
}

// Exit codes the desk verbs share beyond 0 and 1.
const (
	// deskExitUsage: a flag or argument was wrong, or a precondition (a
	// terminal, a herdr pane) is missing. Nothing was changed.
	deskExitUsage = exitUsage
	// deskExitTempFail: `desk watch` reached its --deadline before the run
	// ended (EX_TEMPFAIL); the printed resume= line picks up where it stopped.
	deskExitTempFail = 75
	// deskExitInterrupted: `desk watch` was interrupted by a signal.
	deskExitInterrupted = 130
	// deskExitBrokenPipe: `desk watch` could not write to stdout (its reader
	// went away), 128+SIGPIPE as a shell reports a process killed by it.
	deskExitBrokenPipe = 141
	// deskExitWithdrawn: `desk watch --responses ASK-ID` saw the ask
	// withdrawn by its asker (desk withdraw). A withdrawal is not an answer,
	// so the watch fails closed: a caller waiting for approval must never
	// read it as one.
	deskExitWithdrawn = 79
	// deskQuoteMax caps an argument quoted back in an error.
	deskQuoteMax = 120
	// deskWatchDeadlineUnset is the deadline runDeskWatch gets when the flag
	// was not given; it picks 0 or deskWatchDefaultDeadline.
	deskWatchDeadlineUnset = -1
	// deskHelpWidth is the column --help's generated key list wraps at, as
	// the hand-wrapped paragraphs around it do.
	deskHelpWidth = 80
)

// Injectable seams, so command tests need no home directory, terminal, or
// real clock.
var (
	deskGetenv        = os.Getenv
	deskUserHome      = os.UserHomeDir
	deskNow           = time.Now
	deskWatchInterval = 500 * time.Millisecond
	// deskWatchDefaultDeadline bounds, in seconds, a `desk watch` given no
	// --deadline and run without a terminal (forgectl#1094): an agent that
	// waits on it gets exit 75 and a resume= line instead of no output until
	// the operator acts.
	deskWatchDefaultDeadline = 540
)

// deskUsage marks err as a usage or precondition failure (exit 2).
func deskUsage(format string, args ...any) error {
	return WithExitCode(fmt.Errorf(format, args...), deskExitUsage)
}

// errDeskUnsupported is every desk verb's refusal off Unix: the desk is built
// on openat, O_NOFOLLOW, and process sessions and groups.
func errDeskUnsupported() error {
	return WithExitCode(fmt.Errorf("forgectl desk is not supported on this OS (%s); it needs a Unix system", runtime.GOOS), deskExitUsage)
}

// resolveDeskDir is --dir when given (made absolute), else desk.ResolveDir.
func resolveDeskDir(flag string) (string, error) {
	if flag != "" {
		abs, err := filepath.Abs(flag)
		if err != nil {
			return "", fmt.Errorf("desk: --dir: %w", err)
		}
		return abs, nil
	}
	// A missing home only matters when no env var names the dir, and then
	// ResolveDir refuses; report both causes together.
	home, homeErr := deskUserHome()
	dir, err := desk.ResolveDir(deskGetenv, home)
	if err != nil {
		return "", errors.Join(err, homeErr)
	}
	return dir, nil
}

// checkDeskName refuses an argument that is not an item name, before the
// desk is opened.
func checkDeskName(name string) error {
	if !desk.ValidName(name) {
		return withJSONUsageCode(deskUsage("desk: %q is not an item name (NN-name, as `forgectl desk add` prints it)", termsafe.SafeLineMax(name, deskQuoteMax)))
	}
	return nil
}

var deskKeysHelp = sync.OnceValue(func() string {
	return tui.DeskKeysHelp(deskHelpWidth)
})

type deskHelpFlagValue struct {
	val    bool
	onHelp func()
}

func (b *deskHelpFlagValue) String() string {
	if b.val {
		return "true"
	}
	return "false"
}

func (b *deskHelpFlagValue) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	b.val = v
	if v && b.onHelp != nil {
		b.onHelp()
	}
	return nil
}

func (b *deskHelpFlagValue) Type() string     { return "bool" }
func (b *deskHelpFlagValue) IsBoolFlag() bool { return true }

func deskLongText(keys string) string {
	return `desk is a queue of scripts Claude will not run itself. Claude stages an item
with ` + "`desk add`" + `; you read it on the dashboard, check its short sha256
against the one Claude reported, and press y to run it, or s to skip it. Each
item's sha256 is fixed when it is queued, and an item whose bytes change
afterwards is skipped as "changed" instead of run. The dashboard also lists the
open asks agents left you and answers them (d done, r reply, l link, s snooze).

  forgectl desk                  the dashboard (needs a terminal)
  forgectl desk --frame          one frame to stdout, sized by $COLUMNS/$LINES
  forgectl desk add FILE|- --what TEXT --why TEXT
                                 queue one script (.sh) or batch (.manifest) per call; - reads stdin
  forgectl desk plan NAME|FILE   check a batch manifest: waves, warnings, sha256
  forgectl desk status [NAME]    the queue, or one item in detail
  forgectl desk watch NAME       stream a run's events; exit with its outcome
  forgectl desk run NAME --sha SHA
                                 for an app's own Run control; agents never call it
  forgectl desk runs             every run and how far it got
  forgectl desk show NAME        one run as a flow; --events, --at N to replay
  forgectl desk skip NAME        skip a waiting item, or clear a lost run
  forgectl desk ask --title TEXT ask the operator for something that is not a script
  forgectl desk asks [ID]        open asks by bucket, or one ask with its responses
  forgectl desk respond ID KIND  answer an ask: done, reply TEXT, link URL, snooze DUR
  forgectl desk watch --responses [ID]
                                 block until an ask is answered (JSON lines)
  forgectl desk ui               another name for the dashboard
  forgectl desk serve            asks as a local web page (phone via tailscale serve)
  forgectl desk layout           herdr split: Claude left, the desk right
  forgectl desk prune            delete done/ and skipped/ entries older than N days

The desk directory is --dir, else $DESK_DIR, else $CLAUDE_DESK_DIR, else
$XDG_STATE_HOME/forgectl/desk (~/.local/state/forgectl/desk). Only its
pending/, running/, done/ and skipped/ subdirectories are touched, plus asks/
for the asks log.

With $FORGECTL_DESK_ASKS_HOST set to an ssh host (and no --dir, $DESK_DIR or
$CLAUDE_DESK_DIR), ask, asks, respond and watch --responses run on that host
over ssh, so one always-on machine holds every machine's asks. Scripts, the
dashboard, ui and serve stay on this machine. See docs/commands/desk.md.

Dashboard keys (? lists them; in the run view, ? lists its own):
` + keys + `

The desk defends against accidents (an item edited after it was queued, an item
run twice, hostile text in a header); it does not defend against another
process of yours pressing keys or editing files. The hash covers the item's own
bytes, not anything the script sources, calls or downloads.`
}

func isDeskHelpArg(a string) bool {
	return a == "help" || a == "--help" || a == "-h"
}

func newDeskCmd(deps module.Deps) *cobra.Command {
	var dir string
	var frame bool
	initialKeys := ""
	if slices.ContainsFunc(processArgs(), isDeskHelpArg) || slices.ContainsFunc(buildRootArgs, isDeskHelpArg) {
		initialKeys = deskKeysHelp()
	}
	cmd := &cobra.Command{
		Use:          "desk",
		Short:        "Operator queue: scripts Claude stages for you to approve",
		Long:         deskLongText(initialKeys),
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDeskDashboard(cmd, deps, dir, frame)
		},
	}
	helpFlag := cmd.Flags().VarPF(&deskHelpFlagValue{onHelp: func() {
		cmd.Long = deskLongText(deskKeysHelp())
	}}, "help", "h", "help for desk")
	helpFlag.NoOptDefVal = "true"
	_ = cmd.Flags().SetAnnotation("help", cobra.FlagSetByCobraAnnotation, []string{"true"})
	cmd.PersistentFlags().StringVar(&dir, "dir", "", "desk directory (default: $DESK_DIR, $CLAUDE_DESK_DIR, then the XDG state dir)")
	cmd.Flags().BoolVar(&frame, "frame", false, "print one frame to stdout and exit; size from $COLUMNS and $LINES (default 80x40)")
	cmd.AddCommand(
		newDeskAddCmd(&dir, deps),
		newDeskPlanCmd(&dir, deps),
		newDeskStatusCmd(&dir, deps),
		newDeskWatchCmd(&dir, deps),
		newDeskRunCmd(&dir, deps),
		newDeskRunsCmd(&dir, deps),
		newDeskShowCmd(&dir, deps),
		newDeskLensCmd(),
		newDeskSkipCmd(&dir, deps),
		newDeskAskCmd(&dir, deps),
		newDeskAsksCmd(&dir, deps),
		newDeskRespondCmd(&dir, deps),
		newDeskWithdrawCmd(&dir, deps),
		newDeskUICmd(&dir, deps),
		newDeskServeCmd(&dir, deps),
		newDeskLayoutCmd(deps, &dir),
		newDeskPruneCmd(&dir, deps),
		newDeskSuperviseCmd(&dir),
	)
	return cmd
}

// deskAddOpts are `desk add`'s flags.
type deskAddOpts struct {
	what, why, name string
	tty, asJSON     bool
	// after names the items this one runs after ("# AFTER:").
	after []string
	// allowDuplicate queues the item even when an identical one is waiting.
	allowDuplicate bool
	// watch prints the watch= line: the desk watch command, with --deadline
	// 0, that follows the item until its run ends.
	watch bool
}

func newDeskAddCmd(dir *string, deps module.Deps) *cobra.Command {
	var o deskAddOpts
	cmd := &cobra.Command{
		Use:   "add <file|-> --what <text> --why <text>",
		Short: "Queue a script (.sh) or batch manifest (.manifest) for the operator",
		Long: `add copies FILE into pending/ as the next NN-<name>, with "# WHAT:" and
"# WHY:" header lines inserted (after a shebang), and fixes its sha256. It
prints name=, kind=, sha256= and duplicate= lines, and watch= with --watch.
Report the name and the sha256 to the operator: the dashboard's focus panel shows the selected item's first 12 hex
characters ("17 merge-1201 · sha256 3f1a9c0d2b7e · unchanged since queued
12m ago") for the operator to match before pressing y.

--what and --why are one line of plain text each: a control character
(newline, CR, ESC, C1) or a bidi control exits 2. The file must not already
carry a "# WHAT:" or "# WHY:" line.

FILE must be a regular file (a symlink to one is followed); a FIFO or device is
refused, never read. FILE "-" reads the item from stdin; --name then gives its
file name (deploy.sh, nightly.manifest), whose extension picks the kind. stdin
must not be a terminal.

--what and --why are required unless the file carries its own "# WHAT:" or
"# WHY:" line, which add then uses unchanged. A flag that matches the file's line
is accepted; one that differs is refused. The line is read from anywhere in the
file, and must start at column 1.

When an item is queued, add tells the operator: a herdr notification and the
queuing pane's needs-you state (inside herdr), and a macOS notification
(macOS only). A failed signal prints "warning: operator signal failed:" and
never fails the add; [desk] notify_herdr and notify_macos in config.toml turn
each off. A run, a skip, or the desk skipping an item whose file changed since
it was queued also clears that pane's state.

A .manifest is checked like ` + "`desk plan`" + ` before it is queued: a manifest that
cannot run is refused, and its warnings are printed as warning: lines on
stderr.

--tty marks a script that needs the terminal (a password prompt, sudo); it runs
in the dashboard's own pane. A batch cannot be a TTY item. The item already has
a terminal on stdin, so add warns, and still queues it, when a command in the
script redirects stdin from /dev/tty: drop the redirect, which on macOS can
crash the command at once. Keep it only where a pipe, a loop's input or exec
replaced stdin. A bare check, ": < /dev/tty", does not warn.

--after NAME (repeatable, or comma-separated; at most 16) orders items: it
adds an "# AFTER:" line, and the item shows as held ("waits on NAME") and
cannot be run until each named item has finished with exit 0. A run that
failed keeps it held; skip it, or queue a new item, to go on. A name the desk
does not know (a typo, an item already skipped, a legacy run with no recorded
exit code) holds it for ever, so add warns when NAME is not waiting, running,
or done with a recorded exit code.

Adding is safe to retry. When an item with the same kind and the same sha256
(the hash after the WHAT and WHY lines are inserted, so the same file with the
same --what and --why) is already waiting in pending/, add queues nothing. It
sends the operator signal only if the first attempt never finished signalling
(it died after queueing, a signal failed, or no signal was enabled: the item
records signalled_at once a signal went out and none failed, so a retry after
you turn one on sends it), and otherwise signals nothing. It prints that item
with duplicate=true and exits 0. In text mode a note on stderr says what
happened; with --json there is no note, and duplicate and warnings[] carry it.
A retry after a timeout therefore finds the first attempt and does not leave
it unannounced. An item that is running, done or skipped does not count: it is
queued again. --allow-duplicate queues another anyway.

--watch adds a last line, watch=forgectl desk watch NAME --deadline 0 (with
--dir when one was given), and a "watch" field under --json. Run that command
in the background to hear when the run ends: --deadline 0 turns off the
` + strconv.Itoa(deskWatchDefaultDeadline) + `-second bound a watch without a terminal otherwise gets, so
it waits however long the operator takes to approve, and exits 0 when the
run ends with rc=0, or 1 when it ends with another rc, is lost or is skipped.

Exit codes: 0 queued, or already waiting (duplicate); 1 refused (unreadable or
non-regular file, bad manifest, no free number); 2 usage (missing, empty or
unsafe --what/--why, a bad --name).`,
		Example: `  forgectl desk add ./merge-1201.sh --what "Merge PR 1201 once green" --why "You own merges"
  forgectl desk add ./merge-1201.sh --what "Merge PR 1201 once green" --why "You own merges" --watch
  printf 'echo hi\n' | forgectl desk add - --name hi.sh --what "Say hi" --why "A test"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeskAdd(cmd, deps, *dir, args[0], o)
		},
	}
	cmd.Flags().StringVar(&o.what, "what", "", "what the script does, one line (required)")
	cmd.Flags().StringVar(&o.why, "why", "", "why it needs the operator, one line (required)")
	cmd.Flags().BoolVar(&o.tty, "tty", false, "the script needs a terminal; it runs in the dashboard's pane")
	cmd.Flags().StringVar(&o.name, "name", "", "file name for an item read from stdin (FILE -), e.g. deploy.sh")
	cmd.Flags().StringSliceVar(&o.after, "after", nil, "run only after this item (NN-name) has finished with exit 0; repeatable")
	cmd.Flags().BoolVar(&o.asJSON, "json", false, `print the queued item as {"name","kind","sha256","path","warnings","duplicate","signal"} JSON; duplicate is true when an identical item was already waiting; signal is sent, already-sent, failed or none-enabled; signal warnings go in warnings[]`)
	cmd.Flags().BoolVar(&o.allowDuplicate, "allow-duplicate", false, "queue the item even when an identical one is already waiting")
	cmd.Flags().BoolVar(&o.watch, "watch", false, "also print watch=forgectl desk watch NAME --deadline 0, to run in the background until the run ends")
	return cmd
}

// checkFlagText refuses text the desk writes into a script or its meta when
// it carries a control character (a newline, CR, ESC, C1) or a bidi control:
// the desk shows it escaped, but cat or an editor would not.
func checkFlagText(flag, v string) error {
	for _, r := range v {
		if termsafe.IsUnsafeTerminalRune(r) {
			return deskUsage("desk: %s must be one line of plain text (no control or bidi characters)", flag)
		}
	}
	return nil
}

// requireAddHeaders is the second half of add's usage check, once the source
// is read: each of WHAT and WHY must come from its flag or the file's own line
// (#1278).
func requireAddHeaders(o deskAddOpts, data []byte) error {
	have := desk.ParseHeaders(data)
	if strings.TrimSpace(o.what) == "" && strings.TrimSpace(have.What) == "" {
		return deskUsage("desk add: --what is required unless the file has a '# WHAT:' line (one line: what the script does)")
	}
	if strings.TrimSpace(o.why) == "" && strings.TrimSpace(have.Why) == "" {
		return deskUsage("desk add: --why is required unless the file has a '# WHY:' line (one line: why it needs the operator)")
	}
	return nil
}

// checkAddFlags is add's usage check, before anything is read.
func checkAddFlags(file string, o deskAddOpts) error {
	// An empty flag is fine here: the file's own header may supply it
	// (requireAddHeaders checks once the file is read). A blank one is not.
	if o.what != "" && strings.TrimSpace(o.what) == "" {
		return deskUsage("desk add: --what must not be blank (one line: what the script does)")
	}
	if o.why != "" && strings.TrimSpace(o.why) == "" {
		return deskUsage("desk add: --why must not be blank (one line: why it needs the operator)")
	}
	if err := checkFlagText("--what", o.what); err != nil {
		return err
	}
	if err := checkFlagText("--why", o.why); err != nil {
		return err
	}
	if len(o.after) > desk.MaxAfter {
		return deskUsage("desk add: --after names %d items; at most %d are allowed", len(o.after), desk.MaxAfter)
	}
	for _, a := range o.after {
		if !desk.ValidName(a) {
			return deskUsage("desk add: --after %s is not an item name (NN-name)", termsafe.QuoteArgMax(a, deskQuoteMax))
		}
	}
	switch {
	case file == "-" && o.name == "":
		return deskUsage("desk add: reading stdin (FILE -) needs --name, e.g. --name deploy.sh")
	case file != "-" && o.name != "":
		return deskUsage("desk add: --name is only for an item read from stdin (FILE -)")
	case o.name != "" && (filepath.Base(o.name) != o.name || strings.HasPrefix(o.name, ".")):
		return deskUsage("desk add: --name must be a plain file name like deploy.sh, not a path")
	}
	return nil
}

func newDeskPlanCmd(dir *string, deps module.Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "plan <name|file>",
		Short: "Check a batch manifest: its waves, warnings, and sha256",
		Long: `plan parses a batch manifest and prints how it would run, without running
it: the sha256, the step count, the waves in order (a,b -> c), and one warning:
line per problem that does not stop it (a step that reads OUT_<x>_<k> from a
step that is not its ancestor).

The argument is a file when it ends in .manifest or contains a "/", and an item
name (NN-name) otherwise; an item is read from the desk (pending first, then
running, done and skipped).

Manifest grammar, one step per line ("#" comments and blank lines ignored):

  <step> [after=a,b] [timeout=S] [private] -- <command>

Exit codes: 0 the manifest can run (warnings or not); 1 it cannot, or the item
is not a manifest or was not found; 2 usage.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeskPlan(cmd, deps, *dir, args[0], asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print the plan as {"name","sha256","steps":[{"id","after","timeout","private"}],"waves","order","warnings"}`)
	return cmd
}

func newDeskStatusCmd(dir *string, deps module.Deps) *cobra.Command {
	var asJSON, full, withScript bool
	cmd := &cobra.Command{
		Use:   "status [name]",
		Short: "Show the queue, or one item and its batch summary",
		Long: `status prints the queue: waiting, running, done (the 20 most recent; --json
lists all) and skipped items, one line each, with the state, age, a short
sha256, and the exit code. A waiting item older than 24h is flagged stale; a
running item whose supervisor is gone with no RUN-END is "lost" (clear it with
` + "`desk skip`" + `).

A waiting or running item's line ends in what="...", cut at 72 characters;
--full prints it whole. With NAME, and under --json, it is never cut.

With NAME it prints that item in detail as key=value lines, including the full
sha256 and, for a batch, its steps (the run's summary.json once it has
finished). state=done covers a failed run too: work_status says resolved, or
blocked with the reason in work_reason. events_exists=false after an events=
path means that file does not exist.

status only reads: it creates, moves, chmods and writes nothing. A pending
item whose bytes changed shows as refused until the dashboard or a run moves
it to skipped/, and a hand-dropped item's hash is fixed by the first writing
verb, not by status. A directory that is not a desk (a typo in --dir or
DESK_DIR) prints a note on stderr and the empty queue with found=false, exit
0; with NAME it is an error. forgectl config shows the desk.dir in use.

Exit codes: 0 shown; 1 no such item, or the desk could not be read; 2 usage.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			return runDeskStatus(cmd, deps, *dir, name, asJSON, full, withScript)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print the queue as {"dir","taken","found","pending","running","done","skipped"}, or with NAME the item as {"item","log","events","events_exists","record","steps","summary","staged","hash_matches","output","output_cut","output_utf8","script_sha256","script_utf8","script_hidden_runes","script"}`)
	cmd.Flags().BoolVar(&full, "full", false, "print each item's WHAT whole instead of cut at 72 characters")
	cmd.Flags().BoolVar(&withScript, "script", false, "with NAME and --json, fill \"script\" with the item's bytes as text (null without it)")
	return cmd
}

func newDeskWatchCmd(dir *string, deps module.Deps) *cobra.Command {
	var deadline, skip int
	var responses, asJSON bool
	var since int64
	cmd := &cobra.Command{
		Use:   "watch <name> | watch --responses [ASK-ID]",
		Short: "Stream a run's event lines and exit with its outcome",
		Long: `watch prints NAME's event lines (RUN-START, STEP-START, STEP-END, STEP-SKIP,
STEP-WARN, RUN-END) as they arrive, one per line, and exits when the run does.
It waits while the item is still pending, which can be for as long as the
operator takes to approve it, and reads no input.

From a script or an agent, pass --deadline S: the watch stops after S seconds
with exit 75 and a resume= line. With no terminal on stdin and no
--deadline, it stops after ` + strconv.Itoa(deskWatchDefaultDeadline) + ` seconds the same way. --deadline 0 means
no deadline: the watch waits for the run however long approval takes, and
ends only with the run (0 or 1), a skip (1), or a signal (130). desk add
--watch and desk ask --watch print such a command for an agent to run in the
background.

Exit codes:
   0  RUN-END with rc=0
   1  RUN-END with another rc; RUN-LOST (the supervisor is gone with no
      RUN-END); the item was skipped; or no such item
   2  usage
  75  --deadline passed first; the last line is
      resume=forgectl desk watch NAME --skip N ...
      which picks up after the N lines already printed
 130  interrupted (SIGINT or SIGTERM); the last line is resume=...,
      which keeps --deadline 0 when the watch was given it
 141  stdout closed (a write failed); the watch stops at once and the
      resume= command is in the error on stderr

--skip N leaves out the first N event lines, the resume point a previous
watch printed.

With --json, NAME's watch prints no event lines. When it stops, stdout is one
object {"outcome","rc","resume","detail"}, the shape desk run --json prints:
outcome is finished, lost, skipped, not_found or running (the deadline passed;
resume picks the watch up again). The exit codes are the same. On 130 and 141
the resume command is in the JSON error on stderr. --json is refused with
--responses, which prints JSON lines already.` + deskWatchResponsesHelp,
		Example: `  forgectl desk watch 17-merge-1201 --deadline 540
  forgectl desk watch --responses ask-1a2b3c4d --deadline 540`,
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if deadline < 0 || skip < 0 || since < 0 {
				return deskUsage("desk watch: --deadline, --skip and --since must not be negative")
			}
			if !cmd.Flags().Changed("deadline") {
				deadline = deskWatchDeadlineUnset
			}
			if responses {
				if cmd.Flags().Changed("skip") {
					return deskUsage("desk watch: --skip is for a run; a --responses watch resumes with --since")
				}
				if asJSON {
					return deskUsage("desk watch: --json is for a run; a --responses watch prints JSON lines already")
				}
				id := ""
				if len(args) == 1 {
					id = args[0]
				}
				if !cmd.Flags().Changed("since") {
					since = -1
				}
				return runDeskWatchResponses(cmd, deps, *dir, id, deadline, since)
			}
			if cmd.Flags().Changed("since") {
				return deskUsage("desk watch: --since needs --responses")
			}
			if len(args) != 1 {
				return deskUsage("desk watch: name the item to watch, or pass --responses")
			}
			return runDeskWatch(cmd, deps, *dir, args[0], deadline, skip, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `with NAME: print {"outcome","rc","resume","detail"} as one JSON object when the watch stops, instead of event lines; detail is desk status NAME --json without the script text`)
	cmd.Flags().BoolVar(&responses, "responses", false, "follow the asks log: one ask's responses (ASK-ID), or every response")
	cmd.Flags().Int64Var(&since, "since", 0, "with --responses: start at this log offset (a previous watch's resume point)")
	cmd.Flags().IntVar(&deadline, "deadline", 0, "stop after S seconds with exit 75 and a resume= line (0: wait for the run; unset: "+strconv.Itoa(deskWatchDefaultDeadline)+" when stdin is not a terminal)")
	cmd.Flags().IntVar(&skip, "skip", 0, "leave out the first N event lines (a previous watch's resume point)")
	return cmd
}

func newDeskRunCmd(dir *string, deps module.Deps) *cobra.Command {
	var sha string
	var deadline int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "run <name> --sha <sha256>",
		Short: "Run one waiting item by name for an app's Run control (agents: never call this; see desk runs to list runs)",
		Long: `Not for agents: never call desk run. desk runs lists runs; desk run starts one.

run is for an app that draws its own press-to-run control. A person at a
terminal runs items with y on the dashboard instead. run makes the same claim
y makes: --sha must be the item's full sha256 (64 lowercase hex digits) as the
person saw it, and it must still be the hash the item was queued with and the
hash of its bytes. Then it starts the item's supervisor, follows the run, and
prints the result.

It refuses with exit 4, before reading anything else, when its environment
holds a variable of an agent session (Claude Code, codex, pi), of a terminal
pane (herdr, hc, tmux, cmux), of a forgectl worker, or of a desk item
(FORGECTL_DESK_ITEM, which every item runs with). The message names each
variable; an agent that sees it stops and reports the item name and full
sha256 to the operator. The app names the desk with --dir, and the item runs
with the environment the app starts desk run with (ADR-0016).

With --json, stdout is one object {"outcome","rc","resume","detail"}: rc is the
script's exit code for finished, null otherwise; resume is a desk watch command
when outcome is running, "" otherwise; detail is desk status NAME --json without
the script text, null for not_found. In text, outcome=, rc=, resume= and
output_cut= lines and then the run's output, the last 64 KiB at most;
output_cut=true says it was cut, and a note on stderr names the whole log.

Outcomes and exit codes:
   0  finished, rc 0
   1  finished with another rc; lost; skipped (claimed, then released);
      wrong_sha (--sha is not the queued hash; the item stays waiting);
      changed (the bytes changed; the item moved to skipped/);
      not_runnable (TTY, held, not yet hashed, kind mismatch, name taken);
      not_waiting (claimed, running, done or skipped already: read
      desk status NAME --json or follow it with desk watch NAME);
      not_found
   2  usage: a bad name, --sha missing or not 64 lowercase hex, a directory
      that is not a desk (run never creates one)
   4  refused: an agent session, a terminal pane or a desk item
  75  the deadline passed first; outcome running, and the run goes on
 130  interrupted after the run started; the run goes on
 141  stdout closed after the run started; the run goes on, and the resume
      command is on stderr

With no --deadline it waits for the run when stdin is a terminal, and stops
after ` + strconv.Itoa(deskWatchDefaultDeadline) + ` seconds otherwise. Stopping run never stops the run.`,
		// Any count is accepted here so the environment check in RunE comes
		// before the argument check: an agent always gets 4, never 2.
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeskRun(cmd, deps, *dir, args, sha, deadline, cmd.Flags().Changed("deadline"), asJSON)
		},
	}
	// cobra parses flags before RunE, so an unknown flag would exit 2 before
	// the environment check; the check runs here too.
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		if rerr := deskRunRefusal(c, argvWantsJSON(c)); rerr != nil {
			return rerr
		}
		return err
	})
	cmd.Flags().StringVar(&sha, "sha", "", "the item's full sha256, as the person saw it (required)")
	cmd.Flags().IntVar(&deadline, "deadline", 0, "stop following after S seconds with exit 75; the run goes on (0: wait for it; unset: "+strconv.Itoa(deskWatchDefaultDeadline)+" when stdin is not a terminal)")
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"outcome","rc","resume","detail"} as one JSON object; detail is desk status NAME --json without the script text`)
	return cmd
}

func newDeskSkipCmd(dir *string, deps module.Deps) *cobra.Command {
	var reason string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "skip <name> --reason <text>",
		Short: "Skip a waiting item, or clear a lost run out of running/",
		Long: `skip moves a waiting item to skipped/ (the dashboard's u can return it), or a
lost run (its supervisor is gone with no RUN-END) out of running/, which is the
only way a lost run leaves it; a lost run cannot be re-armed. A live run is
refused. The --reason text (one line of plain text, at most 200 characters)
is kept as the item's skip_note, with skipped_by "cli" and the time.

It prints skipped=<name> reason=<operator|lost> note="<the --reason text>":
reason is the category, note is the text, quoted. Skip is safe to retry: an
item already in skipped/ prints the same line, with the reason and note
recorded when it was skipped (this call's --reason is not kept) and
already=true, changes nothing, and exits 0, so a retry after a timeout does
not read as a failure. With --json: {"name","reason","note","already"}. A name
that matches no item at all is the error; it lists the waiting names, and an
item with the same name under another number in any state.

Exit codes: 0 skipped, or already skipped; 1 no such item, or it is running, or
another desk took it first; 2 usage (an empty, long or unsafe --reason).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeskSkip(cmd, deps, *dir, args[0], reason, asJSON)
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, one line (required)")
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"name","reason","note","already"} as one JSON object: reason is operator or lost, note is the recorded --reason text, already is true when the item was already skipped`)
	return cmd
}

func newDeskPruneCmd(dir *string, deps module.Deps) *cobra.Command {
	var days int
	var asJSON, dryRun bool
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Delete done/ and skipped/ items older than --days",
		Long: `prune deletes the protocol files (.sh, .manifest, .log, .events, .meta.json,
.d/) of items in done/ and skipped/ whose newest file is older than --days. It
never touches pending/ or running/, unknown files, symlinks, or anything at the
desk root. Nothing else ever deletes desk files: prune runs only when asked.

prune never creates a desk. A directory that is not a desk (none of pending/,
running/, done/, skipped/ in it) is not opened or created: prune prints
"note: desk not found at <path>" on stderr and the empty result, exit 0, so a
typo in --dir does not become a new desk and a quiet pruned=0.

prune refuses a desk it cannot safely open, with or without --dry-run: a desk
directory that is a symlink, not a directory, or owned by another user, or a
pending/, running/, done/ or skipped/ that is a symlink, a file or unreadable.
It says which and exits 1; nothing is deleted.

--dry-run lists what prune would delete and deletes nothing. It uses the same
selection, so the list is what a real prune removes right now. It also opens
nothing for writing: it reads done/, skipped/ and running/ in place, with no
chmod and no directories created, even in a directory that is not a desk (that
reports found=false), and it makes the same refusals as above. With --json it
prints {"dry_run","found","days","would_remove","items"}, each item
{"state","name","newest"}; without it, {"removed","days","found"}.

Exit codes: 0 pruned (maybe nothing), or listed with --dry-run; 1 a delete
failed, or the desk was refused (see above); 2 usage (--days below 1).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 1 {
				return deskUsage("desk prune: --days must be at least 1")
			}
			return runDeskPrune(cmd, deps, *dir, days, asJSON, dryRun)
		},
	}
	cmd.Flags().IntVar(&days, "days", 30, "delete items older than this many days")
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"removed","days","found"} as one JSON object (with --dry-run, {"dry_run","found","days","would_remove","items"})`)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "list what would be deleted and delete nothing")
	return cmd
}

// newDeskSuperviseCmd builds `desk _supervise --sha SHA --kind KIND NAME`:
// the detached process that owns one claimed item's run. The desk starts it
// in a session of its own (desk.Launch), so it outlives the desk's pane. It
// runs only an item already in running/ whose bytes hash to --sha, the hash
// the operator approved, which must also be the hash fixed at queue time,
// and that is still the --kind it was approved as. Invoking it by hand grants
// nothing the invoker could not do with bash. Hidden is presentation, not a
// control.
func newDeskSuperviseCmd(dir *string) *cobra.Command {
	var sha, kind string
	cmd := &cobra.Command{
		Use:          "_supervise --sha SHA --kind KIND <name>",
		Short:        "Internal: run one claimed desk item to completion",
		Hidden:       true,
		SilenceUsage: true,
		Args:         cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runDeskSupervise(*dir, args[0], sha, kind)
		},
	}
	cmd.Flags().StringVar(&sha, "sha", "", "the approved item's full sha256; the item runs only if its bytes still match")
	cmd.Flags().StringVar(&kind, "kind", "", "the approved item's kind, script or batch; the item runs only as that kind")
	for _, f := range []string{"sha", "kind"} {
		_ = cmd.MarkFlagRequired(f) // fails only for a flag that does not exist, and both are defined above
	}
	return cmd
}

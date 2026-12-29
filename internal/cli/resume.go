package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/keymap"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// resumeModule declares the cross-project session-resume extension (ADR-0005).
// The picker is zero-configuration by design, and the posture it resumes into
// comes from [launch], which launchModule owns; [resume] holds only the
// [[resume.on_update]] hooks `resume hooks run` fires.
var resumeModule = module.Manifest{
	Name:      "resume",
	Tier:      module.TierExtension,
	ConfigKey: "resume",
	New:       newResumeCmd,
}

// newResumeCmd builds `forgectl resume` over the registry Deps.
func newResumeCmd(deps module.Deps) *cobra.Command {
	var fork, dryRun, keepMode, noDanger, inHerdr bool
	var limit int

	cmd := &cobra.Command{
		Use:         "resume [filter...] [-- prompt]",
		Annotations: map[string]string{rootHelpUseAnnotation: "resume"},
		Short:       "Resume a recent Claude Code session in any repo",
		Long: `resume lists every recent Claude Code session across every repo — name,
repo, branch, last activity — and lands you back inside the one you pick, in
the right directory, with its task list restored.

It exists because a terminal restart costs three steps otherwise: find the
folder, run claude --resume, then recognize the session in a picker that shows
neither repo nor branch.

  forgectl resume              pick from the recent sessions
  forgectl resume forgectl     filter by repo, name, cwd, or id; one hit resumes
  forgectl resume a b c        resume several at once, each in its own herdr-app tab
  forgectl resume --herdr f    open the session in a herdr-app tab, not here
  forgectl resume --dry-run f  resolve and print, exec nothing
  forgectl resume f --fork -- "check the pin drift"  fork, with a first prompt
  forgectl resume ls --json    list without acting
  forgectl resume snapshot     capture what a session's exit would destroy
  forgectl resume outdated     list live sessions older than the installed claude
  forgectl resume restart --outdated  restart those sessions in their herdr panes
  forgectl resume park --idle 2h  stop idle sessions to free their memory
  forgectl resume unpark --all  bring parked sessions back in herdr-app tabs
  forgectl resume hooks install  restart them automatically when claude updates

In the picker, Space selects a session and Enter confirms; Enter with nothing
selected resumes the row under the cursor. Several filters each name one
session (an id is safest); when one of them matches more, the matches of all of
them go to the picker.

ONE SESSION REPLACES THE PROCESS. On success it execs claude in place (via
syscall.Exec, the same path forgectl launch uses) and never returns — the
resumed session is interactive, so there is no -p/--print form. From a script
or a tool call, use ` + "`resume --dry-run`" + ` (prints the resolved cwd and argv) or
` + "`resume ls --json`" + `; a bare ` + "`resume`" + ` will exec an interactive claude onto
whatever stdout it was given.

SEVERAL SESSIONS, OR --herdr, OPEN herdr-app TABS and return. Each session gets
a tab in its own folder, in the space that is selected, running
` + "`forgectl resume <id>`" + ` with the --keep-permission-mode, --fork and --no-danger
of this run, and its CLAUDE_CONFIG_DIR, XDG_CONFIG_HOME and
FORGECTL_CLAUDE_BIN. Only the first tab takes focus. Every session is checked first,
and if one is refused no tab opens. It needs herdr-app on PATH with its window
open, and the space must be on this computer. A tab that fails to open does not
stop the others: its by-hand command is printed and the run exits 1.

--dry-run never prompts, and neither does a run with no terminal on it. When
the filter matches more than one session and there is no one to answer the
picker, resume prints the candidate rows on stdout and exits 1 rather than
opening a selector nobody can see — narrow the filter or pass a session id.

Related: ` + "`forgectl launch`" + ` starts or resumes a session in the CURRENT
directory and prompts for the posture. ` + "`resume`" + ` is the cross-repo one — it
finds a session anywhere on the machine and moves you to it.

Session identity is read from Claude Code's own durable files — the prompt
history and per-project transcripts hold the id, cwd, branch, and title
indefinitely. Only two things need capturing, and ` + "`resume snapshot`" + ` is what
captures them: the /rename name, which lives only in the live-process registry,
and the task bodies, which Claude Code deletes when a session ends. Wire it to a
Stop hook — MERGE this entry into the "hooks" object of
~/.claude/settings.json (user scope, so it covers every repo). Do not replace
that file; it holds unrelated settings:

  "Stop": [{"hooks":[
    {"type":"command","command":"forgectl resume snapshot --quiet"}]}]

Without a prior snapshot there is nothing to restore, so an unwired hook fails
silently at exactly the wrong moment. ` + "`forgectl doctor`" + ` warns when live
sessions exist and the store is empty.

A session whose process is still running cannot be CONTINUED — two processes on
one transcript corrupts it — so resume refuses and names the live pid. --fork
gets you in anyway: it branches a new session off the transcript, which only
reads it. Note that --fork applies to DEAD sessions too and always forks: it
starts a new session rather than continuing the old one, and a new session
reads its own (empty) task list, so snapshotted tasks are reported rather than
restored. Pass it in response to the live-session error, not defensively.

The resumed session starts in the launch posture's permission mode (plan by
default), whatever mode it was in before. --keep-permission-mode resumes it in
the mode its transcript last recorded instead. The value must be a mode
Claude Code accepts, and bypassPermissions carries only when the posture can
reach it (allow_danger on, and stdout a terminal); otherwise, or when no mode
is recorded, the posture's mode applies and a note on stderr says why.
` + "`resume restart`" + ` and the update watcher relaunch with this flag.

A session started in Code Mode (experimental) resumes with
CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1 set, because claude refuses to resume it
otherwise. resume reads that from the session's transcript; no flag is needed,
and --dry-run prints the variable on an env line.

Everything after -- is handed to claude as the resumed session's first
prompt: one argument (quote it, flags go before --), placed last in claude's
argv behind its own --, so a prompt that starts with "-" is never read as a
flag. A prompt needs a filter (an id is safest); an empty one is no prompt.
It works with or without --fork, but not with --herdr or several sessions. --dry-run prints it on the exec line. With
stdout off a terminal the prompt runs unattended, as one piped on stdin does,
in the posture's (or carried) permission mode and never bypassPermissions.

Exit codes: 0 resumed, or every tab opened; 1 no session matched, the filter was
ambiguous and there was no way to pick, or a tab could not be opened; 2 the target is still running
(recoverable — use --fork), the session belongs to a read-only worker
(` + "`surface launch --read-only`" + `; --fork is refused too), or bad usage (an unquoted
prompt, a prompt with no filter or with several sessions, an empty filter among
several); 130 the pick was cancelled (Esc or Ctrl+C). Note that ` + "`resume ls`" + ` exits 0 with an empty
list when nothing matches, so ` + "`resume ls X && resume X`" + ` is NOT a valid
guard; test the ls output instead.`,
		Args: func(cmd *cobra.Command, args []string) error {
			_, _, err := splitResumeArgs(args, cmd.ArgsLenAtDash())
			return err
		},
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			filters, prompt, err := splitResumeArgs(args, cmd.ArgsLenAtDash())
			if err != nil {
				return err
			}
			return runResume(cmd, deps, filters, limit, resumeFlags{fork: fork, dryRun: dryRun, keepMode: keepMode, noDanger: noDanger, herdr: inHerdr, prompt: prompt})
		},
	}
	cmd.Flags().BoolVar(&fork, "fork", false, "branch a new session off the transcript instead of continuing it")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the resolved session, cwd, and claude argv without resuming")
	cmd.Flags().BoolVar(&inHerdr, "herdr", false, "open each session in a new herdr-app tab instead of replacing this process (several sessions always do)")
	cmd.Flags().IntVar(&limit, "limit", resume.DefaultLimit, "how many recent sessions to consider (0 or negative means the default)")
	cmd.Flags().BoolVar(&noDanger, "no-danger", false, "turn allow_danger off for this resume, and refuse one that would still reach bypassPermissions (also "+noDangerEnv+")")
	cmd.Flags().BoolVar(&keepMode, strings.TrimPrefix(resume.KeepPermissionModeFlag, "--"), false, "resume in the permission mode the session was last in, not the posture's (falls back to the posture's when unknown)")

	cmd.AddCommand(newResumeLsCmd(), newResumeSnapshotCmd(), newResumeOutdatedCmd(deps), newResumeRestartCmd(deps), newResumeParkCmd(deps), newResumeUnparkCmd(deps), newResumeHooksCmd(deps))
	return cmd
}

// splitResumeArgs splits resume's positional args at cobra's "--" (dash is
// cmd.ArgsLenAtDash(), -1 when there is none) into the filters before it and
// the prompt after it. The prompt is one argv item for claude, so two words
// after the dash are an unquoted prompt, refused rather than joined with a
// guessed separator.
func splitResumeArgs(args []string, dash int) (filters []string, prompt string, err error) {
	before, after := args, []string(nil)
	if dash >= 0 && dash <= len(args) {
		before, after = args[:dash], args[dash:]
	}
	if len(after) > 1 {
		return nil, "", WithExitCode(fmt.Errorf("the prompt after -- must be one argument, got %d; quote it, and put flags before --", len(after)), exitUsage)
	}
	// An empty filter matches every session. Alone it is no filter; among
	// others it is an unset variable, not a request for all of them.
	if len(before) > 1 && slices.Contains(before, "") {
		return nil, "", WithExitCode(errors.New("one of the filters is empty"), exitUsage)
	}
	if len(before) == 1 && before[0] == "" {
		before = nil
	}
	if len(after) == 1 {
		prompt = after[0]
	}
	// A prompt is an instruction to one session. Without a filter it would go
	// to whichever session the picker or a lone recent match lands on.
	if prompt != "" && len(before) == 0 {
		return nil, "", WithExitCode(errors.New("a prompt after -- needs a filter naming the session (its id is safest)"), exitUsage)
	}
	if prompt != "" && len(before) > 1 {
		return nil, "", WithExitCode(errPromptNeedsOne, exitUsage)
	}
	return before, prompt, nil
}

// errPromptNeedsOne refuses a first prompt for a batch or a herdr-app tab.
var errPromptNeedsOne = errors.New("a prompt after -- goes to one session resumed in this terminal; it cannot be used with several sessions or --herdr")

// resumePaths is the location seam for every resume subcommand — a
// package-level var so a test can point the whole verb at a fixture tree
// (mirrors upgradeLookPath's seam pattern).
//
// It is not a convenience. `resume snapshot` WRITES, and without a seam its
// test would run a real capture against the developer's own ~/.claude and
// forgectl store — a unit test with production side effects on every machine
// that runs `go test`.
var resumePaths = resume.DefaultPaths

// scanSessions is the scan seam for runResume, in the same spirit as
// resumePaths: internal/resume's fixture builder is unexported, so without a
// seam here no cli-layer test can produce the two-or-more sessions the
// ambiguous path exists to handle.
var scanSessions = scanForMatch

// scanFor loads the resumable sessions matching filter. Live sessions are
// included deliberately: hiding one would turn "you cannot resume this, it is
// still running as pid N" into a silent "no session matched", which sends you
// hunting for a session that is right there.
func scanFor(filter string, limit int) ([]resume.Session, error) {
	paths, err := resumePaths()
	if err != nil {
		return nil, fmt.Errorf("locate session records: %w", err)
	}
	return resume.Scan(paths, resume.Opts{Filter: filter, Limit: limit, IncludeLive: true})
}

// scanForMatch is scanFor with ExactID enabled, matching matchSessions's rule
// that a filter naming a session's whole ID resolves to that session alone
// without scanning every other transcript on disk.
func scanForMatch(filter string, limit int) ([]resume.Session, error) {
	paths, err := resumePaths()
	if err != nil {
		return nil, fmt.Errorf("locate session records: %w", err)
	}
	return resume.Scan(paths, resume.Opts{Filter: filter, Limit: limit, IncludeLive: true, ExactID: true})
}

// resumeMatches is what the filters found.
type resumeMatches struct {
	// sessions is every match once, in filter order, newest first in each.
	sessions []resume.Session
	// ambiguous means some filter matched more than one session.
	ambiguous bool
	// cut means some filter's matches stopped at the limit.
	cut bool
}

// matchSessions scans for each filter (none means every recent session). A
// filter that matches nothing fails the whole run: resuming the others would
// hide that one of the named sessions did not come back.
func matchSessions(filters []string, limit int) (resumeMatches, error) {
	scans := filters
	if len(scans) == 0 {
		scans = []string{""}
	}
	var m resumeMatches
	seen := map[string]bool{}
	for _, filter := range scans {
		found, err := scanSessions(filter, limit)
		if err != nil {
			return resumeMatches{}, err
		}
		// A filter also matches names and folders, and a folder can hold another
		// session's id. A whole id means that session alone.
		if i := slices.IndexFunc(found, func(s resume.Session) bool { return s.ID == filter }); i >= 0 {
			found = found[i : i+1]
		}
		if len(found) == 0 && filter == "" {
			return resumeMatches{}, WithExitCode(errors.New("no recent sessions found"), exitFailed)
		}
		if len(found) == 0 {
			hint := ""
			if len(filters) > 1 {
				hint = "; nothing was resumed (each argument is a filter, and a prompt goes after --)"
			}
			return resumeMatches{}, WithExitCode(fmt.Errorf("no session matched %q — try `forgectl resume ls` to see what's there%s", safeTitle(filter), hint), exitFailed)
		}
		m.ambiguous = m.ambiguous || len(found) > 1
		m.cut = m.cut || sessionPickerNote(len(found), limit, 1) != ""
		for _, s := range found {
			if !seen[s.ID] {
				seen[s.ID] = true
				m.sessions = append(m.sessions, s)
			}
		}
	}
	return m, nil
}

// runResume is the pick-then-resume path.
func runResume(cmd *cobra.Command, deps module.Deps, filters []string, limit int, flags resumeFlags) error {
	if flags.herdr && flags.prompt != "" {
		return WithExitCode(errPromptNeedsOne, exitUsage)
	}
	found, err := matchSessions(filters, limit)
	if err != nil {
		return err
	}
	picked := found.sessions
	switch {
	case !found.ambiguous:
		// A filter that hits one session skips the picker, so nothing would
		// otherwise show WHAT is about to be resumed. That matters more
		// than convenience: resuming means chdir'ing into a directory read
		// off disk and exec'ing claude there under a posture that defaults
		// to --allow-dangerously-skip-permissions, at which point claude
		// loads that directory's own .claude/settings.json — hooks
		// included. The operator should see the target first.
		for _, s := range picked {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "forgectl: one match — %s\n", sessionRow(s))
		}
	case flags.dryRun || !isInteractiveTTY():
		// Nobody can answer the picker, or nobody should be asked: --dry-run
		// declares non-interactive intent, and isInteractiveTTY requires BOTH
		// stdin and stdout to be terminals. The stdout half is not about
		// /dev/tty being absent — a piped run from a real terminal still has
		// one. It is that a piped stdout means the output is being consumed,
		// and a TUI drawn over it corrupts what the caller is reading.
		// Opening the picker anyway is what ADR-0008 rule 1 forbids.
		return ambiguousMatch(cmd, picked, filters, flags.dryRun)
	default:
		note := ""
		if found.cut {
			note = sessionPickerNote(len(picked), limit, len(filters))
		}
		if picked, err = pickSessionsFn(picked, deps.Theme, note); err != nil {
			return WithExitCode(err, exitFailed)
		}
	}
	if len(picked) == 1 && !flags.herdr {
		return resumeSessionWith(cmd, deps.Cfg, deps.LegacyBoundary, picked[0], flags)
	}
	if flags.prompt != "" {
		return WithExitCode(errPromptNeedsOne, exitUsage)
	}
	return resumeInHerdr(cmd, deps, picked, flags)
}

// ambiguousMatch is the headless answer to "which of these did you mean".
//
// The picker is the interactive answer, and it is the wrong one twice over:
// --dry-run declares non-interactive intent, and a run whose stdin or stdout
// is not a terminal has nobody to prompt or nothing safe to draw over. With
// stdin redirected huh fails outright with a /dev/tty error that describes
// forgectl's internals rather than the caller's problem. ADR-0008 rule 1 names
// the substitute — print the candidate set, one per line, and exit non-zero.
//
// Exit 1 rather than a code of its own: the repo draws the 1-vs-2 line by what
// RECOVERS the call, and an ambiguous filter recovers the same way a no-match
// does, by changing the filter. A caller that must tell the two apart gets it
// free — candidates on stdout versus nothing.
func ambiguousMatch(cmd *cobra.Command, sessions []resume.Session, filters []string, dryRun bool) error {
	out := cmd.OutOrStdout()
	// Payload to stdout (ADR-0008 rule 5): the candidate list is the answer
	// to the question the caller asked, so it must survive a pipe.
	l := layoutFor(sessions, writerWidth(out))
	for _, s := range sessions {
		_, _ = fmt.Fprintln(out, sessionRowWidth(s, l))
	}

	matched := "recent sessions to choose from"
	if len(filters) > 0 {
		quoted := make([]string, len(filters))
		for i, f := range filters {
			quoted[i] = strconv.Quote(safeTitle(f))
		}
		matched = "sessions matched " + strings.Join(quoted, ", ")
	}
	reason := "there is no terminal to pick on"
	if dryRun {
		reason = "--dry-run never prompts"
	}
	// Every clause of the recovery must be followable from what the caller was
	// just handed. The rows carry name/repo/branch, NOT ids (sessionRowWidth
	// falls back to the id only when a name is absent), so telling a scripted
	// caller to "pass a session id" points at something this output does not
	// contain — `resume ls --json` is where ids actually live.
	return WithExitCode(fmt.Errorf(
		"%d %s, and %s — narrow the filter, or get a session id from `forgectl resume ls --json`; the candidates are on stdout",
		len(sessions), matched, reason), 1)
}

// pickSessionsFn is the picker seam. A test cannot let the real picker run:
// huh opens /dev/tty directly, which EXISTS whenever `go test` is started from
// a terminal even with stdout piped, so an unstubbed picker HANGS locally and
// only fails in CI. Stubbing it is what makes "the picker was not reached" a
// deterministic assertion.
var pickSessionsFn = pickSessions

// pickSessions runs the multi-select and returns the chosen sessions in list
// order, never none. Options are keyed by session id so a selection
// round-trips unambiguously (the same reason pickPRs keys on a ref).
// note is a line about what the list leaves out (sessionPickerNote), or empty.
func pickSessions(sessions []resume.Session, th theme.Theme, note string) ([]resume.Session, error) {
	w, h := terminalSize()
	sel := newSessionSelect(sessions, w, note, th.Styles().Muted.Render)
	form := keymap.Suspendable(huh.NewForm(huh.NewGroup(sel))).WithKeyMap(sessionPickerKeys()).WithTheme(th.Huh())
	// Without a height the list is as tall as the history and the title
	// scrolls off the top of a short terminal; with one huh scrolls the rows.
	if h > 0 {
		form = form.WithHeight(h - 1)
	}
	if err := form.Run(); err != nil {
		return nil, err
	}
	chosen := sel.chosen()
	var out []resume.Session
	for _, s := range sessions {
		if slices.Contains(chosen, s.ID) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no session selected")
	}
	return out, nil
}

// newSessionSelect builds the picker's field, its rows sized to width.
func newSessionSelect(sessions []resume.Session, width int, note string, muted func(...string) string) sessionSelect {
	// The label stays plain text: huh's `/` filter matches against it, so an
	// SGR escape in it would be matchable (`m`, `[`). A running session shows
	// `(running)` in its row, which says it cannot be continued without
	// colour, so no dimming is needed.
	opts := make([]huh.Option[string], len(sessions))
	layout := layoutPicker(sessions, width)
	seen := map[string]int{}
	for i, s := range distinctRows(sessions, layout) {
		row := layout
		text := sessionPickerLabel(s, layout)
		row.twin = seen[text]
		seen[text]++
		opts[i] = huh.NewOption(sessionPickerLabel(s, row), s.ID)
	}
	sel := sessionSelect{shown: len(sessions), note: note, width: width, muted: muted}
	sel.MultiSelect = huh.NewMultiSelect[string]().
		Title("Recent sessions").
		Description(sel.placeholderDescription()).
		Options(opts...).
		// Without a height, huh takes the title and header out of the row
		// count and shows too few rows. The form shrinks one that is too tall.
		Height(1 + sel.headerLines() + len(opts))
	return sel
}

// rowLayout is one render's column widths, in runes.
type rowLayout struct{ name, repo, branch int }

// Column bounds. The floors keep a column identifiable when space is tight;
// the caps stop one long value from starving the others on a wide terminal.
const (
	minNameCol, maxNameCol     = 16, 52
	minRepoCol, maxRepoCol     = 8, 28
	minBranchCol, maxBranchCol = 6, 24
	// tailWidth reserves the trailing columns the layout does not pad: the
	// relative time at its widest (a bare "2026-07-30" once a session is over
	// a month old, 10) plus the longest annotation ("  (running, pid 123456)",
	// 23), with a little headroom. Undercounting here does not truncate — it
	// wraps the row, which is worse.
	tailWidth = 36
)

// defaultLayout is what a non-terminal render uses: stable widths, so piped
// output does not reflow depending on who is watching.
var defaultLayout = rowLayout{name: 28, repo: 22, branch: 18}

// writerWidth reports the usable width of the writer actually being rendered
// to, or 0 when it is not a terminal.
//
// Asking about os.Stdout would be the wrong question: printSessions renders to
// cmd.OutOrStdout(), which a caller can redirect to a pipe, a file, or a test
// buffer while the process's own stdout is still a tty. That combination would
// have laid out piped output at terminal widths — reflow depending on who was
// watching, which is exactly what the non-terminal fallback exists to prevent.
func writerWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	fd := int(f.Fd())
	if !term.IsTerminal(fd) {
		return 0
	}
	width, _, err := term.GetSize(fd)
	if err != nil || width <= 0 {
		return 0
	}
	return width
}

// terminalWidth reports the width of the process's own stdout — what the
// picker renders to, since huh drives the terminal directly rather than a
// writer we hand it.
func terminalWidth() int { return writerWidth(os.Stdout) }

// terminalSize reports the process's own stdout as columns and rows, or 0, 0
// when it is not a terminal.
func terminalSize() (cols, rows int) {
	fd := int(os.Stdout.Fd())
	if !term.IsTerminal(fd) {
		return 0, 0
	}
	cols, rows, err := term.GetSize(fd)
	if err != nil || cols <= 0 || rows <= 0 {
		return 0, 0
	}
	return cols, rows
}

// layoutFor sizes the columns to the CONTENT and then to the TERMINAL.
//
// Fixed widths were wrong in both directions at once: they clipped names that
// would have fit on a wide terminal while padding the branch column to 18, so
// a list where almost every branch is "main" spent a quarter of the row on
// whitespace. Repo and branch are therefore measured against what is actually
// in them, and the name — the column that identifies the row — takes whatever
// is left over.
func layoutFor(sessions []resume.Session, width int) rowLayout {
	if width <= 0 {
		return defaultLayout
	}
	l := rowLayout{name: minNameCol, repo: minRepoCol, branch: minBranchCol}
	for _, s := range sessions {
		l.repo = max(l.repo, displayWidth(s.Repo))
		l.branch = max(l.branch, displayWidth(s.Branch))
	}
	l.repo = min(l.repo, maxRepoCol)
	l.branch = min(l.branch, maxBranchCol)

	// Budget for the three padded columns: the terminal less the reserved
	// tail and the three single-space separators between four columns.
	avail := width - tailWidth - 3
	if avail <= minNameCol+minRepoCol+minBranchCol {
		// Genuinely too narrow for all three floors. Nothing fits; use the
		// floors and let the terminal wrap rather than rendering columns so
		// thin they identify nothing.
		return rowLayout{name: minNameCol, repo: minRepoCol, branch: minBranchCol}
	}

	l.name = min(avail-l.repo-l.branch, maxNameCol)
	if l.name < minNameCol {
		// The content-sized repo and branch have squeezed the name below its
		// floor. Take the space back from them — widest-capped first — rather
		// than letting a long repo name push the row past the terminal, which
		// wraps instead of clipping and is the worse failure.
		deficit := minNameCol - l.name
		give := min(deficit, l.branch-minBranchCol)
		l.branch -= give
		deficit -= give
		l.repo -= min(deficit, l.repo-minRepoCol)
		l.name = minNameCol
	}
	return l
}

// sessionRow renders one picker row at the default layout — the shape tests
// and non-terminal callers get.
func sessionRow(s resume.Session) string {
	return sessionRowWidth(s, defaultLayout)
}

// sessionRowWidth renders one row at an explicit layout. Every field is
// disk-sourced, so every field goes through a capped helper (termcap.go).
func sessionRowWidth(s resume.Session, l rowLayout) string {
	name := s.Name
	if name == "" {
		name = s.ID
	}
	row := fmt.Sprintf("%s %s %s %s",
		cell(safeTitle(name), l.name),
		cell(safeTitle(s.Repo), l.repo),
		cell(safeLabel(s.Branch), l.branch),
		relativeTime(s.LastActive))
	switch {
	case s.Live:
		row += fmt.Sprintf("  (running, pid %d)", s.Pid)
	case !s.ParkedAt.IsZero():
		row += "  (parked)"
	case len(s.Tasks) > 0:
		row += fmt.Sprintf("  (%d tasks)", len(s.Tasks))
	}
	return row
}

// displayWidth measures a string in TERMINAL CELLS, not runes.
//
// The distinction is not pedantic here: a CJK ideograph or an emoji occupies
// two cells, a combining mark occupies none, and a session name is arbitrary
// text someone typed at /rename or a model generated as an ai-title. Measuring
// runes made a name with wide characters overflow its column and shove every
// column after it out of alignment — the exact defect the fixed widths were
// replaced to fix, reintroduced one layer down.
func displayWidth(s string) int { return ansi.StringWidth(s) }

// resumeFlags are `forgectl resume`'s behavior flags.
type resumeFlags struct {
	fork, dryRun bool
	// keepMode is --keep-permission-mode: resume in the session's last
	// recorded permission mode instead of the posture's. A restart run's
	// relaunch line sets it (forgectl#1332).
	keepMode bool
	// noDanger is --no-danger: allow_danger off for this resume (CAM-2422),
	// OR'd with FORGECTL_LAUNCH_NO_DANGER.
	noDanger bool
	// herdr is --herdr: open a herdr-app tab even for one session.
	herdr bool
	// prompt is everything after "--": the resumed session's first prompt,
	// appended last to claude's argv behind its own "--". Empty means none.
	prompt string
}

// resumeSession resumes s with the posture's own permission mode. See
// resumeSessionWith.
func resumeSession(cmd *cobra.Command, cfg config.Config, boundary *config.LegacyMigrationBoundary, s resume.Session, fork, dryRun bool) error {
	return resumeSessionWith(cmd, cfg, boundary, s, resumeFlags{fork: fork, dryRun: dryRun})
}

// resumeSessionWith restores the session's tasks, moves into its directory,
// and replaces this process with claude, under flags.
func resumeSessionWith(cmd *cobra.Command, cfg config.Config, boundary *config.LegacyMigrationBoundary, s resume.Session, flags resumeFlags) error {
	fork, dryRun := flags.fork, flags.dryRun
	errOut := cmd.ErrOrStderr()

	// First, so the live-session refusal below never suggests --fork for a
	// session a fork would also give every tool.
	if err := refuseReadOnlySession(s.ID); err != nil {
		return err
	}

	// The one failure mode this feature introduces. Two claude processes
	// CONTINUING one transcript is corruption, not a resume — so it is
	// refused rather than warned about, and the pid is named so the session
	// is findable. --fork is the documented way past it, and it is a real
	// escape rather than a suggestion: a fork only READS the transcript and
	// writes to a new session of its own, so it does not contend.
	//
	// Exit 2, not 1, because this is the one refusal a caller can act on: it
	// is recoverable with --fork, where "no session matched" is not. The
	// binary already draws that 1-vs-2 line elsewhere (`env check`).
	//
	// Held as a value rather than returned here so --dry-run can still
	// DESCRIBE a run it would block. A dry-run that refuses to tell you what
	// it would have done is not an inspection surface, and inspecting a
	// running session is the common case for one.
	var blocked error
	if s.Live && !fork {
		blocked = WithExitCode(fmt.Errorf(
			"session %s (%s) is still running as pid %d — continuing it a second time would corrupt the transcript; switch to that terminal, or pass --fork to branch a new session off it",
			safeName(s), safeLabel(s.ID), s.Pid), 2)
	}
	// Refuse immediately unless this is a dry-run. Deferring it would make the
	// refusal depend on claude being installed and the cwd still existing,
	// neither of which is relevant to "that session is already running".
	if blocked != nil && !dryRun {
		return blocked
	}
	if s.Cwd == "" {
		return WithExitCode(fmt.Errorf("session %s has no recorded working directory to resume into", safeLabel(s.ID)), exitFailed)
	}

	// Confirm the target is a real directory BEFORE anything writes. Task
	// restore used to run first, so a resume that then failed on a deleted
	// repo had already written files and announced doing so — a side effect
	// on an otherwise-failed command.
	//
	// Sanitize BOTH the path and the error text on the way out. This is the
	// most reachable escape sink in the file — os.Chdir fails precisely when
	// the path is malformed — and %w would have re-printed the raw path a
	// second time inside the wrapped *os.PathError, so sanitizing only s.Cwd
	// would have left the hole open.
	if fi, err := os.Stat(s.Cwd); err != nil || !fi.IsDir() {
		return WithExitCode(fmt.Errorf("session %s records a working directory that is not there: %s",
			safeLabel(s.ID), safeColumnPath(s.Cwd)), 1)
	}

	lc, _ := resolveLaunchConfig(boundary, cfg, "")
	// Resolve is a pure function of the config and an arbitrary cwd, so
	// resuming into another repo gets that repo's profile for free — no
	// per-project config loading.
	profile, err := launch.Resolve(lc, s.Cwd)
	if err != nil {
		return termsafe.Error(err)
	}
	claudePath, err := launch.ClaudePath(lc.Defaults)
	if err != nil {
		return err
	}
	if profile.Custom != nil {
		// A resume always runs claude, and a declared harness's model names
		// another vendor's. The permission mode carries over: it is spelled
		// the same for both.
		profile.Harness, profile.Custom = "claude", nil
		profile.Model = launch.DefaultModelFor("claude")
		profile.Effort = launch.EffortForModel(profile.Model)
	}
	// claude inherits this stdout through the exec. Off a terminal it runs as
	// if given --print, so `echo task | forgectl resume <filter> | tee log`
	// resumes unattended. The resume therefore withholds the one flag print
	// mode withholds for safety, as `forgectl launch` does: allow_danger never
	// makes bypass reachable in an unattended run (forgectl#899). Everything
	// else ResumeArgs sets stays. --dry-run reports the argv a run with the
	// same stdout would get.
	if !launchStdoutIsTerminal() {
		profile.AllowDanger = false
	}
	// --no-danger, or FORGECTL_LAUNCH_NO_DANGER, turns allow_danger off and
	// refuses a bypassPermissions posture (CAM-2422). Before the mode carry
	// below, so --keep-permission-mode cannot carry bypass back in.
	noDanger, noDangerWarn := noDangerFromEnv(os.LookupEnv)
	if noDangerWarn != "" {
		_, _ = fmt.Fprintln(errOut, "forgectl: "+noDangerWarn)
	}
	if noDanger || flags.noDanger {
		var note string
		if profile, note, err = launch.ApplyNoDanger(profile, nil); err != nil {
			return WithExitCode(termsafe.Error(err), exitUsage)
		}
		if note != "" {
			_, _ = fmt.Fprintln(errOut, "forgectl: note: "+note)
		}
	}
	// One pass over the transcript serves both --keep-permission-mode and
	// Code Mode.
	modes := transcriptModes(s, flags.keepMode)
	// After the AllowDanger clear, so an unattended resume can never carry
	// bypassPermissions in through the transcript either.
	if flags.keepMode {
		var note string
		profile, note = launch.CarryPermissionMode(profile, modes.PermissionMode)
		_, _ = fmt.Fprintf(errOut, "forgectl: %s\n", note)
	}
	args := launch.ResumeArgs(profile, s.ID, fork)
	// Last and behind "--": --add-dir is variadic and would swallow a bare
	// prompt, and a prompt starting with "-" would otherwise parse as a flag.
	if flags.prompt != "" {
		args = append(args, "--", flags.prompt)
	}
	// A session started in Code Mode cannot be resumed without it: claude
	// refuses with "started in Code Mode (experimental), which is off". The
	// transcript says whether it was, so no flag is needed (forgectl#1534).
	codeMode := modes.CodeMode

	// Before the dry-run branch and before any task is restored: a refusal here
	// is a pure function of the config, so it must not arrive after this command
	// has written to disk, and --dry-run's contract below is that its exit code
	// is the one the real run would give.
	//
	// Exit 2, not 1: resume.md decodes exit 1 as "no session matched, change
	// the filter", and no filter change can fix a bad launch_profile. 2 is the
	// refusal code this file already uses for the live-session case, and the
	// code `launch` and `surface launch` give for this same config.
	injected, unset, err := injectedLaunchEnv(cfg)
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitUsage)
	}

	// --dry-run is the headless escape. Resuming exec-replaces this process
	// with an INTERACTIVE claude (ResumeArgs injects --resume and --exclude-dynamic-
	// system-prompt-sections, which rule out a -p/--print form), so without this there is no way to ask "what would
	// this do" from a script. Matches `pr <ref> --dry-run` and
	// `workflow run --dry-run`.
	if dryRun {
		out := cmd.OutOrStdout()
		_, _ = fmt.Fprintf(out, "session %s\n", safeLabel(s.ID))
		_, _ = fmt.Fprintf(out, "name    %s\n", safeName(s))
		_, _ = fmt.Fprintf(out, "cwd     %s\n", safeColumnPath(s.Cwd))
		// Escaped and NOT capped: this line is the review of what resume would
		// exec, and a cut would hide the tail of the argv (#782's rule). Each
		// item is shell-quoted, so a prompt or path with a space reads (and
		// pastes) as one argument.
		_, _ = fmt.Fprintf(out, "exec    %s\n", termsafe.QuoteArgv(append([]string{claudePath}, args...)))
		if codeMode {
			_, _ = fmt.Fprintf(out, "env     %s=1 (the session was started in Code Mode)\n", resume.CodeModeEnv)
		}
		_, _ = fmt.Fprintf(out, "tasks   %d held%s\n", len(s.Tasks), forkTaskNote(fork))
		if blocked != nil {
			_, _ = fmt.Fprintf(out, "blocked live — pid %d; add --fork to branch instead\n", s.Pid)
		}
		// Exits with the code the real run would, so a script can trust the
		// dry-run's verdict and not just its text.
		return blocked
	}

	// Tasks go back BEFORE the exec: once syscall.Exec replaces this
	// process there is no "after".
	//
	// Not on a fork, though, and the reason is structural rather than
	// cautious: a fork starts a NEW session id, so it reads a task directory
	// whose name cannot be known until after the exec that creates it.
	// Restoring into the original session's directory would write where the
	// forked session never looks — and when the original is still live, that
	// write lands in a directory it is actively using.
	//
	// The fork notice prints UNCONDITIONALLY, including at zero tasks. It
	// used to be suppressed when there was nothing to restore — which is the
	// state of every machine without the Stop hook wired, so the warning went
	// quiet exactly where the operator was least protected.
	switch {
	case fork:
		_, _ = fmt.Fprintf(errOut, "forgectl: forking — %d snapshotted task(s) not restored; a fork starts a new session, which reads its own task list\n", len(s.Tasks))
	default:
		if paths, err := resumePaths(); err == nil {
			switch res, err := resume.RestoreFor(paths, s.ID); {
			case err != nil:
				// A failed rescue must not block the resume — the
				// session itself is the thing being recovered.
				_, _ = fmt.Fprintf(errOut, "forgectl: could not restore tasks: %s\n", safeText(termsafe.Error(err).Error()))
			case res.Written > 0:
				_, _ = fmt.Fprintf(errOut, "forgectl: restored %d task(s)\n", res.Written)
			}
		}
	}

	if err := os.Chdir(s.Cwd); err != nil {
		return WithExitCode(fmt.Errorf("enter %s: %w", termsafe.QuotePath(s.Cwd), termsafe.Error(err)), exitFailed)
	}

	// Same layering BuildInvocation does: removals hit the inherited snapshot
	// only, so a profile Env entry naming a removed variable still lands.
	//
	// The Code Mode variable goes on last: without it claude refuses the
	// resume, so neither an inherited value nor a profile entry may turn it off.
	layered := launch.LayerProfileEnv(injected, profile.Env)
	if codeMode {
		layered = launch.MergeMaps(layered, map[string]string{resume.CodeModeEnv: "1"})
	}
	env := launch.MergeEnv(launch.StripEnv(withoutClaudeInbox(os.Environ()), unset), layered)
	if codeMode {
		_, _ = fmt.Fprintf(errOut, "forgectl: the session was started in Code Mode; setting %s=1\n", resume.CodeModeEnv)
	}
	_, _ = fmt.Fprintf(errOut, "forgectl: resuming %s in %s\n", safeName(s), termsafe.QuotePath(s.Cwd))
	slog.Debug("Preparing to exec claude for a resume.", "session", s.ID, "cwd", s.Cwd, "fork", fork)

	// After the chdir, so a failed chdir records nothing, and after the task
	// restore, whose failure is deliberately non-blocking — a resume that
	// warned about tasks and then execed is still an accepted attempt. The
	// row carries the fork boolean forgectl already resolved and nothing else
	// about the session: no id, no cwd, no task count.
	sessionMode := launch.UsageSessionResume
	if fork {
		sessionMode = launch.UsageSessionFork
	}
	recordUsageSilently(cfg.Launch.UsageStats,
		newLaunchUsageEvent(profile.Harness, profile.Model, sessionMode, launch.UsagePostureDefault))
	return execHarness("", claudePath, args, env)
}

// refuseReadOnlySession refuses the session of a `surface launch --read-only`
// worker, open or closed. A resume takes its flags from the launch profile, so
// it would have every tool back in the operator's checkout, with text from
// outside the repository already in its transcript. When the record cannot be
// read the resume is refused too.
func refuseReadOnlySession(id string) error {
	readOnly, err := worker.IsReadOnlySession(id)
	switch {
	case err != nil:
		return WithExitCode(fmt.Errorf("cannot tell whether session %s belongs to a read-only worker, so it is not resumed: %w", safeLabel(id), termsafe.Error(err)), exitUsage)
	case readOnly:
		return WithExitCode(fmt.Errorf("session %s belongs to a read-only worker, and a resume or fork would give it every tool; start a new one with `forgectl surface launch --read-only`", safeLabel(id)), exitUsage)
	}
	return nil
}

// transcriptModes reads s's transcript once for the modes a resume carries:
// the last permission mode (when wantPerm is set for --keep-permission-mode,
// checked by launch.CarryPermissionMode) and whether Code Mode was last on.
// Both are zero when the transcript cannot be read.
func transcriptModes(s resume.Session, wantPerm bool) resume.Modes {
	paths, err := resumePaths()
	if err != nil {
		return resume.Modes{}
	}
	return resume.ReadModesFor(paths, s.ID, s.Cwd, wantPerm)
}

// forkTaskNote annotates the dry-run task line so a fork's task behavior is
// visible without running it.
func forkTaskNote(fork bool) string {
	if fork {
		return " (not restored — forking starts a new session)"
	}
	return ""
}

// newResumeLsCmd builds `forgectl resume ls` — the inspection surface.
func newResumeLsCmd() *cobra.Command {
	var asJSON, parked bool
	var limit int

	cmd := &cobra.Command{
		Use:   "ls [filter]",
		Short: "List recent Claude Code sessions without resuming one",
		Long: `ls prints the same rows the picker shows, without acting on them: name,
repo, branch, last activity, liveness, and how many tasks are held for rescue.
Unlike the parent command it never execs anything.

--json emits one record per session on stdout; the "N session(s)" count goes to
stderr, so stdout stays pipeable. Fields:

  id           session uuid; always present
  name         display name; ABSENT when unknown
  name_source  where name came from: rename | store | custom-title | ai-title | lane
  repo         basename of cwd; absent when no cwd is recorded
  branch       git branch from the transcript; absent when unknown
  cwd          always present
  last_active  RFC3339 UTC
  last_prompt  FIRST LINE of the last prompt, truncated for display — absent
               when unknown, and never the full prompt text
  version      Claude Code version that wrote the session; absent when unknown
  live         bool; true when the session's process is still running
  pid          absent unless live
  tasks        COUNT of snapshotted task bodies held, not the bodies
  parked_at    RFC3339 UTC time ` + "`resume park`" + ` stopped it; absent unless parked

--parked lists every parked session and nothing else; --limit does not apply.

Fields marked absent are omitted from the object entirely rather than emitted
as null. Use live/pid to pre-check before calling the parent command, which
refuses a running session with exit 2.

EXIT CODES DIFFER FROM THE PARENT: ls exits 0 even when nothing matches (an
empty list is not an error), emitting [] under --json. Do not use it as a
guard for a following resume.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			filter := ""
			if len(args) == 1 {
				filter = args[0]
			}
			scan := scanFor
			if parked {
				scan = scanParked
			}
			sessions, err := scan(filter, limit)
			if err != nil {
				return err
			}
			if parked && len(sessions) == 0 && !asJSON {
				msg := "no parked sessions"
				if filter != "" {
					msg = "no parked session matched " + safeText(fmt.Sprintf("%q", filter))
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), msg)
				return err
			}
			return printSessions(cmd.OutOrStdout(), cmd.ErrOrStderr(), sessions, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON records instead of a table")
	cmd.Flags().BoolVar(&parked, "parked", false, "list only the sessions 'resume park' stopped, all of them")
	cmd.Flags().IntVar(&limit, "limit", resume.DefaultLimit, "how many recent sessions to list")
	return cmd
}

// sessionDTO is the stable --json shape for `resume ls`.
type sessionDTO struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	NameSource string `json:"name_source,omitempty"`
	Repo       string `json:"repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Cwd        string `json:"cwd"`
	LastActive string `json:"last_active"`
	LastPrompt string `json:"last_prompt,omitempty"`
	Version    string `json:"version,omitempty"`
	Live       bool   `json:"live"`
	Pid        int    `json:"pid,omitempty"`
	Tasks      int    `json:"tasks"`
	ParkedAt   string `json:"parked_at,omitempty"`
}

// printSessions renders `resume ls`.
//
// Every field is disk-sourced and untrusted — a session name is whatever was
// typed at /rename, and an ai-title is model-generated — so each path applies
// the control built for its own sink. The text path quotes the row cells and
// the cwd through the capped helpers in termcap.go, and the prompt line through safePrompt, which also
// caps its length.
// The JSON path passes the stored value through and lets writeJSON's
// termsafe.JSONEncoder escape it, because a `resume ls --json | jq -r .cwd`
// must return a path that still resolves.
func printSessions(out, errOut io.Writer, sessions []resume.Session, asJSON bool) error {
	if asJSON {
		dto := make([]sessionDTO, 0, len(sessions))
		for _, s := range sessions {
			parkedAt := ""
			if !s.ParkedAt.IsZero() {
				parkedAt = s.ParkedAt.UTC().Format(time.RFC3339)
			}
			dto = append(dto, sessionDTO{
				ParkedAt: parkedAt,
				ID:       s.ID, Name: s.Name, NameSource: s.NameSource,
				Repo: s.Repo, Branch: s.Branch, Cwd: s.Cwd,
				LastActive: s.LastActive.UTC().Format(time.RFC3339), LastPrompt: s.LastPrompt,
				Version: s.Version, Live: s.Live, Pid: s.Pid, Tasks: len(s.Tasks),
			})
		}
		return writeJSON(out, dto)
	}
	if len(sessions) == 0 {
		_, _ = fmt.Fprintln(out, "no recent sessions")
		return nil
	}
	// Same layout rule as the picker, but measured against the writer we are
	// actually rendering to: sized to the terminal when there is one, fixed
	// when the output is piped so a consumer sees stable columns.
	l := layoutFor(sessions, writerWidth(out))
	for _, s := range sessions {
		_, _ = fmt.Fprintln(out, sessionRowWidth(s, l))
		_, _ = fmt.Fprintf(out, "\t%s\n", safeColumnPath(s.Cwd))
		if s.LastPrompt != "" {
			_, _ = fmt.Fprintf(out, "\t%s\n", safePrompt(s))
		}
	}
	_, _ = fmt.Fprintf(errOut, "%d session(s)\n", len(sessions))
	return nil
}

// newResumeSnapshotCmd builds `forgectl resume snapshot` — the capture verb.
func newResumeSnapshotCmd() *cobra.Command {
	var quiet bool

	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Capture what a live session's exit would destroy",
		Long: `snapshot records, for every currently-running Claude Code session, the
things that do not survive its exit: the /rename name (which lives only in the
live-process registry) and the task bodies (which Claude Code deletes). It also
records which task directory belongs to which session — an association nothing
on disk keeps.

It is built to run from a Stop hook at every turn end, so it is cheap,
idempotent, and ALWAYS EXITS 0. A capture failure is reported on stderr and
never becomes a failed turn.

The store self-prunes, at most once a day. What retires a record is TRANSCRIPT
EXISTENCE, not a fixed age: a snapshot is worth keeping exactly as long as
'claude --resume' can still open that session, and how long that is depends on
Claude Code's own transcript retention, which is operator-configurable. A record
whose transcript survives is KEPT, however old it is — age never overrides a
session you can still open. A 180-day ceiling applies only to records whose
transcript is already gone, and exists to retire those even on a machine where
the transcript lookup itself is failing.

Pruning refuses to run away: a pass that would retire most of the store deletes
nothing and says so on stderr, because that is what a broken transcript lookup
looks like. Set FORGECTL_RESUME_NO_PRUNE to any non-empty value to disable
pruning entirely.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			runResumeSnapshot(cmd, quiet)
			return nil
		},
	}
	cmd.Flags().BoolVar(&quiet, "quiet", false, "write nothing to stdout (for hook use)")
	return cmd
}

// runResumeSnapshot has no error return by design: it is wired to a hook, and
// nothing it can encounter is worth breaking a turn over.
func runResumeSnapshot(cmd *cobra.Command, quiet bool) {
	errOut := cmd.ErrOrStderr()
	paths, err := resumePaths()
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "forgectl: snapshot skipped: %s\n", safeText(termsafe.Error(err).Error()))
		return
	}
	res := resume.Snapshot(paths, time.Now())
	for _, e := range res.Errs {
		_, _ = fmt.Fprintf(errOut, "forgectl: snapshot: %s\n", safeText(termsafe.Error(e).Error()))
	}
	slog.Debug("Successfully completed resume snapshot.",
		"sessions", res.Sessions, "tasks", res.Tasks, "learned", res.Learned,
		"pruned", res.Pruned, "swept", res.Swept, "errors", len(res.Errs))
	if quiet {
		return
	}
	line := fmt.Sprintf("snapshotted %d live session(s), %d task(s) held", res.Sessions, res.Tasks)
	if res.Pruned > 0 {
		line += fmt.Sprintf(", %d stale record(s) pruned", res.Pruned)
	}
	if res.Swept > 0 {
		line += fmt.Sprintf(", %d orphan file(s) deleted", res.Swept)
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), line)
}

// sessionNameMaxRunes caps a session label rendered in a line of prose. The
// label is transcript-derived, so nobody at the terminal chose its length
// (forgectl#864); the picker clips its own column separately.
const sessionNameMaxRunes = 256

// safeName is displayName made terminal-safe and bounded for a prose line.
func safeName(s resume.Session) string {
	return termsafe.SafeLineMax(displayName(s), sessionNameMaxRunes)
}

// sessionPromptMaxRunes caps the last-prompt line `resume ls` prints. The
// prompt is the first line of whatever was last typed or pasted, so nobody at
// the terminal chose its length (forgectl#871); JSON output carries it whole.
const sessionPromptMaxRunes = 256

// safePrompt is the session's last prompt made terminal-safe and bounded for
// its line in `resume ls`.
func safePrompt(s resume.Session) string {
	return termsafe.SafeLineMax(s.LastPrompt, sessionPromptMaxRunes)
}

// displayName is the session's best label, falling back to the id.
func displayName(s resume.Session) string {
	if s.Name != "" {
		return s.Name
	}
	return s.ID
}

// cell renders one fixed-width picker column: clipped if too long, padded if
// too short, measured in runes throughout.
//
// fmt's %-28s cannot do this job here. Its width is in BYTES, and truncate's
// ellipsis is three of them — so every clipped name overran its column and
// knocked the rest of the row out of alignment, on exactly the rows a picker
// most needs to stay readable. Session names and branches are non-ASCII often
// enough that this is the normal case, not an edge one.
func cell(s string, width int) string {
	s = truncate(s, width)
	if pad := width - displayWidth(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

// truncate clips a string to width terminal CELLS, marking the clip with an
// ellipsis. A non-positive width yields the empty string.
//
// ansi.Truncate does the cell accounting, which a rune slice cannot: it will
// not split a double-width character across the boundary, and it does not
// spend budget on zero-width combining marks.
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(s) <= width {
		return s
	}
	return ansi.Truncate(s, width, "…")
}

// relativeTime renders a timestamp the way the picker needs it: how long ago,
// not when. "3h ago" answers "is this the one I was just in"; an RFC3339 stamp
// makes you do the arithmetic.
func relativeTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.UTC().Format("2006-01-02")
	}
}

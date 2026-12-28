// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/progstatus"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/tui"
	"github.com/cameronsjo/forgectl/internal/workstate"
)

// errDeskDumbTerminal is the dashboard's refusal under TERM=dumb (#1152).
var errDeskDumbTerminal = tui.DumbTerminalError("desk: the dashboard", "desk --frame for one frame, or desk status")

// Unix-only seams: whether the process has a terminal on stdin and stdout
// (for the dashboard), on stdin alone (for `add -`), and on stdout alone
// (for `show --log - --live`, which reads its keys from the terminal).
var (
	deskHasTerminal = func() bool {
		return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	}
	deskStdinIsTerminal             = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
	deskStdoutHasTerminal           = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }
	deskStdin             io.Reader = os.Stdin
)

const (
	// deskFrameWidth and deskFrameHeight are --frame's size when $COLUMNS or
	// $LINES is unset or not a positive number.
	deskFrameWidth  = 80
	deskFrameHeight = 40
	// deskStatusDone is how many done items the text status lists.
	deskStatusDone = 20
	// deskShortSHA is how much of a hash the text status shows. Hashes are
	// never compared short; this is display only.
	deskShortSHA = 12
	// deskMaxItemBytes mirrors the desk's own 1 MiB item cap for stdin.
	deskMaxItemBytes = 1 << 20
	// deskWhatCols caps the WHAT text on a status line.
	deskWhatCols = 72
)

// openDeskDir resolves and opens the desk.
func openDeskDir(flag string) (*desk.Desk, error) {
	dir, err := resolveDeskDir(flag)
	if err != nil {
		return nil, err
	}
	return desk.Open(dir)
}

// errNoDesk marks a read verb pointed at a directory that is not a desk.
var errNoDesk = errors.New("not a desk")

// openReadDeskFor opens the desk for a verb that only reads (forgectl#1150):
// desk.OpenReadOnly, which creates, migrates, chmods and writes nothing, so a
// typo in --dir or DESK_DIR, or a project directory that happens to hold a
// done/ folder, is never turned into a desk or has its modes changed. A
// directory that is not a desk is an error wrapping errNoDesk that names the
// directory and how to check it; any other failure (a file at the path, a
// parent that cannot be read) is returned as itself.
func openReadDeskFor(flag, verb string) (*desk.Desk, error) {
	dir, err := resolveDeskDir(flag)
	if err != nil {
		return nil, err
	}
	d, err := desk.OpenReadOnly(dir)
	if errors.Is(err, desk.ErrNoDesk) {
		return nil, noDeskError(verb, dir)
	}
	return d, err
}

// requireDesk refuses a writing verb that acts on an existing item (skip)
// when the directory is not a desk, before Open would create one.
func requireDesk(flag, verb string) error {
	dir, err := resolveDeskDir(flag)
	if err != nil {
		return err
	}
	ok, err := desk.Present(dir)
	if err != nil {
		return err
	}
	if !ok {
		return noDeskError(verb, dir)
	}
	return nil
}

// noDeskError is the error a read verb returns for a directory that is not a
// desk.
func noDeskError(verb, dir string) error {
	return fmt.Errorf("%s: %s is %w; desk add creates one, so check --dir and DESK_DIR (forgectl config shows desk.dir)", verb, safePath(dir), errNoDesk)
}

// openDeskDirFor opens the desk and attaches the operator-signal clearing, so
// every verb that can take an item out of pending/ (a run, a skip, a Scan that
// skips a changed item) keeps the pane state in step.
func openDeskDirFor(cmd *cobra.Command, deps module.Deps, flag string) (*desk.Desk, error) {
	d, err := openDeskDir(flag)
	if err != nil {
		return nil, err
	}
	newDeskSignal(deps).attach(d)
	return d, nil
}

// openExistingDeskFor is openDeskDirFor for a verb that must not create a
// desk (desk run): a directory that is not a desk is a usage error (exit 2)
// that names it, so a mistyped --dir or DESK_DIR is not turned into an empty
// desk that then reports the item missing. The desk it opens has the same
// operator-signal clearing.
func openExistingDeskFor(cmd *cobra.Command, deps module.Deps, flag, verb string) (*desk.Desk, error) {
	if err := requireDesk(flag, verb); err != nil {
		if errors.Is(err, errNoDesk) {
			return nil, withJSONUsageCode(WithExitCode(err, deskExitUsage))
		}
		return nil, err
	}
	return openDeskDirFor(cmd, deps, flag)
}

func runDeskDashboard(cmd *cobra.Command, deps module.Deps, dirFlag string, frame bool) error {
	if !frame && !deskHasTerminal() {
		return WithExitCode(tui.ErrDeskNeedsTerminal, deskExitUsage)
	}
	if !frame && termIsDumb() {
		return WithExitCode(errDeskDumbTerminal, deskExitUsage)
	}
	if frame {
		return runDeskFrame(cmd, deps, dirFlag)
	}
	// The interactive dashboard is the desk's runner (y runs, s skips), the
	// pane `desk layout` starts before anything is queued, so it opens the
	// desk for writing and creates it when absent. --frame only reads.
	d, err := openDeskDirFor(cmd, deps, dirFlag)
	if err != nil {
		return err
	}
	defer d.Close() //nolint:errcheck // read side; nothing to flush
	// Every claim the dashboard makes (y and a) records run_by=dashboard.
	d.SetRunBy(desk.RunByDashboard)
	home, _ := deskUserHome() // display only: no home shows the full path
	ascii := deskNoIcons(cmd, deps)
	row := newDeskSignal(deps).statusRow(newProgramStatus(), home)
	opts := tui.DeskOptions{Version: meta.Version, Home: home, Theme: deps.Theme, ASCII: ascii}
	// An asks log that cannot be opened is said on the dashboard; the scripts
	// still show and run.
	if s, _, err := openAskStore(dirFlag); err != nil {
		opts.AsksErr = err
	} else {
		opts.Asks = s
	}
	if row != nil {
		opts.OnWaiting, opts.OnItemStart, opts.OnItemEnd = row.Waiting, row.ItemStarted, row.ItemEnded
	}
	return runDeskWithRow(row, func() error { return deskRunTUI(cmd.Context(), d, opts) })
}

// deskRunTUI is the dashboard's event loop; a seam for tests.
var deskRunTUI = tui.RunDesk

// runDeskWithRow runs the dashboard and ends its row however it returns: a
// crash (a panic the TUI recovered, or one still unwinding) reports the
// dashboard's own death, and every other return clears the row, so it never
// outlives the dashboard.
func runDeskWithRow(row *deskRow, run func() error) (err error) {
	returned := false
	defer func() { row.exit(!returned || tui.DeskCrashed(err)) }()
	err = run()
	returned = true
	return err
}

// runDeskFrame is `desk --frame`: one frame, read through a read-only open, so
// it creates, chmods and writes nothing. A directory that is not a desk prints
// a note on stderr and a not-found line, exit 0, as desk status does, unless
// asks are open there: desk ask makes only asks/, not a queue.
func runDeskFrame(cmd *cobra.Command, deps module.Deps, dirFlag string) error {
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return err
	}
	home, _ := deskUserHome() // display only: no home shows the full path
	out := deps.Theme.Writer(cmd.OutOrStdout(), os.Environ())
	opts := tui.DeskFrameOptions{Dir: tui.TildePath(dir, home), Theme: &deps.Theme, ASCII: deskNoIcons(cmd, deps)}
	opts.Asks, opts.AsksNote = readOpenAsks(dir)
	d, err := openReadDeskFor(dirFlag, "desk")
	if errors.Is(err, errNoDesk) {
		if len(opts.Asks) > 0 || opts.AsksNote != "" {
			return writeDeskFrame(out, &desk.Snapshot{}, opts)
		}
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "note: desk not found at %s; nothing queued (desk add creates it; forgectl config shows desk.dir)\n", safePath(dir)); err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "desk %s: not found; 0 waiting, 0 running, 0 done, 0 skipped\n", safeText(dir))
		return err
	}
	if err != nil {
		return err
	}
	defer d.Close() //nolint:errcheck // read-only
	return printDeskFrame(out, d, opts)
}

// readOpenAsks reads the asks log in dir through a read-only open, which
// creates nothing: the open asks, and what is wrong with the log, or "".
func readOpenAsks(dir string) ([]ask.Item, string) {
	s, err := ask.OpenReadOnly(dir, ask.WithClock(deskNow))
	if err != nil {
		return nil, "cannot open the asks log: " + safeText(err.Error())
	}
	return tui.LoadDeskAsks(s, deskNow())
}

// deskNoIcons reports whether the desk draws in ASCII: the root's
// --no-icons flag, or no_icons in the config, as the hub reads them.
func deskNoIcons(cmd *cobra.Command, deps module.Deps) bool {
	flag, err := cmd.Flags().GetBool("no-icons")
	return deps.Cfg.NoIcons || (err == nil && flag)
}

// printDeskFrame draws one frame of d the way the dashboard would. out is
// the theme's writer, so NO_COLOR and a pipe both drop the colour.
func printDeskFrame(out io.Writer, d *desk.Desk, opts tui.DeskFrameOptions) error {
	snap, err := d.Scan()
	if err != nil {
		return err
	}
	opts.Steps, opts.Records = map[string][]desk.StepStatus{}, map[string][]byte{}
	for _, it := range snap.Running {
		if data, _, err := d.Record(it.Name); err == nil {
			opts.Records[it.Name] = data
		}
		if it.Kind == desk.KindBatch {
			if s, err := d.BatchStatus(it.Name); err == nil {
				opts.Steps[it.Name] = s
			}
		}
	}
	tails, failSteps := tui.LoadDeskFailures(d, snap, deskNow())
	opts.FailTails = tails
	maps.Copy(opts.Steps, failSteps)
	return writeDeskFrame(out, snap, opts)
}

// writeDeskFrame prints one frame sized by $COLUMNS and $LINES.
func writeDeskFrame(out io.Writer, snap *desk.Snapshot, opts tui.DeskFrameOptions) error {
	width := envSize("COLUMNS", deskFrameWidth)
	height := envSize("LINES", deskFrameHeight)
	frame := tui.RenderDeskFrame(snap, width, height, deskNow(), opts)
	_, err := io.WriteString(out, frame+"\n")
	return err
}

// envSize reads a positive int from key, else def.
func envSize(key string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(deskGetenv(key))); err == nil && n > 0 && n <= 1000 {
		return n
	}
	return def
}

// deskAddJSON is `desk add --json`.
type deskAddJSON struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	SHA256   string   `json:"sha256"`
	Path     string   `json:"path"`
	Warnings []string `json:"warnings"`
	// Duplicate is true when an identical item was already waiting: nothing
	// was queued, and the other fields describe that item.
	Duplicate bool `json:"duplicate"`
	// Signal says what happened to the operator signal on this call, so a
	// caller can tell "nobody was told" from "already told": "sent" (this call
	// sent it), "already-sent" (a duplicate whose signal went out earlier),
	// "failed" (see warnings), or "none-enabled" (no signal can go out, so
	// none was sent and the item is not marked signalled).
	Signal string `json:"signal"`
	// Watch is the desk watch command to run in the background, set only
	// with --watch.
	Watch string `json:"watch,omitempty"`
}

// The values of deskAddJSON.Signal.
const (
	deskSignalSent        = "sent"
	deskSignalAlready     = "already-sent"
	deskSignalFailed      = "failed"
	deskSignalNoneEnabled = "none-enabled"
)

// deskSignalState names what happened to the operator signal on a `desk add`:
// whether this call tried (signalNow), how many signals failed, and whether
// any signal can go out at all.
func deskSignalState(signalNow bool, failures int, enabled bool) string {
	switch {
	case !signalNow:
		return deskSignalAlready
	case failures > 0:
		return deskSignalFailed
	case !enabled:
		return deskSignalNoneEnabled
	}
	return deskSignalSent
}

func runDeskAdd(cmd *cobra.Command, deps module.Deps, dirFlag, file string, o deskAddOpts) error {
	if err := checkAddFlags(file, o); err != nil {
		return err
	}
	// The watch= line must name the same desk; a --dir that cannot be
	// written as one shell word is refused before anything is queued.
	if o.watch {
		if _, err := deskWatchDirWords(dirFlag); err != nil {
			return deskUsage("desk add: --dir %w, so a watch= line could not name it", err)
		}
	}
	src := file
	if file == "-" {
		if deskStdinIsTerminal() {
			return deskUsage("desk add: stdin is a terminal; pipe the item in, or pass a file")
		}
		tmp, cleanup, err := stageStdin(o.name)
		if err != nil {
			return err
		}
		defer cleanup()
		src = tmp
	}
	data, err := desk.ReadSource(src)
	if err != nil {
		return err
	}
	if err := requireAddHeaders(o, data); err != nil {
		return err
	}
	d, err := openDeskDirFor(cmd, deps, dirFlag)
	if err != nil {
		return err
	}
	defer d.Close()            //nolint:errcheck // Add has already synced what it wrote
	sig := newDeskSignal(deps) // d already clears signals: openDeskDirFor attached them
	if pane, ok := sig.pane(); ok {
		d.SetSignalPane(pane)
	}
	if term, sel := deskQueuingTerminal(deskLookupEnv); term != "" {
		d.SetTerminal(term, sel)
	}
	// Where the item was staged from, as the stager reports it. SetStaging
	// records "" for a folder or session id that is not well-formed; a getwd
	// failure records no folder rather than failing the add.
	folder, _ := deskGetwd()
	d.SetStaging(folder, deskGetenv("CLAUDE_CODE_SESSION_ID"))
	what, why := strings.TrimSpace(o.what), strings.TrimSpace(o.why)
	signalWhat := what
	if signalWhat == "" {
		signalWhat = strings.TrimSpace(desk.ParseHeaders(data).What) // the signal names the item by its WHAT
	}
	var (
		a         desk.Added
		duplicate bool
	)
	a, duplicate, err = d.AddWith(src, desk.Headers{What: what, Why: why, TTY: o.tty, After: o.after}, !o.allowDuplicate)
	if err != nil {
		return err
	}
	// The item is queued; a signal that fails is a warning, not a failed add.
	// A duplicate queued nothing, so it signals only when the first attempt
	// never finished signalling (it died after queueing, or a signal failed):
	// the item would otherwise wait with nobody told.
	signalNow := !duplicate || !d.Signalled(a.Name)
	var signalFailures []string
	if signalNow {
		signalFailures = sig.queued(cmd.Context(), d, a, signalWhat)
	}
	warnings := a.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	for _, f := range signalFailures {
		warnings = append(warnings, "operator signal failed: "+f)
	}
	for _, n := range a.After {
		if !d.Known(n) {
			warnings = append(warnings, "--after "+n+" names no item waiting, running, or done with a recorded exit code; "+a.Name+" stays held until one of that name finishes with exit 0")
		}
	}
	signal := deskSignalState(signalNow, len(signalFailures), sig.enabled())
	if signal == deskSignalSent {
		// Recorded only when a signal went out and none failed, so a failed one
		// is retried by the next add of the same file, and so is an item queued
		// while no signal was enabled once one is turned on.
		if err := d.MarkSignalled(a.Name); err != nil {
			warnings = append(warnings, "could not record that the operator was signalled: "+termsafe.SafeLineMax(err.Error(), deskWhatCols))
		}
	}
	watch := ""
	if o.watch {
		// Checked before the add, so it cannot fail here.
		dirWords, _ := deskWatchDirWords(dirFlag)
		watch = "forgectl desk watch " + a.Name + " --deadline 0" + dirWords
	}
	out := cmd.OutOrStdout()
	if o.asJSON {
		return writeJSON(out, deskAddJSON{Name: a.Name, Kind: string(a.Kind), SHA256: a.SHA256, Path: a.Path, Warnings: warnings, Duplicate: duplicate, Signal: signal, Watch: watch})
	}
	ew := &stickyWriter{w: cmd.ErrOrStderr()}
	for _, w := range warnings {
		ew.printf("warning: %s\n", safeText(w))
	}
	w := &stickyWriter{w: out}
	w.printf("name=%s\nkind=%s\nsha256=%s\nduplicate=%t\n", a.Name, a.Kind, a.SHA256, duplicate)
	if watch != "" {
		w.printf("watch=%s\n", watch)
	}
	if duplicate {
		switch {
		case !signalNow:
			ew.printf("note: %s is already waiting with this sha256; nothing was queued (--allow-duplicate queues another)\n", safeText(a.Name))
		case signal == deskSignalNoneEnabled:
			ew.printf("note: %s is already waiting with this sha256; nothing was queued, and no operator signal is enabled, so none was sent (--allow-duplicate queues another)\n", safeText(a.Name))
		case signal == deskSignalSent:
			ew.printf("note: %s is already waiting with this sha256; nothing was queued, and the operator signal had not gone out, so it was sent now (--allow-duplicate queues another)\n", safeText(a.Name))
		default:
			// The failure itself is the warning line above, once; the note
			// only says what it means for this retry.
			ew.printf("note: %s already queued; signal not sent (the warning above says why; --allow-duplicate queues another)\n", safeText(a.Name))
		}
	}
	return errors.Join(w.err, ew.err)
}

// stageStdin copies stdin, capped, into a private temp dir under name, so
// Add reads it like any file.
func stageStdin(name string) (string, func(), error) {
	data, err := io.ReadAll(io.LimitReader(deskStdin, deskMaxItemBytes+1))
	if err != nil {
		return "", nil, fmt.Errorf("desk add: read stdin: %w", err)
	}
	if len(data) > deskMaxItemBytes {
		return "", nil, errors.New("desk add: stdin is larger than 1 MiB")
	}
	dir, err := os.MkdirTemp("", "forgectl-desk-add-")
	if err != nil {
		return "", nil, fmt.Errorf("desk add: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("desk add: %w", err)
	}
	return p, cleanup, nil
}

// deskPlanJSON is `desk plan --json`.
type deskPlanJSON struct {
	Name     string         `json:"name"`
	SHA256   string         `json:"sha256"`
	Steps    []deskPlanStep `json:"steps"`
	Waves    [][]string     `json:"waves"`
	Order    string         `json:"order"`
	Warnings []string       `json:"warnings"`
}

type deskPlanStep struct {
	ID      string   `json:"id"`
	After   []string `json:"after"`
	Timeout int      `json:"timeout"`
	Private bool     `json:"private"`
}

func runDeskPlan(cmd *cobra.Command, deps module.Deps, dirFlag, target string, asJSON bool) error {
	label, data, err := readPlanTarget(cmd, deps, dirFlag, target)
	if err != nil {
		return err
	}
	m, err := desk.LoadManifest(data, label)
	if err != nil {
		return err
	}
	waves := m.Waves()
	warnings := m.Lint()
	if warnings == nil {
		warnings = []string{}
	}
	out := cmd.OutOrStdout()
	if asJSON {
		res := deskPlanJSON{Name: label, SHA256: m.SHA256, Waves: waves, Order: desk.OrderLine(waves), Warnings: warnings, Steps: []deskPlanStep{}}
		for _, s := range m.Steps {
			after := s.After
			if after == nil {
				after = []string{}
			}
			res.Steps = append(res.Steps, deskPlanStep{ID: s.ID, After: after, Timeout: s.Timeout, Private: s.Private})
		}
		return writeJSON(out, res)
	}
	w := &stickyWriter{w: out}
	w.printf("name=%s\nsha256=%s\nsteps=%d\norder=%s\n", safeText(label), m.SHA256, len(m.Steps), desk.OrderLine(waves))
	for _, warning := range warnings {
		w.printf("warning: %s\n", safeText(warning))
	}
	return w.err
}

// readPlanTarget reads a manifest file, or a desk item by name.
func readPlanTarget(cmd *cobra.Command, deps module.Deps, dirFlag, target string) (label string, data []byte, err error) {
	if strings.HasSuffix(target, ".manifest") || strings.Contains(target, "/") {
		// The core's reader: capped, and a FIFO or device is refused, not
		// read (a blocking open would hang).
		data, err := desk.ReadSource(target)
		if err != nil {
			return "", nil, err
		}
		return filepath.Base(target), data, nil
	}
	if err := checkDeskName(target); err != nil {
		return "", nil, err
	}
	d, err := openReadDeskFor(dirFlag, "desk plan")
	if err != nil {
		return "", nil, err
	}
	defer d.Close() //nolint:errcheck // read side
	snap, err := d.Scan()
	if err != nil {
		return "", nil, err
	}
	for _, it := range snap.Pending {
		if it.Name == target {
			if it.Kind != desk.KindBatch {
				return "", nil, fmt.Errorf("desk plan: %s is a script, not a batch manifest", target)
			}
			if it.State == desk.StateRefused {
				return "", nil, fmt.Errorf("desk plan: %s is refused: %s", target, safeText(it.Refusal))
			}
			return target, it.Content, nil
		}
	}
	data, kind, err := d.Record(target)
	if errors.Is(err, desk.ErrNotFound) {
		return "", nil, fmt.Errorf("desk plan: no item named %s; %s", target, deskListHint("desk plan"))
	}
	if err != nil {
		return "", nil, err
	}
	if kind != desk.KindBatch {
		return "", nil, fmt.Errorf("desk plan: %s is a script, not a batch manifest", target)
	}
	return target, data, nil
}

// deskItemJSON is one item in `desk status --json`.
type deskItemJSON struct {
	Name            string     `json:"name"`
	Number          *int       `json:"number"` // null for a legacy name with no NN- number
	Legacy          bool       `json:"legacy"`
	Kind            string     `json:"kind"`
	State           string     `json:"state"`
	What            string     `json:"what"`
	Why             string     `json:"why"`
	TTY             bool       `json:"tty"`
	After           []string   `json:"after"`
	SHA256          string     `json:"sha256"`
	AddedAt         *time.Time `json:"added_at"`
	StartedAt       *time.Time `json:"started_at"`
	EndedAt         *time.Time `json:"ended_at"`
	AgeSeconds      *int64     `json:"age_seconds"`
	DurationSeconds *int64     `json:"duration_seconds"`
	Stale           bool       `json:"stale"`
	ExitCode        *int       `json:"exit_code"`
	SkipReason      string     `json:"skip_reason"`
	SkipNote        string     `json:"skip_note"`
	SkippedBy       string     `json:"skipped_by"`
	SkippedAt       *time.Time `json:"skipped_at"`
	Refusal         string     `json:"refusal"`
	Hold            string     `json:"hold"`
	PID             int        `json:"pid"`
	// RunBy is who claimed the item to run: "dashboard", "cli", or "" for a
	// run before the field existed or an item never claimed.
	RunBy string `json:"run_by"`
	// Work is the item's state in the shared vocabulary (internal/workstate).
	Work workstate.Work `json:"work"`
}

// deskStatusJSON is `desk status --json`.
type deskStatusJSON struct {
	Dir   string    `json:"dir"`
	Taken time.Time `json:"taken"`
	// Found is false when Dir is not a desk: nothing was opened or created,
	// and every list is empty because there is no desk (as desk prune).
	Found   bool           `json:"found"`
	Pending []deskItemJSON `json:"pending"`
	Running []deskItemJSON `json:"running"`
	Done    []deskItemJSON `json:"done"`
	Skipped []deskItemJSON `json:"skipped"`
}

// deskDetailJSON is `desk status NAME --json`.
type deskDetailJSON struct {
	Item   deskItemJSON `json:"item"`
	Log    string       `json:"log"`
	Events string       `json:"events"`
	// EventsExists is false when Events names no file yet, or none at all
	// (a skipped item never ran): read Events only when it is true.
	EventsExists bool              `json:"events_exists"`
	Steps        []deskStepJSON    `json:"steps"`
	Summary      *desk.Summary     `json:"summary"`
	Record       *deskRecordDigest `json:"record"`
	// Staged is where the item was staged from, as the stager reported it.
	Staged deskStagedJSON `json:"staged"`
	// HashMatches compares freshly read pending bytes with the hash recorded
	// at queue time: only for a waiting, held or refused item with a recorded
	// hash whose bytes could be read; null otherwise.
	HashMatches *bool `json:"hash_matches"`
	// Output is the last deskOutputMax bytes at most of done/NAME.log, cut at
	// a rune boundary, for a running, lost or done item; null otherwise.
	// It comes before the script fields, so a reader that stops early still
	// has the result.
	Output *string `json:"output"`
	// OutputCut is true when the log was longer than Output.
	OutputCut bool `json:"output_cut"`
	// OutputUTF8 is false when the tail held invalid UTF-8 (shown as
	// U+FFFD); null when Output is null.
	OutputUTF8 *bool `json:"output_utf8"`
	// ScriptSHA256, ScriptUTF8 and ScriptHiddenRunes describe the item's
	// bytes (the pending file while it waits, the run record once it runs);
	// each is null when no bytes were read. They are filled with or without
	// --script.
	ScriptSHA256      *string `json:"script_sha256"`
	ScriptUTF8        *bool   `json:"script_utf8"`
	ScriptHiddenRunes *int    `json:"script_hidden_runes"`
	// Script is those bytes as text (invalid UTF-8 as U+FFFD), only with
	// --script; null otherwise. Last, since it can be 1 MiB.
	Script *string `json:"script"`
}

// deskStagedJSON is where an item was staged from. Every field is the
// stager's own report, "" when not recorded: a label, never a trust signal.
type deskStagedJSON struct {
	Folder       string `json:"folder"`
	Session      string `json:"session"`
	Terminal     string `json:"terminal"`
	TerminalCore string `json:"terminal_core"`
	// Pane is the meta's signal_pane: the herdr pane that queued the item.
	Pane string `json:"pane"`
}

// deskOutputMax caps the run output `desk status NAME --json` carries.
const deskOutputMax = 64 << 10

// deskRecordDigest names the bytes a running or finished item ran.
type deskRecordDigest struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

type deskStepJSON struct {
	ID    string     `json:"id"`
	State string     `json:"state"`
	RC    *int       `json:"rc"`
	Start *time.Time `json:"start"`
	End   *time.Time `json:"end"`
	Deps  []string   `json:"deps"`
}

// itemView is the facts status prints about one item, computed once for
// both the text and the JSON form.
func itemView(it desk.Item, now time.Time) deskItemJSON {
	v := deskItemJSON{
		Name: it.Name, Kind: string(it.Kind), State: string(it.State), Legacy: it.Legacy,
		What: it.What, Why: it.Why, TTY: it.TTY, After: it.After, SHA256: it.Meta.SHA256,
		AddedAt: it.Meta.AddedAt, Stale: it.Stale, ExitCode: it.ExitCode,
		SkipReason: it.Meta.SkipReason, SkipNote: it.Meta.SkipNote, SkippedBy: it.Meta.SkippedBy, SkippedAt: it.Meta.SkippedAt, Refusal: it.Refusal, Hold: it.Hold, PID: it.Meta.PID,
		RunBy: it.Meta.RunBy,
		Work:  workstate.ForDeskItem(it),
	}
	if v.After == nil {
		v.After = []string{}
	}
	if it.Number >= 0 {
		n := it.Number
		v.Number = &n
	}
	if !it.Started.IsZero() {
		t := it.Started.UTC()
		v.StartedAt = &t
	}
	if !it.Ended.IsZero() {
		t := it.Ended.UTC()
		v.EndedAt = &t
	}
	var since *time.Time
	switch it.State {
	case desk.StateWaiting, desk.StateHeld, desk.StateRefused:
		since = v.AddedAt
	case desk.StateRunning, desk.StateLost:
		since = v.StartedAt
	case desk.StateDone:
		since = v.EndedAt
	}
	if since != nil {
		age := int64(now.Sub(*since).Seconds())
		v.AgeSeconds = &age
	}
	if v.StartedAt != nil && v.EndedAt != nil {
		dur := int64(v.EndedAt.Sub(*v.StartedAt).Seconds())
		v.DurationSeconds = &dur
	}
	return v
}

func itemViews(items []desk.Item, now time.Time) []deskItemJSON {
	out := make([]deskItemJSON, 0, len(items))
	for _, it := range items {
		out = append(out, itemView(it, now))
	}
	return out
}

func runDeskStatus(cmd *cobra.Command, deps module.Deps, dirFlag, name string, asJSON, full, withScript bool) error {
	if withScript && (name == "" || !asJSON) {
		return deskUsage("desk status: --script needs NAME and --json")
	}
	if name != "" {
		if err := checkDeskName(name); err != nil {
			return err
		}
	}
	d, err := openReadDeskFor(dirFlag, "desk status")
	if errors.Is(err, errNoDesk) && name == "" {
		return reportNoDeskStatus(cmd, dirFlag, asJSON)
	}
	if err != nil {
		return err
	}
	defer d.Close() //nolint:errcheck // Scan's own writes are synced
	now := deskNow().UTC()
	out := cmd.OutOrStdout()
	if name != "" {
		name = resolveName(name, d.HasItem)
		return printDeskItemDetail(out, d, name, now, asJSON, withScript)
	}
	snap, err := d.Scan()
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(out, deskStatusJSON{
			Dir: snap.Dir, Taken: snap.Taken, Found: true,
			Pending: itemViews(snap.Pending, now), Running: itemViews(snap.Running, now),
			Done: itemViews(snap.Done, now), Skipped: itemViews(snap.Skipped, now),
		})
	}
	w := &stickyWriter{w: out}
	w.printf("desk %s: %d waiting, %d running, %d done, %d skipped\n",
		safeText(snap.Dir), len(snap.Pending), len(snap.Running), len(snap.Done), len(snap.Skipped))
	for _, group := range [][]desk.Item{snap.Pending, snap.Running} {
		for _, it := range group {
			w.printf("%s\n", safeText(statusLine(itemView(it, now), full)))
		}
	}
	for i, it := range snap.Done {
		if i == deskStatusDone {
			w.printf("… %d older done items (--json lists all)\n", len(snap.Done)-deskStatusDone)
			break
		}
		w.printf("%s\n", safeText(statusLine(itemView(it, now), full)))
	}
	for _, it := range snap.Skipped {
		w.printf("%s\n", safeText(statusLine(itemView(it, now), full)))
	}
	return w.err
}

// reportNoDeskStatus is `desk status` on a directory that is not a desk:
// nothing is opened or created, a note names the path on stderr, and the
// report is the empty one with found=false. Exit 0, as desk prune.
func reportNoDeskStatus(cmd *cobra.Command, dirFlag string, asJSON bool) error {
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "note: desk not found at %s; nothing queued (desk add creates it; forgectl config shows desk.dir)\n", safePath(dir)); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, deskStatusJSON{
			Dir: dir, Taken: deskNow().UTC(),
			Pending: []deskItemJSON{}, Running: []deskItemJSON{}, Done: []deskItemJSON{}, Skipped: []deskItemJSON{},
		})
	}
	_, err = fmt.Fprintf(out, "desk %s: not found; 0 waiting, 0 running, 0 done, 0 skipped\n", safeText(dir))
	return err
}

// statusLine renders one item as a grep-friendly line. Every untrusted field
// (WHAT, a skip note, a refusal) goes through termsafe. WHAT is cut at
// deskWhatCols unless full is set.
func statusLine(v deskItemJSON, full bool) string {
	parts := []string{fmt.Sprintf("%-8s %s", v.State, v.Name)}
	if v.AgeSeconds != nil {
		parts = append(parts, "age="+shortAge(*v.AgeSeconds))
	}
	if v.Stale {
		parts = append(parts, "stale")
	}
	if v.Legacy {
		parts = append(parts, "legacy")
	}
	if v.TTY {
		parts = append(parts, "tty")
	}
	if v.SHA256 != "" && v.State != string(desk.StateDone) {
		parts = append(parts, "sha256="+v.SHA256[:min(deskShortSHA, len(v.SHA256))])
	}
	switch {
	case v.State == string(desk.StateDone) && v.ExitCode != nil:
		parts = append(parts, "exit="+strconv.Itoa(*v.ExitCode))
	case v.State == string(desk.StateDone):
		parts = append(parts, "no-exit-recorded")
	}
	if v.DurationSeconds != nil && v.State == string(desk.StateDone) {
		parts = append(parts, "took="+shortAge(*v.DurationSeconds))
	}
	if v.SkipReason != "" {
		parts = append(parts, "reason="+termsafe.SafeLineMax(v.SkipReason, deskQuoteMax))
	}
	if v.SkippedBy != "" {
		parts = append(parts, "by="+termsafe.SafeLineMax(v.SkippedBy, deskQuoteMax))
	}
	if v.SkipNote != "" {
		parts = append(parts, "note="+strconv.Quote(termsafe.SafeLineMax(v.SkipNote, deskQuoteMax)))
	}
	if v.Refusal != "" {
		parts = append(parts, "refused="+strconv.Quote(termsafe.SafeLineMax(v.Refusal, deskQuoteMax)))
	}
	if v.State == string(desk.StateLost) {
		parts = append(parts, "(clear it: forgectl desk skip "+v.Name+" --reason ...)")
	}
	pending := v.State == string(desk.StateWaiting) || v.State == string(desk.StateHeld)
	if len(v.After) > 0 && (pending || v.State == string(desk.StateRefused)) {
		parts = append(parts, "after="+termsafe.SafeLineMax(strings.Join(v.After, ","), deskQuoteMax))
	}
	if v.Hold != "" {
		parts = append(parts, "held="+strconv.Quote(termsafe.SafeLineMax(v.Hold, deskQuoteMax)))
	}
	if v.What != "" && (pending || v.State == string(desk.StateRunning)) {
		what := termsafe.SafeLineMax(v.What, deskWhatCols)
		if full {
			what = safeText(v.What)
		}
		parts = append(parts, "what="+strconv.Quote(what))
	}
	return strings.Join(parts, "  ")
}

// shortAge renders seconds as 42s, 12m, 3h, or 2d.
func shortAge(s int64) string {
	switch {
	case s < 0:
		return "0s"
	case s < 60:
		return strconv.FormatInt(s, 10) + "s"
	case s < 3600:
		return strconv.FormatInt(s/60, 10) + "m"
	case s < 48*3600:
		return strconv.FormatInt(s/3600, 10) + "h"
	}
	return strconv.FormatInt(s/86400, 10) + "d"
}

func findItem(snap *desk.Snapshot, name string) (desk.Item, bool) {
	for _, group := range [][]desk.Item{snap.Pending, snap.Running, snap.Done, snap.Skipped} {
		for _, it := range group {
			if it.Name == name {
				return it, true
			}
		}
	}
	return desk.Item{}, false
}

// deskDetail builds `desk status NAME --json` for the item name in snap. It
// only reads: the pending bytes through desk.PendingBytes, a run's record
// through desk.Record, and the combined log's tail through desk.LogTail
// (never a batch step's private log under done/NAME.d/steps/). withScript
// fills Script with the bytes as text; every other field is filled either
// way. The one error is an item snap does not hold.
func deskDetail(d *desk.Desk, snap *desk.Snapshot, name string, now time.Time, withScript bool) (deskDetailJSON, error) {
	it, ok := findItem(snap, name)
	if !ok {
		return deskDetailJSON{}, deskNotFound("desk status", "item", name, "waiting", waitingNames(d))
	}
	return deskDetailForItem(d, it, now, withScript, false), nil
}

func deskDetailForItem(d *desk.Desk, it desk.Item, now time.Time, withScript, freshContent bool) deskDetailJSON {
	name := it.Name
	events, eventsExist, _ := detailEvents(d, it)
	res := deskDetailJSON{
		Item: itemView(it, now), Log: d.LogPath(name), Events: events, EventsExists: eventsExist,
		Staged: deskStagedJSON{
			Folder: it.Meta.Folder, Session: it.Meta.Session,
			Terminal: it.Meta.Terminal, TerminalCore: it.Meta.TerminalCore, Pane: it.Meta.SignalPane,
		},
	}
	var script []byte
	var scriptSum string
	readScript := false
	switch it.State {
	case desk.StateWaiting, desk.StateHeld, desk.StateRefused:
		// The hash compared is the one in the meta on disk: a read-only scan
		// hashes a hand-dropped item in memory, but until a writing verb
		// records it there is no queued hash to match.
		if freshContent && it.Content != nil && it.Meta.SHA256 != "" {
			script, scriptSum, readScript = it.Content, it.Meta.SHA256, true
		} else if data, err := d.PendingBytes(name); err == nil {
			script, scriptSum, readScript = data, desk.SHA256Hex(data), true
		}
		if readScript {
			if metaSHA, ok := d.PendingMetaSHA(name); ok {
				res.HashMatches = new(scriptSum == metaSHA)
			}
		}
	default:
		if data, _, err := d.Record(name); err == nil {
			sum := desk.SHA256Hex(data)
			res.Record = &deskRecordDigest{SHA256: sum, Bytes: len(data)}
			if it.State == desk.StateRunning || it.State == desk.StateLost || it.State == desk.StateDone {
				script, scriptSum, readScript = data, sum, true
			}
		}
	}
	if readScript {
		res.ScriptSHA256 = new(scriptSum)
		res.ScriptUTF8 = new(utf8.Valid(script))
		res.ScriptHiddenRunes = new(hiddenRunes(script))
		if withScript {
			res.Script = new(strings.ToValidUTF8(string(script), "\uFFFD"))
		}
	}
	if it.State == desk.StateRunning || it.State == desk.StateLost || it.State == desk.StateDone {
		if tail, cut, err := d.LogTail(name, deskOutputMax); err == nil {
			if cut {
				tail = trimToRuneStart(tail)
			}
			res.Output = new(strings.ToValidUTF8(string(tail), "\uFFFD"))
			res.OutputCut = cut
			res.OutputUTF8 = new(utf8.Valid(tail))
		}
	}
	if it.Kind == desk.KindBatch {
		if sum, err := d.ReadSummary(name); err == nil {
			res.Summary = sum
		}
		if rows, err := d.BatchStatus(name); err == nil {
			for _, r := range rows {
				res.Steps = append(res.Steps, stepView(r))
			}
		}
	}
	if res.Steps == nil {
		res.Steps = []deskStepJSON{}
	}
	return res
}

// hiddenRunes counts the characters in data that termsafe classes as
// unsafe on a terminal (controls, bidi formatting) or invisible, leaving
// out newline and tab, which every script holds. Invalid UTF-8 is not
// counted here; script_utf8 reports it.
func hiddenRunes(data []byte) int {
	n := 0
	for _, r := range string(data) {
		if r == '\n' || r == '\t' {
			continue
		}
		if termsafe.IsUnsafeTerminalRune(r) || termsafe.IsInvisibleRune(r) {
			n++
		}
	}
	return n
}

// trimToRuneStart drops the continuation bytes a byte-offset cut can leave
// at the head of a log tail (at most utf8.UTFMax-1), so the tail starts on a
// rune boundary.
func trimToRuneStart(b []byte) []byte {
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.RuneStart(b[0]); i++ {
		b = b[1:]
	}
	return b
}

func printDeskItemDetail(out io.Writer, d *desk.Desk, name string, now time.Time, asJSON, withScript bool) error {
	it, ok, err := d.Item(name)
	if err != nil {
		return err
	}
	if !ok {
		return deskNotFound("desk status", "item", name, "waiting", waitingNames(d))
	}
	return writeDeskDetail(out, d, it, deskDetailForItem(d, it, now, withScript, true), asJSON)
}

func printDeskDetail(out io.Writer, d *desk.Desk, snap *desk.Snapshot, name string, now time.Time, asJSON, withScript bool) error {
	res, err := deskDetail(d, snap, name, now, withScript)
	if err != nil {
		return err
	}
	it, _ := findItem(snap, name)
	return writeDeskDetail(out, d, it, res, asJSON)
}

func writeDeskDetail(out io.Writer, d *desk.Desk, it desk.Item, res deskDetailJSON, asJSON bool) error {
	if asJSON {
		return writeJSON(out, res)
	}
	_, _, showEvents := detailEvents(d, it)
	v := res.Item
	w := &stickyWriter{w: out}
	// Every value goes through safeText, even ones the desk validated:
	// this is a print site for meta read from disk.
	kv := func(k, val string) { w.printf("%s=%s\n", k, safeText(val)) }
	kv("name", v.Name)
	kv("state", v.State)
	kv("kind", v.Kind)
	kv("what", safeText(v.What))
	kv("why", safeText(v.Why))
	kv("tty", strconv.FormatBool(v.TTY))
	if len(v.After) > 0 {
		kv("after", strings.Join(v.After, ","))
	}
	kv("sha256", v.SHA256)
	for _, t := range []struct {
		k string
		v *time.Time
	}{{"added", v.AddedAt}, {"started", v.StartedAt}, {"ended", v.EndedAt}, {"skipped_at", v.SkippedAt}} {
		if t.v != nil {
			kv(t.k, t.v.UTC().Format(time.RFC3339))
		}
	}
	if v.ExitCode != nil {
		kv("exit", strconv.Itoa(*v.ExitCode))
	} else if v.State == string(desk.StateDone) {
		kv("exit", "none recorded")
	}
	// state is done whatever the exit was; the shared status says whether it
	// failed, as the dashboard does (forgectl#1095). Same words as --json's
	// work object.
	for _, f := range []struct{ k, v string }{
		{"work_status", string(v.Work.Status)}, {"work_on", string(v.Work.On)}, {"work_reason", v.Work.Reason},
	} {
		if f.v != "" {
			kv(f.k, f.v)
		}
	}
	if v.Stale {
		kv("stale", "true")
	}
	for _, f := range []struct{ k, v string }{
		{"skip_reason", v.SkipReason}, {"skipped_by", v.SkippedBy}, {"skip_note", v.SkipNote}, {"refusal", v.Refusal}, {"hold", v.Hold},
		{"staged_folder", res.Staged.Folder}, {"staged_session", res.Staged.Session}, {"run_by", v.RunBy},
	} {
		if f.v != "" {
			kv(f.k, safeText(f.v))
		}
	}
	if res.Record != nil {
		kv("record_sha256", res.Record.SHA256)
	}
	if v.State == string(desk.StateDone) {
		kv("log", safeText(res.Log))
	}
	if showEvents {
		kv("events", safeText(res.Events))
		if !res.EventsExists {
			kv("events_exists", "false")
		}
	}
	if res.Summary != nil {
		s := res.Summary
		w.printf("summary rc=%d reason=%s ok=%d failed=%d skipped=%d\n", s.RC, safeText(s.Reason), s.OK, s.Failed, s.Skipped)
		for _, st := range s.Steps {
			line := fmt.Sprintf("step %s %s", st.ID, safeText(st.State))
			if st.RC != nil {
				line += " rc=" + strconv.Itoa(*st.RC)
			}
			if st.Duration != nil {
				line += fmt.Sprintf(" %.1fs", *st.Duration)
			}
			if st.Reason != "" {
				line += " reason=" + safeText(st.Reason)
			}
			w.printf("%s\n", safeText(line))
		}
		return w.err
	}
	for _, st := range res.Steps {
		line := fmt.Sprintf("step %s %s", st.ID, safeText(st.State))
		if st.RC != nil {
			line += " rc=" + strconv.Itoa(*st.RC)
		}
		w.printf("%s\n", safeText(line))
	}
	return w.err
}

// detailEvents is the item's events file and whether it exists now
// (forgectl#1095). The path is always reported in JSON, unchanged; exists
// tells a caller whether reading it will find anything, since a skipped item
// never ran and has none. show is whether the text form prints it: while the
// item can still run or is running (the file appears when it starts), and
// afterwards only when the file is there.
func detailEvents(d *desk.Desk, it desk.Item) (path string, exists, show bool) {
	path = d.EventsPath(it.Name)
	_, err := os.Lstat(path)
	exists = err == nil
	switch it.State {
	case desk.StateWaiting, desk.StateHeld, desk.StateRunning, desk.StateLost:
		return path, exists, true
	}
	return path, exists, exists
}

func stepView(r desk.StepStatus) deskStepJSON {
	s := deskStepJSON{ID: r.ID, State: r.State, RC: r.RC, Deps: r.Deps}
	if !r.Start.IsZero() {
		t := r.Start
		s.Start = &t
	}
	if !r.End.IsZero() {
		t := r.End
		s.End = &t
	}
	if s.Deps == nil {
		s.Deps = []string{}
	}
	return s
}

func runDeskWatch(cmd *cobra.Command, deps module.Deps, dirFlag, name string, deadline, skip int, asJSON bool) (retErr error) {
	if err := checkDeskName(name); err != nil {
		return err
	}
	// The resume= line must name the same desk; a --dir that cannot be
	// written as one shell word is refused now, not dropped from it later.
	if dirFlag != "" {
		dir, err := resolveDeskDir(dirFlag)
		if err != nil {
			return err
		}
		if _, err := shellQuote(dir); err != nil {
			return deskUsage("desk watch: --dir %w, so a resume= line could not name it", err)
		}
	}
	d, err := openReadDeskFor(dirFlag, "desk watch")
	if err != nil {
		return err
	}
	defer d.Close() //nolint:errcheck // read side
	name = resolveDeskName(d, name)
	keepZero := deadline == 0
	deadline = deskWatchDeadline(deadline)
	ctx, watchCtx, stopWatch, release := deskFollowContexts(cmd.Context(), deadline)
	defer release()
	w := &stickyWriter{w: cmd.OutOrStdout()}
	// OSC 7501: the existing NotifyContext above already turns a signal into
	// an interrupted return, so the outcome mapping covers it and no
	// re-raise handler is installed here (it would race the resume= line).
	status := newProgramStatus()
	finished := false // false at the deferred report means a panic is unwinding
	var cause error   // what a --json exit hides: its error carries only the code
	defer func() {
		if cause == nil {
			cause = retErr
		}
		reportDeskWatchOutcome(status, name, cause, finished)
	}()
	var rc *int
	printed := 0
	emit := func(line string) {
		reportDeskEvent(status, name, line)
		if w.err != nil {
			return
		}
		if !asJSON {
			w.printf("%s\n", safeText(line))
		}
		if w.err != nil {
			// Nobody is reading: stop now rather than watch a run for no one.
			stopWatch()
			return
		}
		printed++
		if v, ok := runEndRC(line); ok {
			rc = &v
		}
	}
	state, seen, err := d.WatchNotify(watchCtx, name, skip, deskWatchInterval, emit, func(st desk.WatchState) { reportDeskWatchState(status, name, st) })
	stopped := deskFollowStopped(ctx, err)
	// Under --json the verdict goes on stdout and err only sets the exit code.
	verdict := func(outcome string, rc *int, err error) error {
		if !asJSON {
			return err
		}
		cause = err
		return reportDeskWatchJSON(cmd, dirFlag, name, outcome, rc, watchResume(name, seen, deadline, keepZero, dirFlag)+" --json", err)
	}
	switch {
	case w.err != nil:
		// stdout is gone, so the resume point goes in the error, on stderr.
		return deskStdoutClosed("desk watch", w.err, watchResume(name, skip+printed, deadline, keepZero, dirFlag))
	case stopped == deskFollowDeadline:
		if !asJSON {
			w.printf("resume=%s\n", watchResume(name, seen, deadline, keepZero, dirFlag))
		}
		return verdict(deskRunRunning, nil, WithExitCode(fmt.Errorf("desk watch: %s did not finish within %ds", name, deadline), deskExitTempFail))
	case stopped == deskFollowInterrupted && asJSON:
		cause = fmt.Errorf("desk watch: interrupted while watching %s", name)
		return writeDeskRunFailure(cmd, deskRunFailureJSON{
			Error: cause.Error(), Code: jsonCodeFailed,
			Resume: watchResume(name, seen, deadline, keepZero, dirFlag) + " --json",
		}, deskExitInterrupted)
	case stopped == deskFollowInterrupted:
		w.printf("resume=%s\n", watchResume(name, seen, deadline, keepZero, dirFlag))
		return WithExitCode(fmt.Errorf("desk watch: interrupted while watching %s", name), deskExitInterrupted)
	case errors.Is(err, desk.ErrNotFound):
		return verdict(deskRunNotFound, nil, deskNotFound("desk watch", "item", name, "waiting", waitingNames(d)))
	case err != nil:
		return err
	}
	switch state {
	case desk.WatchLost:
		return verdict(deskRunLost, nil, fmt.Errorf("desk watch: %s is lost: its supervisor is gone with no RUN-END (clear it with forgectl desk skip %s --reason <why>)", name, name))
	case desk.WatchSkipped:
		return verdict(deskRunSkipped, nil, fmt.Errorf("desk watch: %s was skipped and will not run", name))
	case desk.WatchEnded:
	default:
		return fmt.Errorf("desk watch: %s stopped in state %s", name, state)
	}
	if rc == nil {
		// A legacy item with no events, or a resume point past RUN-END: the
		// queue's recorded exit is the outcome.
		snap, err := d.Scan()
		if err != nil {
			return err
		}
		if it, ok := findItem(snap, name); ok && it.ExitCode != nil {
			rc = it.ExitCode
		}
	}
	switch {
	case rc == nil:
		return verdict(deskRunFinished, nil, fmt.Errorf("desk watch: %s finished with no exit recorded", name))
	case *rc != 0:
		return verdict(deskRunFinished, rc, fmt.Errorf("desk watch: %s finished with exit %d", name, *rc))
	}
	if err := verdict(deskRunFinished, rc, nil); err != nil {
		return err
	}
	finished = true
	return nil
}

// reportDeskWatchJSON prints a stopped watch as desk run's verdict object and
// returns watchErr's exit code with nothing rendered after it. resume is the
// command that picks the watch up again; the verdict carries it only for
// deskRunRunning.
func reportDeskWatchJSON(cmd *cobra.Command, dirFlag, name, outcome string, rc *int, resume string, watchErr error) error {
	out := deskRunVerdictJSON{Outcome: outcome, RC: rc}
	if outcome == deskRunRunning {
		out.Resume = resume
	}
	if outcome != deskRunNotFound {
		if det, ok := deskRunDetail(dirFlag, name); ok {
			out.Detail = &det
		}
	}
	if err := writeJSON(cmd.OutOrStdout(), out); err != nil {
		return writeDeskRunFailure(cmd, deskRunFailureJSON{
			Error: fmt.Sprintf("desk watch: stdout closed (%v)", err), Code: jsonCodeFailed, Resume: resume,
		}, deskExitBrokenPipe)
	}
	return jsonVerdict(watchErr, true)
}

// deskWatchDeadline applies desk watch's rule to a --deadline that was not
// given (deskWatchDeadlineUnset): wait for the run when stdin is a terminal (a
// person at it, even with stdout piped to tee), but never without bound for a
// caller with no terminal on stdin (forgectl#1094). A given deadline is
// returned as it is.
func deskWatchDeadline(deadline int) int {
	switch {
	case deadline != deskWatchDeadlineUnset:
		return deadline
	case deskStdinIsTerminal():
		return 0
	}
	return deskWatchDefaultDeadline
}

// deskFollowContexts sets up following one run, for desk watch and desk run:
// ctx ends on SIGINT or SIGTERM; watchCtx, under it, also ends on stopWatch
// and, when deadline is above 0, after deadline seconds. Until release runs,
// SIGPIPE is ignored, so a write to a closed stdout comes back as EPIPE
// instead of killing the process before it can say where to resume. Call it
// after any child is started: an ignored signal stays ignored across exec.
func deskFollowContexts(parent context.Context, deadline int) (ctx, watchCtx context.Context, stopWatch context.CancelFunc, release func()) {
	signal.Ignore(syscall.SIGPIPE)
	ctx, stopSignals := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	watchCtx, stopWatch = context.WithCancel(ctx)
	stopDeadline := context.CancelFunc(func() {})
	if deadline > 0 {
		watchCtx, stopDeadline = context.WithTimeout(watchCtx, time.Duration(deadline)*time.Second)
	}
	return ctx, watchCtx, stopWatch, func() {
		stopDeadline()
		stopWatch()
		stopSignals()
		signal.Reset(syscall.SIGPIPE)
	}
}

// deskFollowStop is why a follow returned.
type deskFollowStop int

const (
	// deskFollowEnded: the watch returned on its own (the run ended, was
	// lost or skipped, or the watch failed).
	deskFollowEnded deskFollowStop = iota
	// deskFollowDeadline: the deadline passed first.
	deskFollowDeadline
	// deskFollowInterrupted: a signal ended ctx.
	deskFollowInterrupted
)

// deskFollowStopped reads why WatchNotify returned err under the contexts
// deskFollowContexts made.
func deskFollowStopped(ctx context.Context, err error) deskFollowStop {
	switch {
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		return deskFollowDeadline
	case err != nil && ctx.Err() != nil:
		return deskFollowInterrupted
	}
	return deskFollowEnded
}

// deskStdoutClosed is the 141 error for a follower whose stdout went away:
// stdout cannot carry the resume point, so the error on stderr does.
func deskStdoutClosed(verb string, werr error, resume string) error {
	return WithExitCode(fmt.Errorf("%s: stdout closed (%w); resume with %s", verb, werr, resume), deskExitBrokenPipe)
}

// reportDeskWatchState reports what the watched item is doing. WatchWaiting is
// a pending item or a claimed one that has not started yet; either way it is
// waiting on someone's approval, which the protocol calls kind=permission.
func reportDeskWatchState(status *progstatus.Reporter, name string, st desk.WatchState) {
	switch st {
	case desk.WatchWaiting:
		status.Blocked(progstatus.KindPermission, name+" waiting to start")
	case desk.WatchRunning:
		status.Working(name+" running", -1)
	}
}

// reportDeskEvent turns a desk event line into an OSC 7501 working report.
func reportDeskEvent(status *progstatus.Reporter, name, line string) {
	verb, rest, _ := strings.Cut(line, " ")
	switch verb {
	case desk.EventRunStart:
		status.Working(name+" running", -1)
	case desk.EventStepStart:
		for _, f := range strings.Fields(rest) {
			if id, ok := strings.CutPrefix(f, "id="); ok {
				status.Working(name+" "+id, -1)
				return
			}
		}
		status.Working(name+" running", -1)
	}
}

// reportDeskWatchOutcome maps a desk watch's result: nil is done (RUN-END
// rc=0), a --deadline expiry clears the record because the run outlives the
// watch, and everything else (rc!=0, lost, skipped, interrupted) is an error.
func reportDeskWatchOutcome(status *progstatus.Reporter, name string, err error, finished bool) {
	switch {
	case err == nil && !finished:
		status.Error(name + " stopped unexpectedly")
	case err == nil:
		status.Done(name + " finished")
	case ExitCode(err) == deskExitTempFail:
		status.Clear()
	default:
		status.Error(name + ": " + shortCause(err))
	}
}

// runEndRC reads rc= from a RUN-END line.
func runEndRC(line string) (int, bool) {
	rest, ok := strings.CutPrefix(line, desk.EventRunEnd+" ")
	if !ok {
		return 0, false
	}
	for _, f := range strings.Fields(rest) {
		if v, ok := strings.CutPrefix(f, "rc="); ok {
			n, err := strconv.Atoi(v)
			return n, err == nil
		}
	}
	return 0, false
}

// deskWatchDirWords is " --dir <quoted>" for a watch command printed by add
// or ask --watch, so it names the same desk, or "" with no --dir. It fails
// when the desk dir cannot be written as one shell word.
func deskWatchDirWords(dirFlag string) (string, error) {
	if dirFlag == "" {
		return "", nil
	}
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return "", err
	}
	q, err := shellQuote(dir)
	if err != nil {
		return "", err
	}
	return " --dir " + q, nil
}

// resumeDeadlineWords is the --deadline a resume= line carries: the deadline
// when one applied, and --deadline 0 when the watch was given --deadline 0
// (keepZero), so a resumed watch with no terminal does not fall back to the
// default bound.
func resumeDeadlineWords(deadline int, keepZero bool) string {
	if deadline > 0 || (deadline == 0 && keepZero) {
		return " --deadline " + strconv.Itoa(deadline)
	}
	return ""
}

// watchResume is the command that picks a watch up after seen lines.
// keepZero: the watch was given --deadline 0, and the resumed one keeps it.
func watchResume(name string, seen, deadline int, keepZero bool, dirFlag string) string {
	s := fmt.Sprintf("forgectl desk watch %s --skip %d", name, seen)
	s += resumeDeadlineWords(deadline, keepZero)
	if dirFlag != "" {
		// runDeskWatch refused a --dir that cannot be quoted before it
		// started, so neither step fails here.
		dir, _ := resolveDeskDir(dirFlag)
		q, _ := shellQuote(dir)
		s += " --dir " + q
	}
	return s
}

// deskSkipJSON is `desk skip --json`.
type deskSkipJSON struct {
	Name string `json:"name"`
	// Reason is the category recorded with the skip: "operator", or "lost" for
	// a lost run.
	Reason string `json:"reason"`
	// Note is the one-line --reason text kept with the skip (empty for a skip
	// made without one).
	Note string `json:"note"`
	// Already is true when the item was already in skipped/: nothing changed,
	// and Reason and Note are what was recorded then.
	Already bool `json:"already"`
}

func runDeskSkip(cmd *cobra.Command, deps module.Deps, dirFlag, name, reason string, asJSON bool) error {
	if err := checkDeskName(name); err != nil {
		return err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return deskUsage("desk skip: --reason is required and must not be empty")
	}
	if err := checkFlagText("--reason", reason); err != nil {
		return err
	}
	if len([]rune(reason)) > desk.SkipNoteMax {
		return deskUsage("desk skip: --reason must be at most %d characters", desk.SkipNoteMax)
	}
	// skip acts on an item that already exists, so a directory that is not
	// a desk is refused before Open would create one.
	if err := requireDesk(dirFlag, "desk skip"); err != nil {
		return err
	}
	d, err := openDeskDirFor(cmd, deps, dirFlag)
	if err != nil {
		return err
	}
	defer d.Close() //nolint:errcheck // Skip syncs its own writes
	name = resolveDeskName(d, name)
	recorded, err := d.SkipNoted(name, reason)
	switch {
	case errors.Is(err, desk.ErrNotFound):
		// A retry finds the item already skipped: report it and exit 0,
		// so the retry is idempotent. A name that never
		// existed is the error below, so a caller can tell them apart.
		if meta, ok := d.SkippedMeta(name); ok {
			return reportDeskSkip(cmd, deskSkipJSON{Name: name, Reason: skipReasonOf(meta), Note: meta.SkipNote, Already: true}, asJSON)
		}
		return deskSkipNotFound(d, name)
	case errors.Is(err, desk.ErrClaimed):
		return fmt.Errorf("desk skip: %s was claimed by a desk first", name)
	case err != nil:
		return err
	}
	return reportDeskSkip(cmd, deskSkipJSON{Name: name, Reason: recorded, Note: reason}, asJSON)
}

// skipReasonOf is the category recorded with a skip: operator when the meta
// names none (an older skip).
func skipReasonOf(meta desk.Meta) string {
	if meta.SkipReason == "" {
		return desk.SkipOperator
	}
	return meta.SkipReason
}

// reportDeskSkip prints a skip: key=value lines with the note quoted, or JSON.
// An already-skipped item adds already=true and a note on stderr.
func reportDeskSkip(cmd *cobra.Command, r deskSkipJSON, asJSON bool) error {
	if asJSON {
		r.Reason, r.Note = safeText(r.Reason), safeText(r.Note)
		return writeJSON(cmd.OutOrStdout(), r)
	}
	if r.Already {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "note: %s was already skipped; nothing changed\n", safeText(r.Name)); err != nil {
			return err
		}
	}
	line := fmt.Sprintf("skipped=%s reason=%s note=%s", r.Name, safeText(r.Reason), strconv.Quote(safeText(r.Note)))
	if r.Already {
		line += " already=true"
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), line)
	return err
}

// deskSkipNotFound is the error for a name that is in no state a skip can
// act on. It lists the waiting names, and any item with the same name under
// another number, which is the usual cause (the number changed when the item
// was queued again).
func deskSkipNotFound(d *desk.Desk, name string) error {
	err := deskNotFound("desk skip", "waiting item or lost run", name, "waiting", waitingNames(d))
	if similar := similarItems(d, name); len(similar) > 0 {
		return fmt.Errorf("%w; same name under another number: %s", err, strings.Join(similar, ", "))
	}
	return err
}

// deskPruneJSON is `desk prune --json`.
type deskPruneJSON struct {
	Removed int `json:"removed"`
	Days    int `json:"days"`
	// Found is false when the directory is not a desk: nothing was opened or
	// created, and Removed is 0.
	Found bool `json:"found"`
}

// deskPrunePlanJSON is `desk prune --dry-run --json`.
type deskPrunePlanJSON struct {
	DryRun bool `json:"dry_run"`
	// Found is false when the desk directory does not exist: nothing was
	// opened or created, and the plan is empty because there is no desk.
	Found       bool                `json:"found"`
	Days        int                 `json:"days"`
	WouldRemove int                 `json:"would_remove"`
	Items       []deskPrunePlanItem `json:"items"`
}

// deskPrunePlanItem is one item a prune would delete.
type deskPrunePlanItem struct {
	State  string    `json:"state"`
	Name   string    `json:"name"`
	Newest time.Time `json:"newest"`
}

func runDeskPrune(cmd *cobra.Command, deps module.Deps, dirFlag string, days int, asJSON, dryRun bool) error {
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return err
	}
	// A prune never creates the desk: every other verb makes a missing desk
	// directory by opening it, which for prune would turn a typo in --dir into
	// a new empty desk and a quiet pruned=0.
	present, err := desk.Present(dir)
	if err != nil {
		return err
	}
	if !present {
		return reportNoDeskToPrune(cmd, dir, days, asJSON, dryRun)
	}
	if dryRun {
		plan, err := desk.PrunePlanAt(dir, days)
		if err != nil {
			return err
		}
		return printDeskPrunePlan(cmd.OutOrStdout(), plan, true, days, asJSON)
	}
	d, err := openDeskDirFor(cmd, deps, dirFlag)
	if err != nil {
		return err
	}
	defer d.Close() //nolint:errcheck // deletes are not buffered
	n, err := d.Prune(days)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), deskPruneJSON{Removed: n, Days: days, Found: true})
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "pruned=%d days=%d\n", n, days)
	return err
}

// reportNoDeskToPrune is prune, or its preview, on a directory that is not a
// desk: nothing is opened or created, a note names the path on stderr, and the
// result is the empty one with found=false. Exit 0, as an empty desk.
func reportNoDeskToPrune(cmd *cobra.Command, dir string, days int, asJSON, dryRun bool) error {
	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "note: desk not found at %s; nothing to prune\n", safePath(dir)); err != nil {
		return err
	}
	if dryRun {
		return printDeskPrunePlan(cmd.OutOrStdout(), nil, false, days, asJSON)
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), deskPruneJSON{Days: days})
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "pruned=0 days=%d\n", days)
	return err
}

// printDeskPrunePlan is `desk prune --dry-run`'s output for plan.
func printDeskPrunePlan(out io.Writer, plan []desk.PrunedItem, found bool, days int, asJSON bool) error {
	if asJSON {
		items := make([]deskPrunePlanItem, 0, len(plan))
		for _, p := range plan {
			items = append(items, deskPrunePlanItem{State: p.State, Name: p.Name, Newest: p.Newest.UTC()})
		}
		return writeJSON(out, deskPrunePlanJSON{DryRun: true, Found: found, Days: days, WouldRemove: len(plan), Items: items})
	}
	w := &stickyWriter{w: out}
	w.printf("would_prune=%d days=%d found=%t\n", len(plan), days, found)
	for _, p := range plan {
		w.printf("%s/%s newest=%s\n", p.State, safeText(p.Name), p.Newest.UTC().Format(time.RFC3339))
	}
	return w.err
}

func runDeskSupervise(dirFlag, name, sha, kind string) error {
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return err
	}
	if rc := desk.RunSupervisor(dir, name, sha, kind); rc != 0 {
		return WithExitCode(fmt.Errorf("desk item finished with exit %d", rc), rc)
	}
	return nil
}

// deskSupported: the desk core runs here.
const deskSupported = true

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/keymap"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/procstart"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/resume/restore"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/herdrapp"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// restoreNeedsText is printed, with exit 0, where hc or herdr-app is missing:
// forgectl stays usable on setups without the herdr-app fork.
const restoreNeedsText = "needs herdr-app and hc"

// restoreGetWorkers bounds the concurrent hc get calls of one collection.
const restoreGetWorkers = 8

// restoreArgvMaxRunes caps the argv line of the plan.
const restoreArgvMaxRunes = 4096

// restoreHistoryRows is how many audit lines --history prints.
const restoreHistoryRows = 50

// restoreEnv is everything a restore run touches, built per run so a test
// can replace it (restoreEnvFn).
type restoreEnv struct {
	Collect func(ctx context.Context) ([]restore.Terminal, error)
	Window  restore.Window
	Core    restore.Core
	Launch  restore.LaunchFunc
	Roots   []string
	Dir     string
	Now     func() time.Time
	Sleep   func(ctx context.Context, d time.Duration) error
	Pick    func(rows []restore.Row, th theme.Theme) ([]restore.Row, string, error)
	Actor   string
	Machine string
}

// errRestoreUnavailable carries restoreNeedsText (or "no hc core is running")
// out of restoreEnvFn: the run prints it and exits 0.
type errRestoreUnavailable struct{ msg string }

func (e errRestoreUnavailable) Error() string { return e.msg }

// restoreEnvFn builds the production environment. Tests replace it.
var restoreEnvFn = newRestoreEnv

func newResumeRestoreCmd(deps module.Deps) *cobra.Command {
	var dryRun, asJSON, yes, check, history bool
	cmd := &cobra.Command{
		Use:           "restore [--dry-run] [--json] [--yes] [--check] [--history]",
		Short:         "Reopen agent sessions a reboot, a core restart or a closed tab took away",
		Long:          restoreLong,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			out := cmd.OutOrStdout()
			if history {
				return printRestoreHistory(out, asJSON)
			}
			env, err := restoreEnvFn(deps)
			var unavailable errRestoreUnavailable
			if errors.As(err, &unavailable) {
				_, err := fmt.Fprintln(out, unavailable.msg)
				return err
			}
			if err != nil {
				return err // uncoded errors exit 1; an invalid restore_roots carries exit 2
			}
			flags := restoreFlags{dryRun: dryRun, asJSON: asJSON, yes: yes, check: check}
			return jsonVerdict(runResumeRestore(ctx, out, env, flags, deps.Theme), asJSON)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan, start nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plan (or --check, --history) as JSON; applies only with --yes")
	cmd.Flags().BoolVar(&yes, "yes", false, "apply the rows that start selected, without the picker")
	cmd.Flags().BoolVar(&check, "check", false, "report whether each harness's session writer is wired, and exit 1 when one is not")
	cmd.Flags().BoolVar(&history, "history", false, "print the restore audit trail")
	return cmd
}

const restoreLong = "restore brings back the agent sessions (Claude Code, Codex, Pi, agy) that a\n" +
	"reboot, an hc core restart, or an accidental tab or space close took away, each\n" +
	"in its own conversation, in a space and tab named as before.\n\n" +
	"It reads hc's terminals (hc ls --all, hc get) and offers every session whose\n" +
	"terminal was killed or lost, or was reset to a login shell by a core restart,\n" +
	"and that carries a harness session: the agent.kind and agent.session labels\n" +
	"forgectl resume mark writes, or herdr's transcript_path label for Claude Code.\n" +
	"A session already running in another terminal, or started by a restore under\n" +
	"two minutes ago, is skipped. A session marked ended, restored or dismissed is\n" +
	"never offered. A labelled login shell is also what Codex, Pi or agy leave when\n" +
	"they exit normally from a shell prompt, so such a row starts unselected (\"may\n" +
	"have exited normally\") unless its shell started with the running hc core.\n\n" +
	"The command each session runs comes from a fixed table, never from a label:\n\n" +
	"  claude  the argv forgectl resume builds (the launch posture's permission mode)\n" +
	"  codex   codex resume <id>\n" +
	"  pi      pi --session <id>\n" +
	"  agy     agy --conversation=<id>\n\n" +
	"No permission mode is carried. The recorded cwd must be an absolute, clean\n" +
	"directory you own under [resume] restore_roots (default $HOME); for Claude Code\n" +
	"it must also be the cwd forgectl resume resolves for the session. A row that\n" +
	"fails a check shows why and is never started, even if selected.\n\n" +
	"The picker lists every row with its harness, cwd, exact argv, permission mode\n" +
	"and age; rows older than 24 hours start unselected. After picking, choose to\n" +
	"restore the selection or dismiss it (dismissed sessions are never offered\n" +
	"again). Sessions that shared a tab come back as one tab: the first opens it\n" +
	"(reusing an open space with the same name, or the old space itself), the rest\n" +
	"split into it. Sessions with no recorded location open in a space named\n" +
	"\"restored\". Spaces, tabs and splits are made with herdr-app do, never by\n" +
	"typing into a shell. About 5 seconds later each new terminal must be running\n" +
	"its harness; then the old terminal is labelled agent.state=restored.\n\n" +
	"  forgectl resume restore              pick, then restore\n" +
	"  forgectl resume restore --dry-run    print the plan only\n" +
	"  forgectl resume restore --yes        restore the rows that start selected\n" +
	"  forgectl resume restore --json       the plan as JSON (applies only with --yes)\n" +
	"  forgectl resume restore --check      is each harness's writer wired?\n" +
	"  forgectl resume restore --history    the audit trail\n\n" +
	"Every run that acts appends one JSON line per session to resume-restore/audit.jsonl\n" +
	"in forgectl's config directory. Without hc and herdr-app on PATH it prints\n" +
	"\"needs herdr-app and hc\" and exits 0.\n\n" +
	"Exit codes: 0 done (or nothing to do); 1 a restore failed, another restore\n" +
	"holds the lock, or --check found a writer not wired; 130 the picker was\n" +
	"cancelled."

type restoreFlags struct {
	dryRun, asJSON, yes, check bool
}

// Picker actions.
const (
	restoreChoiceRestore = "restore"
	restoreChoiceDismiss = "dismiss"
	restoreChoiceCancel  = "cancel"
)

func runResumeRestore(ctx context.Context, out io.Writer, env restoreEnv, f restoreFlags, th theme.Theme) error {
	terms, err := env.Collect(ctx)
	if err != nil {
		return WithExitCode(err, exitFailed)
	}
	if f.check {
		return printWriterCheck(out, restore.CheckWriters(terms), f.asJSON)
	}
	markers := restore.Markers{Dir: filepath.Join(env.Dir, "inflight")}
	plan := func(terms []restore.Terminal) []restore.Row {
		now := env.Now()
		return restore.Plan(restore.Inputs{
			Terminals: terms, Now: now, InFlight: markers.Load(now),
			Launch: env.Launch, CheckCwd: func(p string) error { return restore.CheckCwd(p, env.Roots) },
		})
	}
	rows := plan(terms)
	// --json is one JSON value on stdout: the plan alone unless --yes applies
	// it, then the plan and the results together.
	switch {
	case f.asJSON && (f.dryRun || !f.yes || len(rows) == 0):
		return writeRestorePlanJSON(out, rows, nil)
	case !f.asJSON:
		printRestorePlan(out, rows)
	}
	if f.dryRun || len(rows) == 0 {
		return nil
	}

	var chosen []restore.Row
	choice := restoreChoiceRestore
	switch {
	case f.yes:
		for _, r := range rows {
			if r.Selected {
				chosen = append(chosen, r)
			}
		}
	case !isInteractiveTTY():
		_, err := fmt.Fprintln(out, "nothing started: no terminal to pick in; pass --yes to restore the rows marked [x]")
		return err
	default:
		var offer []restore.Row
		for _, r := range rows {
			if r.Action != restore.ActionSkippedLive {
				offer = append(offer, r)
			}
		}
		if len(offer) == 0 {
			return nil
		}
		chosen, choice, err = env.Pick(offer, th)
		if err != nil {
			return err
		}
	}
	if choice == restoreChoiceCancel || len(chosen) == 0 {
		_, err := fmt.Fprintln(out, "nothing selected")
		return err
	}

	unlock, err := restore.Lock(env.Dir)
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitFailed)
	}
	defer unlock()

	picked := map[string]bool{}
	for _, r := range chosen {
		picked[restore.Key(r.Kind, r.Session)] = true
	}
	// The plan above predates the lock: the picker can wait for minutes, and
	// another run may have restored a session meanwhile. Read hc again under
	// the lock and act only on the chosen sessions a fresh plan still allows.
	fresh, err := env.Collect(ctx)
	if err != nil {
		return WithExitCode(err, exitFailed)
	}
	chosen, results := restore.Recheck(chosen, plan(fresh), choice == restoreChoiceDismiss)

	switch {
	case len(chosen) == 0:
	case choice == restoreChoiceDismiss:
		results = append(restore.Dismiss(ctx, env.Core, chosen), results...)
	default:
		results = append(restore.Apply(ctx, restore.ApplyEnv{Window: env.Window, Core: env.Core, Markers: markers, Now: env.Now, Sleep: env.Sleep}, chosen), results...)
	}
	// Live and refused rows the operator did not pick are part of the run too.
	for _, r := range rows {
		if !picked[restore.Key(r.Kind, r.Session)] && (r.Action == restore.ActionSkippedLive || r.Action == restore.ActionRefused) {
			results = append(results, restore.Result{Row: r, Action: r.Action, Reason: r.Reason})
		}
	}
	var failed int
	if f.asJSON {
		for _, r := range results {
			if r.Action == restore.ActionFailed {
				failed++
			}
		}
		if err := writeRestorePlanJSON(out, rows, results); err != nil {
			return err
		}
	} else {
		failed = printRestoreResults(out, results)
	}
	if err := restore.AppendAudit(env.Dir, auditEntries(env, results)); err != nil {
		slog.Warn("Encountered an error while writing the restore audit.", "reason", termsafe.Error(err).Error())
	}
	if failed > 0 {
		return WithExitCode(fmt.Errorf("%d session(s) failed to restore; each is listed above and stays selectable", failed), exitFailed)
	}
	return nil
}

func auditEntries(env restoreEnv, results []restore.Result) []restore.AuditEntry {
	run := newRunID()
	at := env.Now().UTC().Format(time.RFC3339)
	out := make([]restore.AuditEntry, 0, len(results))
	for _, r := range results {
		e := restore.AuditEntry{
			RunID: run, Time: at, Machine: env.Machine, Actor: env.Actor,
			Harness: r.Row.Kind, Session: r.Row.Session, Action: r.Action, Reason: r.Reason,
			Space: r.Space, Tab: r.Tab, Terminal: r.Terminal, From: r.Row.Terminal,
		}
		if e.Terminal == "" {
			e.Terminal, e.From = r.Row.Terminal, ""
		}
		out = append(out, e)
	}
	return out
}

func newRunID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// restoreWhere is a row's old location for display: "Space / Tab".
func restoreWhere(r restore.Row) string {
	s, t := r.Location.SpaceName, r.Location.TabName
	switch {
	case s == "" && t == "":
		return "(no location)"
	case t == "":
		return s
	}
	return s + " / " + t
}

func restoreAge(r restore.Row) string {
	if r.LastSeen.IsZero() {
		return "?"
	}
	return relativeTime(r.LastSeen)
}

func restoreMark(r restore.Row) string {
	switch {
	case r.Action == restore.ActionSkippedLive:
		return "live"
	case !r.Restorable():
		return "no"
	case r.Selected:
		return "[x]"
	}
	return "[ ]"
}

// printRestorePlan writes the plan grouped by old space and tab: one header
// per group, then per row the harness, session, cwd, age, and on the next
// line the exact argv and permission mode, or why it cannot run.
func printRestorePlan(out io.Writer, rows []restore.Row) {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(out, "nothing to restore")
		return
	}
	last := ""
	for _, r := range rows {
		if w := restoreWhere(r); w != last {
			_, _ = fmt.Fprintln(out, safeText(w))
			last = w
		}
		_, _ = fmt.Fprintln(out, safeText(fmt.Sprintf("  %-4s %-6s %s  %s  %s  (%s, %s)", restoreMark(r), r.Kind, r.Session, r.Cwd, restoreAge(r), r.Signal, r.Terminal)))
		switch {
		case r.Restorable():
			if r.Note != "" {
				_, _ = fmt.Fprintf(out, "         note %s\n", safeText(r.Note))
			}
			// Escaped and capped at the termsafe ceiling, which is far above any
			// argv the table builds: this line is the review of what would run.
			_, _ = fmt.Fprintf(out, "         argv %s\n         mode %s\n", termsafe.SafeLineMax(strings.Join(r.Argv, " "), restoreArgvMaxRunes), safeText(r.Mode))
		default:
			_, _ = fmt.Fprintf(out, "         %s: %s\n", r.Action, safeText(r.Reason))
		}
	}
}

type restoreRowJSON struct {
	restore.Row
	Space     string `json:"space,omitempty"`
	Tab       string `json:"tab,omitempty"`
	SpaceID   string `json:"space_id,omitempty"`
	TabID     string `json:"tab_id,omitempty"`
	AgeSecond int64  `json:"age_seconds"`
}

type restoreResultJSON struct {
	Harness  string `json:"harness"`
	Session  string `json:"session"`
	Action   string `json:"action"`
	Reason   string `json:"reason,omitempty"`
	Space    string `json:"space_id,omitempty"`
	Tab      string `json:"tab_id,omitempty"`
	Terminal string `json:"terminal,omitempty"`
	From     string `json:"from,omitempty"`
}

// writeRestorePlanJSON writes {"rows":[...]} and, after an apply,
// "results":[...].
func writeRestorePlanJSON(out io.Writer, rows []restore.Row, results []restore.Result) error {
	dto := make([]restoreRowJSON, 0, len(rows))
	for _, r := range rows {
		dto = append(dto, restoreRowJSON{Row: r, Space: r.Location.SpaceName, Tab: r.Location.TabName,
			SpaceID: r.Location.SpaceID, TabID: r.Location.TabID, AgeSecond: int64(r.Age.Seconds())})
	}
	doc := map[string]any{"rows": dto}
	if results != nil {
		res := make([]restoreResultJSON, 0, len(results))
		for _, r := range results {
			res = append(res, restoreResultJSON{Harness: r.Row.Kind, Session: r.Row.Session, Action: r.Action, Reason: r.Reason,
				Space: r.Space, Tab: r.Tab, Terminal: r.Terminal, From: r.Row.Terminal})
		}
		doc["results"] = res
	}
	return termsafe.JSONEncoder(out).Encode(doc)
}

func printRestoreResults(out io.Writer, results []restore.Result) (failed int) {
	for _, r := range results {
		if r.Action == restore.ActionFailed {
			failed++
		}
		line := fmt.Sprintf("%-12s %-6s %s", r.Action, r.Row.Kind, r.Row.Session)
		if r.Terminal != "" && r.Terminal != r.Row.Terminal {
			line += "  " + r.Terminal + " (was " + r.Row.Terminal + ")"
		}
		if r.Reason != "" {
			line += "  " + r.Reason
		}
		_, _ = fmt.Fprintln(out, safeText(line))
	}
	return failed
}

func printWriterCheck(out io.Writer, ws []restore.WriterStatus, asJSON bool) error {
	var bad []string
	for _, w := range ws {
		if !w.Wired() {
			bad = append(bad, w.Harness)
		}
	}
	if asJSON {
		if err := termsafe.JSONEncoder(out).Encode(map[string]any{"writers": ws, "ok": len(bad) == 0}); err != nil {
			return err
		}
	} else {
		for _, w := range ws {
			switch {
			case !w.Wired():
				_, _ = fmt.Fprintf(out, "FAIL writer not wired: %s (%d running, none labelled)\n", w.Harness, w.Running)
			case w.Running == 0:
				_, _ = fmt.Fprintf(out, "SKIP %s: no live sessions\n", w.Harness)
			default:
				_, _ = fmt.Fprintf(out, "PASS %s: %d of %d running sessions labelled\n", w.Harness, w.Labeled, w.Running)
			}
		}
	}
	if len(bad) > 0 {
		return WithExitCode(fmt.Errorf("writer not wired: %s", strings.Join(bad, ", ")), exitFailed)
	}
	return nil
}

func printRestoreHistory(out io.Writer, asJSON bool) error {
	dir, err := config.ResumeRestoreDir()
	if err != nil {
		return WithExitCode(err, exitFailed)
	}
	entries, err := restore.ReadAudit(dir, restoreHistoryRows)
	if err != nil {
		return WithExitCode(err, exitFailed)
	}
	if asJSON {
		if entries == nil {
			entries = []restore.AuditEntry{}
		}
		return termsafe.JSONEncoder(out).Encode(entries)
	}
	if len(entries) == 0 {
		_, err := fmt.Fprintln(out, "no restores recorded")
		return err
	}
	for _, e := range entries {
		line := fmt.Sprintf("%s %s %-12s %-6s %s %s", e.Time, e.RunID, e.Action, e.Harness, e.Session, e.Terminal)
		if e.Reason != "" {
			line += "  " + e.Reason
		}
		_, _ = fmt.Fprintln(out, safeText(line))
	}
	return nil
}

// pickRestoreRows is the picker: a multi-select over the rows (refused rows
// carry their reason and cannot run even when selected), then what to do with
// the selection.
func pickRestoreRows(rows []restore.Row, th theme.Theme) ([]restore.Row, string, error) {
	opts := make([]huh.Option[int], len(rows))
	var chosen []int
	for i, r := range rows {
		label := fmt.Sprintf("%-6s %-32s %-40s %-8s", r.Kind, restoreWhere(r), r.Cwd, restoreAge(r))
		switch {
		case r.Restorable() && r.Note != "":
			label += "  (" + r.Note + ")  " + r.Mode + "  " + strings.Join(r.Argv, " ")
		case r.Restorable():
			label += "  " + r.Mode + "  " + strings.Join(r.Argv, " ")
		default:
			label += "  REFUSED: " + r.Reason
		}
		opts[i] = huh.NewOption(safeText(label), i).Selected(r.Selected)
		if r.Selected {
			chosen = append(chosen, i)
		}
	}
	choice := restoreChoiceRestore
	err := keymap.Suspendable(huh.NewForm(
		huh.NewGroup(
			huh.NewMultiSelect[int]().
				Title("Sessions to bring back: space to toggle, enter to continue, esc to cancel").
				Options(opts...).
				Value(&chosen),
			huh.NewSelect[string]().
				Title("Do what with the selection?").
				Options(
					huh.NewOption("Restore them", restoreChoiceRestore),
					huh.NewOption("Dismiss them (never offer them again)", restoreChoiceDismiss),
					huh.NewOption("Cancel", restoreChoiceCancel),
				).
				Value(&choice),
		),
	)).WithKeyMap(keymap.Cancel()).WithTheme(th.Huh()).Run()
	if err != nil {
		return nil, "", err
	}
	out := make([]restore.Row, 0, len(chosen))
	for _, i := range chosen {
		if i >= 0 && i < len(rows) {
			out = append(out, rows[i])
		}
	}
	return out, choice, nil
}

// restoreLookPath is the PATH seam for hc and herdr-app.
var restoreLookPath = osexec.LookPath

// restoreTools resolves hc and herdr-app to absolute paths, or reports
// restoreNeedsText.
func restoreTools() (hcPath, appPath string, err error) {
	hcPath, herr := restoreLookPath("hc")
	appPath, aerr := restoreLookPath("herdr-app")
	if herr != nil || aerr != nil {
		return "", "", errRestoreUnavailable{restoreNeedsText}
	}
	if hcPath, err = filepath.Abs(hcPath); err != nil {
		return "", "", errRestoreUnavailable{restoreNeedsText}
	}
	if appPath, err = filepath.Abs(appPath); err != nil {
		return "", "", errRestoreUnavailable{restoreNeedsText}
	}
	return hcPath, appPath, nil
}

func newRestoreEnv(deps module.Deps) (restoreEnv, error) {
	hcPath, appPath, err := restoreTools()
	if err != nil {
		return restoreEnv{}, err
	}
	// Reading would start a core when none runs; there is nothing to restore
	// from a core that is not there.
	if !hcadapter.CoreSocketExists(os.Getenv) {
		return restoreEnv{}, errRestoreUnavailable{"no hc core is running; nothing to restore"}
	}
	run := exec.NewOSSensitiveRunner()
	hc, err := hcadapter.New(run, hcPath, os.Getenv)
	if err != nil {
		return restoreEnv{}, err
	}
	app, err := herdrapp.New(run, appPath)
	if err != nil {
		return restoreEnv{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return restoreEnv{}, fmt.Errorf("resolve $HOME: %w", err)
	}
	roots, err := deps.Cfg.ResumeRestoreRoots(home)
	if err != nil {
		return restoreEnv{}, WithExitCode(err, exitUsage)
	}
	dir, err := config.ResumeRestoreDir()
	if err != nil {
		return restoreEnv{}, err
	}
	machine, _ := os.Hostname()
	machine, _, _ = strings.Cut(machine, ".")
	return restoreEnv{
		Collect: func(ctx context.Context) ([]restore.Terminal, error) { return collectTerminals(ctx, hc) },
		Window:  app,
		Core:    hcCore{hc},
		Launch:  newRestoreLaunch(deps),
		Roots:   roots,
		Dir:     dir,
		Now:     time.Now,
		Pick:    pickRestoreRows,
		Actor:   restoreActor(),
		Machine: machine,
	}, nil
}

// restoreActor names who ran the restore.
func restoreActor() string { return restoreActorFrom(os.Getenv, stdinTTYName()) }

// restoreActorAgents are the environment keys each harness sets on the
// processes its agent runs: Claude Code's session id, Codex's thread id
// (seen live in codex 0.169.0's shell tool; see deskRunExtraRefused), and
// Pi's session id (its bash tool) or, failing that, its PI_CODING_AGENT
// marker. agy sets none known, so an agy agent reads as the operator.
var restoreActorAgents = []struct{ harness, idKey, markerKey string }{
	{"claude", "CLAUDE_CODE_SESSION_ID", ""},
	{"codex", "CODEX_THREAD_ID", ""},
	{"pi", "PI_SESSION_ID", "PI_CODING_AGENT"},
}

// restoreActorFrom is "agent:<harness>[:<session>]" for an agent's run, else
// "operator:<tty>" or "operator". A session id is kept only when it is a
// canonical UUID.
func restoreActorFrom(getenv func(string) string, tty string) string {
	for _, a := range restoreActorAgents {
		if id := getenv(a.idKey); hcadapter.ValidHarnessSession(id) {
			return "agent:" + a.harness + ":" + id
		}
		if getenv(a.idKey) != "" || (a.markerKey != "" && getenv(a.markerKey) != "") {
			return "agent:" + a.harness
		}
	}
	if tty != "" {
		return "operator:" + tty
	}
	return "operator"
}

// collectTerminals reads every hc terminal: the list, then hc get for each
// (bounded concurrency). A terminal removed between the two reads is skipped.
func collectTerminals(ctx context.Context, hc *hcadapter.Adapter) ([]restore.Terminal, error) {
	raw, err := hc.ListAllJSON(ctx)
	if err != nil {
		return nil, err
	}
	list, err := restore.DecodeList(raw)
	if err != nil {
		return nil, err
	}
	out := make([]restore.Terminal, len(list))
	ok := make([]bool, len(list))
	sem := make(chan struct{}, restoreGetWorkers)
	var wg sync.WaitGroup
	for i, e := range list {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			raw, err := hc.GetJSON(ctx, e.Address)
			if err != nil {
				return
			}
			t, err := restore.DecodeGet(raw)
			if err != nil || t.Address != e.Address {
				return
			}
			t.Agent = e.Agent
			out[i], ok[i] = t, true
		}()
	}
	wg.Wait()
	terms := make([]restore.Terminal, 0, len(list))
	for i := range out {
		if ok[i] {
			terms = append(terms, out[i])
		}
	}
	stampRestartEvidence(ctx, hc, terms)
	return terms, nil
}

// stampRestartEvidence fills ProcStart and CoreStart on every terminal reset
// to a login shell, the inputs restore.Terminal.RestartedWithCore compares.
// Any read that fails leaves them 0, and the row then starts unselected.
func stampRestartEvidence(ctx context.Context, hc *hcadapter.Adapter, terms []restore.Terminal) {
	var core, coreMS int64
	for i := range terms {
		if !terms[i].ResetToShell() {
			continue
		}
		if core == 0 {
			raw, err := hc.ServerStatusJSON(ctx)
			if err != nil {
				return
			}
			var st struct {
				PID      int   `json:"pid"`
				UptimeMS int64 `json:"uptime_ms"`
			}
			if json.Unmarshal(raw, &st) != nil || st.UptimeMS <= 0 {
				return
			}
			if core, err = procstart.Of(st.PID); err != nil {
				return
			}
			coreMS = time.Now().UnixMilli() - st.UptimeMS
		}
		terms[i].CoreStart, terms[i].CoreStartMS = core, coreMS
		terms[i].ProcStart, _ = procstart.Of(terms[i].PID) // unreadable reads as 0: no evidence
	}
}

// hcCore is restore.Core over the hc adapter.
type hcCore struct{ a *hcadapter.Adapter }

func (c hcCore) Get(ctx context.Context, addr string) (restore.Terminal, error) {
	raw, err := c.a.GetJSON(ctx, addr)
	if err != nil {
		return restore.Terminal{}, err
	}
	return restore.DecodeGet(raw)
}

func (c hcCore) Mark(ctx context.Context, addr string, id restore.Identity) error {
	return c.a.Mark(ctx, addr, hcadapter.AgentIdentity{Kind: id.Kind, Session: id.Session, State: id.State})
}

// restoreCodeModeEnv runs claude with Code Mode set when the session was
// started in it: claude refuses to resume such a session otherwise, and
// herdr-app's argv cannot carry an environment.
const restoreEnvBin = "/usr/bin/env"

// newRestoreLaunch is the harness table. Claude Code goes through forgectl
// resume's resolver (the session's cwd from its own records) and its argv
// builder (launch.ResumeArgs under the launch posture), never its exec path;
// a session whose resolved cwd differs from the terminal's is refused. The
// others take HarnessArgv with the binary resolved here.
func newRestoreLaunch(deps module.Deps) restore.LaunchFunc {
	lc, _ := resolveLaunchConfig(deps.LegacyBoundary, deps.Cfg, "")
	var once sync.Once
	bins := map[string]string{}
	resolveBins := func() {
		if p, err := launch.CodexPath(lc.Defaults); err == nil {
			bins["codex"] = p
		}
		if p, err := launch.PiPath(lc.Defaults); err == nil {
			bins["pi"] = p
		}
		if p, err := osexec.LookPath("agy"); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				bins["agy"] = abs
			}
		}
	}
	return func(kind, session, cwd string) (restore.Launch, error) {
		if kind == "claude" {
			return claudeRestoreLaunch(lc, session, cwd)
		}
		once.Do(resolveBins)
		argv, err := restore.HarnessArgv(kind, bins[kind], session)
		if err != nil {
			return restore.Launch{}, err
		}
		return restore.Launch{Argv: argv, Cwd: cwd, Mode: kind + "'s own default (not carried)"}, nil
	}
}

func claudeRestoreLaunch(lc config.LaunchConfig, session, cwd string) (restore.Launch, error) {
	paths, err := resumePaths()
	if err != nil {
		return restore.Launch{}, fmt.Errorf("locate Claude Code's session records: %w", err)
	}
	sessions, err := resume.Scan(paths, resume.Opts{Filter: session, Limit: 5, IncludeLive: true})
	if err != nil {
		return restore.Launch{}, fmt.Errorf("read Claude Code's session records: %w", termsafe.Error(err))
	}
	var s *resume.Session
	for i := range sessions {
		if sessions[i].ID == session {
			s = &sessions[i]
		}
	}
	switch {
	case s == nil:
		return restore.Launch{}, errors.New("forgectl resume finds no record of this Claude Code session")
	case s.Live:
		return restore.Launch{}, fmt.Errorf("the Claude Code process still runs as pid %d", s.Pid)
	case filepath.Clean(s.Cwd) != cwd:
		return restore.Launch{}, fmt.Errorf("forgectl resume resolves its cwd to %s, not the terminal's", s.Cwd)
	}
	profile, err := launch.Resolve(lc, cwd)
	if err != nil {
		return restore.Launch{}, termsafe.Error(err)
	}
	claudePath, err := launch.ClaudePath(lc.Defaults)
	if err != nil {
		return restore.Launch{}, err
	}
	argv := append([]string{claudePath}, launch.ResumeArgs(profile, session, false)...)
	if transcriptModes(*s).CodeMode {
		argv = append([]string{restoreEnvBin, resume.CodeModeEnv + "=1"}, argv...)
	}
	mode := profile.PermissionMode
	if profile.AllowDanger {
		mode += " (bypass reachable)"
	}
	return restore.Launch{Argv: argv, Cwd: cwd, Mode: mode}, nil
}

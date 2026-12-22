package cli

// Test plan for pr_pick.go
//
// launchPicked (Classification: bulk-launch orchestration)
//   [x] Happy: a non-dimmed selected PR is prepared + launched (tmux new-window
//       for its pr-<N> window)
//   [x] Invariant: a reviewed (dimmed) selected PR is SKIPPED at launch — no
//       prepare, no launch — with a one-line skip note on stderr (decision 1)
//   [x] Boundary: all selections dimmed → nothing launched, explanatory note
//   [x] Boundary: selections exceed the concurrency cap → only the cap's worth
//       prepared/launched, the rest named on stderr as not started
//   [x] Unhappy: the live tmux window count is unreadable → refuse the whole
//       batch, fail-closed — no prepare (no clone) for anything
//
// pickPRs itself remains unexecuted because it drives huh directly. Its label
// renderer is asserted independently, while the wiring guard proves every
// huh.NewOption reaches an approved renderer. The choosePRs boundary below
// covers its headless candidate path, first writer error, and live-TTY seam;
// launchPicked covers the selected-set contract. The esc-to-cancel keymap is
// likewise unassertable without running huh.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func TestChoosePRs_HeadlessWritesExecutableSanitizedCandidates(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickPRsFn
	isInteractiveTTY = func() bool { return interactiveTTY(false, true) }
	pickerCalls := 0
	pickPRsFn = func([]pr.PR, *pr.ReviewedStore, theme.Theme) ([]pr.PR, error) {
		pickerCalls++
		return nil, errors.New("picker reached")
	}
	t.Cleanup(func() { isInteractiveTTY, pickPRsFn = prevTTY, prevPicker })

	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "reviewed.json"))
	prs := []pr.PR{{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 42}, Title: "safe"}, {Ref: pr.Ref{Owner: "c", Repo: "r", Number: 7}, Title: "bad\x1b[31m\t\n"}}
	cmd := &cobra.Command{}
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	_, err := choosePRs(cmd, prs, store, theme.Theme{})
	if got, want := stdout.String(), "cameronsjo/forgectl#42  safe\nc/r#7  bad"+`\x1b[31m\t\n`+"\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if err == nil || !strings.Contains(err.Error(), "2 open PRs require a selection") || ExitCode(err) != 1 {
		t.Errorf("error = %v, want coded selection error", err)
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
}

func TestPrPickCommand_HeadlessWritesCandidatesAndDoesNotLaunch(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickPRsFn
	isInteractiveTTY = func() bool { return interactiveTTY(true, false) }
	pickerCalls := 0
	pickPRsFn = func([]pr.PR, *pr.ReviewedStore, theme.Theme) ([]pr.PR, error) {
		pickerCalls++
		return nil, errors.New("picker reached")
	}
	t.Cleanup(func() { isInteractiveTTY, pickPRsFn = prevTTY, prevPicker })

	searchJSON := "[" + prSearchRow("cameronsjo/forgectl", 42) + "," + prSearchRow("cameronsjo/forgectl", 7) + "]"
	fake := &exec.FakeRunner{RunFunc: prsRunFunc(searchJSON)}
	cmd := newPrPickCmdForClient(pr.New(fake), config.Config{}, filepath.Join(t.TempDir(), "reviewed.json"), theme.Theme{})
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SilenceUsage = true
	if err := cmd.ExecuteContext(context.Background()); err == nil || ExitCode(err) != 1 || !strings.Contains(err.Error(), "2 open PRs require a selection") {
		t.Errorf("error = %v, want coded PR ambiguity error", err)
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
	if got := strings.Count(strings.TrimSpace(stdout.String()), "\n") + 1; got != 2 {
		t.Errorf("stdout candidates = %q, want two rows", stdout.String())
	}
	for _, call := range fake.Calls {
		if call.Name == "tmux" || (call.Name == "gh" && len(call.Args) > 1 && call.Args[0] == "pr" && call.Args[1] == "view") {
			t.Errorf("downstream action call = %s %v", call.Name, call.Args)
		}
	}
}

func TestPrPickCommand_HeadlessWriterErrorStopsBeforePickerOrLaunch(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickPRsFn
	isInteractiveTTY = func() bool { return interactiveTTY(false, true) }
	pickerCalls := 0
	pickPRsFn = func([]pr.PR, *pr.ReviewedStore, theme.Theme) ([]pr.PR, error) { pickerCalls++; return nil, nil }
	t.Cleanup(func() { isInteractiveTTY, pickPRsFn = prevTTY, prevPicker })
	sentinel := errors.New("candidate writer failed")
	fake := &exec.FakeRunner{RunFunc: prsRunFunc("[" + prSearchRow("c/r", 1) + "," + prSearchRow("c/r", 2) + "]")}
	cmd := newPrPickCmdForClient(pr.New(fake), config.Config{}, filepath.Join(t.TempDir(), "reviewed.json"), theme.Theme{})
	cmd.SetOut(failingWriter{err: sentinel})
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	if err := cmd.ExecuteContext(context.Background()); err != sentinel || !errors.Is(err, sentinel) {
		t.Errorf("error = %v, want original writer sentinel", err)
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
	for _, call := range fake.Calls {
		if call.Name == "tmux" || (call.Name == "gh" && len(call.Args) > 1 && call.Args[0] == "pr" && call.Args[1] == "view") {
			t.Errorf("downstream action call = %s %v", call.Name, call.Args)
		}
	}
}

func TestChoosePRs_HeadlessPreservesFirstWriterError(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickPRsFn
	isInteractiveTTY = func() bool { return interactiveTTY(true, false) }
	pickerCalls := 0
	pickPRsFn = func([]pr.PR, *pr.ReviewedStore, theme.Theme) ([]pr.PR, error) { pickerCalls++; return nil, nil }
	t.Cleanup(func() { isInteractiveTTY, pickPRsFn = prevTTY, prevPicker })
	sentinel := errors.New("writer failed")
	cmd := &cobra.Command{}
	cmd.SetOut(failingWriter{err: sentinel})
	_, err := choosePRs(cmd, []pr.PR{{Ref: pr.Ref{Owner: "c", Repo: "r", Number: 1}}}, pr.LoadReviewed(filepath.Join(t.TempDir(), "reviewed.json")), theme.Theme{})
	if !errors.Is(err, sentinel) || err != sentinel {
		t.Errorf("error = %v, want original sentinel", err)
	}
	if pickerCalls != 0 {
		t.Errorf("picker calls = %d, want 0", pickerCalls)
	}
}

func TestChoosePRs_InteractiveCallsPickerOnceWithoutCandidateOutput(t *testing.T) {
	prevTTY, prevPicker := isInteractiveTTY, pickPRsFn
	isInteractiveTTY = func() bool { return interactiveTTY(true, true) }
	want := []pr.PR{{Ref: pr.Ref{Owner: "c", Repo: "r", Number: 1}}}
	pickerCalls := 0
	pickPRsFn = func([]pr.PR, *pr.ReviewedStore, theme.Theme) ([]pr.PR, error) { pickerCalls++; return want, nil }
	t.Cleanup(func() { isInteractiveTTY, pickPRsFn = prevTTY, prevPicker })

	cmd := &cobra.Command{}
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	got, err := choosePRs(cmd, want, pr.LoadReviewed(filepath.Join(t.TempDir(), "reviewed.json")), theme.Theme{})
	if err != nil || len(got) != 1 || got[0].Ref != want[0].Ref {
		t.Errorf("choosePRs = (%+v, %v), want (%+v, nil)", got, err, want)
	}
	if pickerCalls != 1 {
		t.Errorf("picker calls = %d, want 1", pickerCalls)
	}
	if stdout.Len() != 0 {
		t.Errorf("candidate stdout = %q, want empty", stdout.String())
	}
}

func TestPRCandidateLine_MarksReviewedWithoutTerminalStyling(t *testing.T) {
	ref := pr.Ref{Owner: "c", Repo: "r", Number: 1}
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "reviewed.json"), pr.WithNow(func() time.Time {
		return time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
	}))
	if err := store.Mark(ref); err != nil {
		t.Fatal(err)
	}
	got := prCandidateLine(pr.PR{Ref: ref, Title: "done", UpdatedAt: time.Date(2026, 8, 11, 0, 0, 0, 0, time.UTC)}, store)
	if got != "c/r#1  done  (reviewed)" {
		t.Errorf("candidate = %q, want reviewed marker without ANSI styling", got)
	}
}

func TestPRPickerLabel_VisibleEscapesAndOrdinaryStability(t *testing.T) {
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "reviewed.json"))
	ref := pr.Ref{Owner: "c", Repo: "r", Number: 1}
	ordinary := "Fix café picker — issue #324"
	dimStyle := theme.Theme{}.Styles().Muted
	if got, want := prPickerLabel(pr.PR{Ref: ref, Title: ordinary}, store, dimStyle), "c/r#1  "+ordinary; got != want {
		t.Errorf("ordinary picker label = %q, want byte-identical %q", got, want)
	}

	c1 := prPickerLabel(pr.PR{Ref: ref, Title: "left\u009bright"}, store, dimStyle)
	bidi := prPickerLabel(pr.PR{Ref: ref, Title: "left\u202eright"}, store, dimStyle)
	if c1 != `c/r#1  left\u009bright` {
		t.Errorf("C1 picker label = %q", c1)
	}
	if bidi != `c/r#1  left\u202eright` {
		t.Errorf("bidi picker label = %q", bidi)
	}
	if c1 == bidi {
		t.Errorf("distinct hostile titles collapsed to one label: %q", c1)
	}
}

// prepareRunner fakes gh pr view (valid head), git, and tmux for a Prepare +
// Launch + verify round-trip. It is ledger-backed (pr_pick_verify_test.go):
// admission's list-windows sees an empty review session, so capacity is always
// free, and a window dispatched through new-window is then present in the
// verification sweep. A stateless double cannot do both at once, which is what
// forced the bulk tests onto --no-verify.
func prepareRunner() *exec.FakeRunner {
	return newTmuxLedger("forgectl").runner()
}

// unreadableWindowCountRunner fakes gh pr view + git the same as
// prepareRunner, but tmux list-windows fails with an error that is NOT "no
// server running" — a genuinely unreadable window count, which the
// admission gate must treat as fail-closed (never a free-capacity guess).
func unreadableWindowCountRunner() *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "view" {
			return `{"headRefName":"feature","headRefOid":"abc123",` +
				`"headRepositoryOwner":{"login":"cameronsjo"},"headRepository":{"name":"forgectl"}}`, nil
		}
		if name == "tmux" && len(args) > 0 && args[0] == "has-session" {
			return "", nil // session exists
		}
		if name == "tmux" && len(args) > 0 && args[0] == "list-windows" {
			return "", errors.New("boom: tmux exploded")
		}
		return "", nil
	}}
}

// fakeClaudeBin writes an executable stub and points FORGECTL_CLAUDE_BIN at it
// so Launch resolves a claude binary without one on PATH.
func fakeClaudeBin(t *testing.T) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	writeFakeClaude(t, bin, "")
	t.Setenv("FORGECTL_CLAUDE_BIN", bin)
}

// writeFakeClaude writes fakeClaudeScript(body) to path as an owner-only
// executable.
func writeFakeClaude(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Clean(path), []byte(fakeClaudeScript(body)), 0o600); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}
	// G302: an executable stub needs its execute bit; 0700 is owner-only.
	if err := os.Chmod(path, 0o700); err != nil { //nolint:gosec // see above
		t.Fatalf("chmod fake claude: %v", err)
	}
}

// fakeClaudeScript is a stub claude that passes the reviewer's dispatch-time
// checks (pr.claudeAcceptsReviewSettings): it prints a current version for
// --version, and for doctor a whole report (header and footer) that flags
// only the checks' negative control, whose document holds "not-a-boolean". Any other invocation runs
// body, the stub's stand-in for the review itself.
func fakeClaudeScript(body string) string {
	return `#!/bin/sh
if [ "$1" = --version ]; then echo '2.1.285 (Claude Code)'; exit 0; fi
for a in "$@"; do
	if [ "$a" = doctor ]; then
		echo 'Claude Code doctor'
		case "$*" in *not-a-boolean*) printf '\nInvalid settings\n- sandbox.enabled: Expected boolean, but received string\n';; esac
		printf '\nFor a full setup checkup that can also fix issues, run /doctor in a Claude Code session.\n'
		exit 0
	fi
done
` + body + "\n"
}

// fakeCodexBin is fakeClaudeBin's counterpart for the Codex reviewer. Codex is
// not installable on a CI runner, so a test that lets the launch PROCEED past
// the provenance gate must supply the binary itself or it fails on the host
// rather than on the behavior under test. The stub is never executed — the
// resolved path only reaches the faked tmux argv.
func fakeCodexBin(t *testing.T) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake codex: %v", err)
	}
	t.Setenv("FORGECTL_CODEX_BIN", bin)
}

func newTestCmd() (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	return cmd, &out, &errOut
}

// tmuxWindows returns the window names (-n values) of every tmux new-window call.
func tmuxWindows(calls []exec.Call) []string {
	var names []string
	for _, c := range calls {
		if c.Name != "tmux" || len(c.Args) == 0 || c.Args[0] != "new-window" {
			continue
		}
		for i := 0; i+1 < len(c.Args); i++ {
			if c.Args[i] == "-n" {
				names = append(names, c.Args[i+1])
			}
		}
	}
	return names
}

func TestLaunchPicked_SkipsReviewedLaunchesRest(t *testing.T) {
	fakeClaudeBin(t)

	reviewedPath := filepath.Join(t.TempDir(), "pr-reviewed.json")
	dimmed := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 42}
	seedReviewed(t, reviewedPath, dimmed, time.Date(2026, 7, 9, 13, 0, 0, 0, time.UTC))
	store := pr.LoadReviewed(reviewedPath)

	fake := prepareRunner()
	client := pr.New(fake, pr.WithSessionsDir(t.TempDir()), pr.WithTmuxSession("forgectl"),
		pr.WithDispatchWait(func(context.Context) error { return nil }))

	updated := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	selected := []pr.PR{
		{Ref: dimmed, Title: "reviewed one", UpdatedAt: updated},                                            // dimmed → skip
		{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 7}, Title: "fresh", UpdatedAt: updated}, // launch
	}

	cmd, out, errOut := newTestCmd()
	if err := launchPicked(context.Background(), client, config.Config{}, cmd, selected, store, false); err != nil {
		t.Fatalf("launchPicked: %v", err)
	}

	windows := tmuxWindows(fake.Calls)
	launched := pickWindowName(t, 7)
	if !containsStr(windows, launched) {
		t.Errorf("non-dimmed PR #7 should have launched (window %s); windows=%v", launched, windows)
	}
	skipped, err := pr.ReviewWindowName(dimmed)
	if err != nil {
		t.Fatalf("ReviewWindowName(dimmed): %v", err)
	}
	if containsStr(windows, skipped) {
		t.Errorf("reviewed PR #42 must be skipped at launch; windows=%v", windows)
	}
	if !strings.Contains(errOut.String(), "skip cameronsjo/forgectl#42") {
		t.Errorf("want skip note for #42 on stderr, got %q", errOut.String())
	}
	if !strings.Contains(out.String(), "launched clean-room review of cameronsjo/forgectl#7") {
		t.Errorf("want launch line for #7 on stdout, got %q", out.String())
	}
	// The dimmed PR must never reach gh pr view (skipped before prepare).
	for _, c := range fake.Calls {
		if c.Name == "gh" && len(c.Args) >= 3 && c.Args[0] == "pr" && c.Args[1] == "view" && c.Args[2] == "42" {
			t.Errorf("reviewed PR #42 must not be prepared; saw gh pr view 42")
		}
	}
}

func TestLaunchPicked_AllReviewed_NothingLaunched(t *testing.T) {
	fakeClaudeBin(t)

	reviewedPath := filepath.Join(t.TempDir(), "pr-reviewed.json")
	ref := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 42}
	seedReviewed(t, reviewedPath, ref, time.Date(2026, 7, 9, 13, 0, 0, 0, time.UTC))
	store := pr.LoadReviewed(reviewedPath)

	fake := prepareRunner()
	client := pr.New(fake, pr.WithSessionsDir(t.TempDir()), pr.WithTmuxSession("forgectl"),
		pr.WithDispatchWait(func(context.Context) error { return nil }))

	selected := []pr.PR{{Ref: ref, UpdatedAt: time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)}}

	cmd, _, errOut := newTestCmd()
	if err := launchPicked(context.Background(), client, config.Config{}, cmd, selected, store, false); err != nil {
		t.Fatalf("launchPicked: %v", err)
	}
	if len(tmuxWindows(fake.Calls)) != 0 {
		t.Errorf("all-reviewed selection must launch nothing; calls=%v", fake.Calls)
	}
	if !strings.Contains(errOut.String(), "all selected PRs already reviewed") {
		t.Errorf("want all-reviewed note on stderr, got %q", errOut.String())
	}
}

func TestLaunchPicked_CapNamesTheRemainderNotStarted(t *testing.T) {
	fakeClaudeBin(t)

	fake := prepareRunner()
	sessionsDir := t.TempDir()
	client := pr.New(fake, pr.WithSessionsDir(sessionsDir), pr.WithTmuxSession("forgectl"),
		pr.WithDispatchWait(func(context.Context) error { return nil }))
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))

	updated := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	selected := []pr.PR{
		{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 1}, Title: "one", UpdatedAt: updated},
		{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 2}, Title: "two", UpdatedAt: updated},
		{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 3}, Title: "three", UpdatedAt: updated},
	}

	cmd, _, errOut := newTestCmd()
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 2}}
	if err := launchPicked(context.Background(), client, cfg, cmd, selected, store, false); err != nil {
		t.Fatalf("launchPicked: %v", err)
	}

	windows := tmuxWindows(fake.Calls)
	if len(windows) != 2 {
		t.Errorf("want exactly 2 launched windows under cap 2, got %d: %v", len(windows), windows)
	}
	if !strings.Contains(errOut.String(), "1 PR(s) not started, over the review cap (max 2):\n  cameronsjo/forgectl#3\n") {
		t.Errorf("want the not-started note on stderr, got %q", errOut.String())
	}

	summaries, unreadable, err := client.List(context.Background())
	if err != nil || unreadable != 0 {
		t.Fatalf("List: %+v, %d, %v", summaries, unreadable, err)
	}
	if len(summaries) != 2 {
		t.Errorf("records = %d, want only the 2 launched; summaries=%+v", len(summaries), summaries)
	}
}

// A picked PR that already has a review running is refused as a duplicate. It
// must not use up the free slot that the next picked PR can take.
func TestLaunchPicked_RunningPRDoesNotUseUpAFreeSlot(t *testing.T) {
	fakeClaudeBin(t)

	ledger := newTmuxLedger("forgectl")
	fake := ledger.runner()
	client := verifyingClient(t, ledger, fake)
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 2}}

	cmd, _, _ := newTestCmd()
	if err := launchPicked(context.Background(), client, cfg, cmd, pickRefs(1), store, false); err != nil {
		t.Fatalf("launch #1: %v", err)
	}

	cmd, out, errOut := newTestCmd()
	if err := launchPicked(context.Background(), client, cfg, cmd, pickRefs(1, 2), store, false); err != nil {
		t.Fatalf("launchPicked: %v; stderr=%q", err, errOut.String())
	}
	if !strings.Contains(out.String(), "launched clean-room review of cameronsjo/forgectl#2") {
		t.Errorf("stdout = %q, want #2 launched", out.String())
	}
	if !strings.Contains(errOut.String(), "prepare cameronsjo/forgectl#1 failed") {
		t.Errorf("stderr = %q, want #1 reported as a failed prepare", errOut.String())
	}
	if strings.Contains(errOut.String(), "not started") {
		t.Errorf("stderr = %q, want no cap note: no PR was over the cap", errOut.String())
	}
}

func TestLaunchPicked_FreeZeroStartsNothingAndExitsOne(t *testing.T) {
	fakeClaudeBin(t)

	ledger := newTmuxLedger("forgectl")
	// One live review window already occupies the sole slot under a cap of 1,
	// so admission sees free == 0 before any prepare is attempted.
	ledger.live = append(ledger.live, ledgerWindow{id: "@0", name: "pr-already-running"})
	fake := ledger.runner()
	client := verifyingClient(t, ledger, fake)
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))

	cmd, out, errOut := newTestCmd()
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 1}}
	err := launchPicked(context.Background(), client, cfg, cmd, pickRefs(1, 2), store, false)
	if err == nil || ExitCode(err) != 1 {
		t.Fatalf("launchPicked = %v, want exit 1: nothing was started", err)
	}

	if windows := tmuxWindows(fake.Calls); len(windows) != 0 {
		t.Errorf("free == 0 must launch nothing; windows = %v", windows)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want no launch lines when free == 0", out.String())
	}
	if !strings.Contains(errOut.String(), "2 PR(s) not started, over the review cap (max 1):\n  cameronsjo/forgectl#1\n  cameronsjo/forgectl#2\n") {
		t.Errorf("want the not-started note on stderr, got %q", errOut.String())
	}

	summaries, unreadable, err := client.List(context.Background())
	if err != nil || unreadable != 0 {
		t.Fatalf("List: %+v, %d, %v", summaries, unreadable, err)
	}
	if len(summaries) != 0 {
		t.Errorf("records = %+v, want none — nothing was prepared", summaries)
	}
	for _, c := range fake.Calls {
		args := gitenvtest.Strip(c.Args)
		if (c.Name == "git" && len(args) > 0 && args[0] == "clone") ||
			(c.Name == "gh" && len(args) > 1 && args[0] == "pr" && args[1] == "view") {
			t.Errorf("a full cap must view and clone nothing; saw %s %v", c.Name, args)
		}
	}
}

// A PR already under review is refused as a duplicate even when the cap is
// full: neither a free slot nor a higher cap would start it.
func TestLaunchPicked_FullCapRunningPRIsReportedAsDuplicate(t *testing.T) {
	fakeClaudeBin(t)

	ledger := newTmuxLedger("forgectl")
	fake := ledger.runner()
	client := verifyingClient(t, ledger, fake)
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 1}}

	cmd, _, _ := newTestCmd()
	if err := launchPicked(context.Background(), client, cfg, cmd, pickRefs(1), store, false); err != nil {
		t.Fatalf("launch #1: %v", err)
	}

	cmd, _, errOut := newTestCmd()
	err := launchPicked(context.Background(), client, cfg, cmd, pickRefs(1), store, false)
	if err == nil || ExitCode(err) != 1 {
		t.Fatalf("launchPicked = %v, want exit 1: nothing was started", err)
	}
	got := errOut.String()
	if !strings.Contains(got, "prepare cameronsjo/forgectl#1 failed") || !strings.Contains(got, "already has a session record") {
		t.Errorf("stderr = %q, want the duplicate refusal", got)
	}
	if strings.Contains(got, "not started") || strings.Contains(got, "max_concurrent") {
		t.Errorf("stderr = %q, want no cap advice", got)
	}
}

// A failed prepare gives its slot back after the PRs behind it were already
// refused at the cap, so the advice must not be to tear a review down.
func TestLaunchPicked_CapAdviceNeverSaysTeardown(t *testing.T) {
	fakeClaudeBin(t)

	ledger := newTmuxLedger("forgectl")
	fake := ledger.runner()
	inner := fake.RunFunc
	fake.RunFunc = func(name string, args []string) (string, error) {
		if name == "gh" && len(args) >= 3 && args[0] == "pr" && args[1] == "view" && args[2] == "1" {
			return "", errors.New("gh: boom")
		}
		return inner(name, args)
	}
	client := verifyingClient(t, ledger, fake)
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))

	cmd, _, errOut := newTestCmd()
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 1}}
	err := launchPicked(context.Background(), client, cfg, cmd, pickRefs(1, 2), store, false)
	if err == nil || ExitCode(err) != 1 {
		t.Fatalf("launchPicked = %v, want exit 1: nothing was started", err)
	}
	got := errOut.String()
	if !strings.Contains(got, "prepare cameronsjo/forgectl#1 failed") ||
		!strings.Contains(got, "1 PR(s) not started, over the review cap (max 1):\n  cameronsjo/forgectl#2\n") {
		t.Fatalf("stderr = %q, want #1 failed and #2 over the cap", got)
	}
	if strings.Contains(got, "teardown") {
		t.Errorf("stderr = %q, want no advice to tear a review down", got)
	}
	if !strings.Contains(got, "forgectl pr list") || !strings.Contains(got, "pick again once a slot is free") {
		t.Errorf("stderr = %q, want the list and pick-again advice", got)
	}
}

// Another launcher can take the last slot after pick's own count. The PR that
// lost it is listed as not started, not as a failed prepare.
func TestLaunchPicked_SlotTakenByAPeerIsListedAsNotStarted(t *testing.T) {
	fakeClaudeBin(t)

	ledger := newTmuxLedger("forgectl")
	fake := ledger.runner()
	sessionsDir := t.TempDir()
	newClient := func(r *exec.FakeRunner) *pr.Client {
		return pr.New(r, pr.WithSessionsDir(sessionsDir), pr.WithTmuxSession("forgectl"),
			pr.WithDispatchWait(func(context.Context) error { return nil }))
	}
	peer := newClient(ledger.runner())
	inner := fake.RunFunc
	taken := false
	fake.RunFunc = func(name string, args []string) (string, error) {
		// tmux -V runs after the count and before the batch reservation.
		if !taken && name == "tmux" && len(args) > 0 && args[0] == "-V" {
			taken = true
			ref := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 9}
			if _, err := peer.Reserve(context.Background(), ref, 1, pr.PrepareOpts{Agent: "claude"}); err != nil {
				t.Errorf("peer reserve: %v", err)
			}
		}
		return inner(name, args)
	}
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))

	cmd, _, errOut := newTestCmd()
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 1}}
	err := launchPicked(context.Background(), newClient(fake), cfg, cmd, pickRefs(1), store, false)
	if !taken {
		t.Fatal("the peer never reserved; the test set nothing up")
	}
	if err == nil || ExitCode(err) != 1 {
		t.Fatalf("launchPicked = %v, want exit 1: nothing was started", err)
	}
	got := errOut.String()
	if !strings.Contains(got, "1 PR(s) not started, over the review cap (max 1):\n  cameronsjo/forgectl#1\n") {
		t.Errorf("stderr = %q, want #1 listed as not started", got)
	}
	if strings.Contains(got, "failed") {
		t.Errorf("stderr = %q, want no failed-prepare line", got)
	}
}

func TestLaunchPicked_UnreadableWindowCount_RefusesBatch(t *testing.T) {
	fakeClaudeBin(t)

	fake := unreadableWindowCountRunner()
	client := pr.New(fake, pr.WithSessionsDir(t.TempDir()), pr.WithTmuxSession("forgectl"))
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))

	updated := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
	selected := []pr.PR{
		{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 1}, Title: "one", UpdatedAt: updated},
	}

	cmd, _, _ := newTestCmd()
	if err := launchPicked(context.Background(), client, config.Config{}, cmd, selected, store, false); err == nil {
		t.Fatal("launchPicked: want error on unreadable window count, got nil")
	}

	if windows := tmuxWindows(fake.Calls); len(windows) != 0 {
		t.Errorf("unreadable count must launch nothing; windows=%v", windows)
	}
	for _, c := range fake.Calls {
		if args := gitenvtest.Strip(c.Args); c.Name == "git" && len(args) > 0 && args[0] == "clone" {
			t.Errorf("unreadable count must refuse BEFORE any prepare/clone; saw git clone call: %+v", c)
		}
	}
}

func containsStr(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// TestLaunchPicked_RefusedAgentPairingCreatesNoState pins the gate ahead of the
// batch reservation. Every picked ref is third-party, so an agent the gate
// refuses for third-party content must refuse before a single slot is reserved
// — with free slots and without. Without the gate the launch branch parked N
// needs-repair records.
func TestLaunchPicked_RefusedAgentPairingCreatesNoState(t *testing.T) {
	fakeCodexBin(t)
	t.Setenv("FORGECTL_PR_AGENT", "codex")

	for _, tc := range []struct {
		name string
		cap  int
	}{
		{"launch branch", 2},
		{"no free slot", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := newTmuxLedger("forgectl")
			if tc.name == "no free slot" {
				ledger.live = append(ledger.live, ledgerWindow{id: "@0", name: "pr-already-running"})
			}
			fake := ledger.runner()
			sessionsDir := t.TempDir()
			client := pr.New(fake, pr.WithSessionsDir(sessionsDir), pr.WithTmuxSession("forgectl"),
				pr.WithDispatchWait(func(context.Context) error { return nil }))
			store := pr.LoadReviewed(filepath.Join(t.TempDir(), "pr-reviewed.json"))
			updated := time.Date(2026, 7, 9, 12, 0, 0, 0, time.UTC)
			selected := []pr.PR{
				{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 1}, Title: "one", UpdatedAt: updated},
			}
			cmd, _, _ := newTestCmd()
			cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: tc.cap}}

			err := launchPicked(context.Background(), client, cfg, cmd, selected, store, false)
			// The gate's own refusal, not just any error: at a full cap the launch
			// fails for want of a slot whether or not the gate ran.
			want := pr.CheckAgentForReview("codex", pr.ReviewProvenanceThirdParty)
			if err == nil || want == nil || err.Error() != want.Error() {
				t.Fatalf("launchPicked = %v, want the agent gate's refusal of a codex review of third-party content", err)
			}
			entries, readErr := os.ReadDir(sessionsDir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, e := range entries {
				if filepath.Ext(e.Name()) == ".json" {
					t.Errorf("a refused pairing wrote a session record: %s", e.Name())
				}
			}
			if windows := tmuxWindows(fake.Calls); len(windows) != 0 {
				t.Errorf("a refused pairing launched windows: %v", windows)
			}
		})
	}
}

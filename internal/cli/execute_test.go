package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
	"github.com/cameronsjo/forgectl/internal/tui"
)

func TestInteractiveTTY_RequiresBothDescriptors(t *testing.T) {
	for _, tt := range []struct {
		name            string
		stdinTTY        bool
		stdoutTTY       bool
		wantInteractive bool
	}{
		{name: "neither", stdinTTY: false, stdoutTTY: false, wantInteractive: false},
		{name: "stdout only", stdinTTY: false, stdoutTTY: true, wantInteractive: false},
		{name: "stdin only", stdinTTY: true, stdoutTTY: false, wantInteractive: false},
		{name: "both", stdinTTY: true, stdoutTTY: true, wantInteractive: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := interactiveTTY(tt.stdinTTY, tt.stdoutTTY); got != tt.wantInteractive {
				t.Errorf("interactiveTTY(%t, %t) = %t, want %t", tt.stdinTTY, tt.stdoutTTY, got, tt.wantInteractive)
			}
		})
	}
}

// --- group parents refuse stray tokens (forgectl#479) ---

// hubArgsAllowlist names parents that legitimately take arbitrary args on
// their own invocation — launch's Use is "launch [harness args…]", the
// pre-Cobra passthrough for the launcher. Every other parent with
// subcommands and its own RunE must reject a stray token via Args, or a typo
// of a real subverb (quarantine's `restor` for `restore`) falls through to
// that RunE with the typo as an ignored positional.
var hubArgsAllowlist = map[string]bool{"launch": true}

// TestGroupParentsRefuseStrayTokens walks every top-level command: a parent
// with subcommands AND its own RunE must declare Args, or an unmatched
// subverb reaches that RunE instead of Cobra's own unknown-command error.
// Commit ordering matters here: this must be true before shouldLaunchTUI's
// unknown-subverb arm is removed, because that arm is today the only thing
// standing between `quarantine restor` and a real quarantine hide.
func TestGroupParentsRefuseStrayTokens(t *testing.T) {
	root := newRoot(module.Deps{Runner: &exec.FakeRunner{}})
	for _, cmd := range root.Commands() {
		if len(cmd.Commands()) == 0 || cmd.RunE == nil {
			continue
		}
		if hubArgsAllowlist[cmd.Name()] {
			continue
		}
		if cmd.Args == nil {
			t.Errorf("command %q has subcommands and its own RunE but no Args validator — a stray subverb falls through to RunE instead of Cobra's unknown-command error", cmd.Name())
		}
	}
}

// TestUnknownVerbReturnsCobraError pins the fix directly: an unknown verb or
// subverb must fail with Cobra's own error, never open the TUI (which would
// read as a Bubble Tea error/hang under go test's non-terminal stdio). tmux is
// one: forgectl has no tmux command.
func TestUnknownVerbReturnsCobraError(t *testing.T) {
	for _, args := range [][]string{{"tmux"}, {"tmux", "ls"}, {"projects", "frobnicate"}} {
		root := newRoot(module.Deps{Runner: &exec.FakeRunner{}})
		root.SetOut(new(bytes.Buffer))
		root.SetErr(new(bytes.Buffer))
		root.SetArgs(args)

		err := root.Execute()
		if err == nil {
			t.Fatalf("%v: expected an unknown-command error, got nil", args)
		}
		if !strings.Contains(err.Error(), "unknown command") {
			t.Errorf("%v: error = %q, want cobra's unknown-command error", args, err.Error())
		}
	}
}

// --- ActionRunVerb re-enters the typed dispatch pipeline (forgectl#479) ---

// TestRunHubVerb_MatchesTypedDispatch pins the Architecture's re-entry
// claim directly: a hub-selected "launch which" and a typed "forgectl
// launch which" must produce byte-identical stdout, because runHubVerb
// hands the same argv to the same execCommand a typed invocation uses —
// launchIntercept and the extension rungs apply either way.
func TestRunHubVerb_MatchesTypedDispatch(t *testing.T) {
	t.Setenv(skipLegacyMigrateEnv, "1") // skip the migration side-effects; not what this test is about

	deps := module.Deps{Runner: &exec.FakeRunner{}, Theme: theme.Default()}
	argv := []string{"launch", "which"}

	var hubOut bytes.Buffer
	hubRoot := newRoot(deps)
	hubRoot.SetOut(&hubOut)
	hubRoot.SetErr(new(bytes.Buffer))
	if err := runHubVerb(context.Background(), deps, hubRoot, argv, deps.Theme); err != nil {
		t.Fatalf("runHubVerb() error = %v", err)
	}

	var typedOut bytes.Buffer
	typedRoot := newRoot(deps)
	typedRoot.SetOut(&typedOut)
	typedRoot.SetErr(new(bytes.Buffer))
	if err := execCommand(context.Background(), typedRoot, argv, deps.Theme); err != nil {
		t.Fatalf("execCommand() error = %v", err)
	}

	if hubOut.String() != typedOut.String() {
		t.Errorf("hub-selected output differs from typed dispatch:\nhub:   %q\ntyped: %q", hubOut.String(), typedOut.String())
	}
}

// TestRunAction_ActionShowInvocationPrintsAndDoesNotRun pins the NeedsArgs
// leaf's contract: the caller prints "$ forgectl <line>" (placeholder
// intact) to stderr and runs nothing.
func TestRunAction_ActionShowInvocationPrintsAndDoesNotRun(t *testing.T) {
	th := theme.Default()
	line := hubDollarLine(th, []string{"pr", "<ref>"})
	if !strings.Contains(line, "$ forgectl pr <ref>") {
		t.Errorf("hubDollarLine(...) = %q, want it to contain %q", line, "$ forgectl pr <ref>")
	}
}

// --- leadsWithLiteral / literal-preserving error rendering (forgectl#481, #858) ---

func TestLeadsWithLiteral(t *testing.T) {
	for _, tt := range []struct {
		name string
		msg  string
		want bool
	}{
		{name: "leading dotfile", msg: ".env not found", want: true},
		{name: "leading absolute path", msg: "/etc/passwd is unreadable", want: true},
		{name: "leading relative path", msg: "config/local.toml not found", want: true},
		{name: "leading long flag", msg: "--limit must be at least 1, not 0", want: true},
		{name: "leading short flag", msg: "-n must be positive", want: true},
		{name: "leading quoted dotfile", msg: `".sops.yaml" not found`, want: true},
		{name: "leading quoted bare name", msg: `"envrc" not found`, want: true},
		{name: "leading quoted capped path", msg: `"/home/a"…"/b.env" not found`, want: true},
		{name: "leading bare file name", msg: "secrets.yaml not found", want: true},
		{name: "leading bare file name with a colon", msg: "secrets.yaml: unreadable", want: true},
		{name: "dotted non-path word (version)", msg: "v1.2 is required", want: true},
		{name: "dotted non-path word (abbreviation)", msg: "e.g. a key", want: true},
		{name: "sentence ending in a dot", msg: "Failed.", want: false},
		{name: "prose with a path later", msg: "example file .env.example not found", want: false},
		{name: "ordinary prose", msg: "plain failure", want: false},
		{name: "empty", msg: "", want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := leadsWithLiteral(tt.msg); got != tt.want {
				t.Errorf("leadsWithLiteral(%q) = %t, want %t", tt.msg, got, tt.want)
			}
		})
	}
}

// TestFangErrorSinkKeepsPathCaseForLeadingPathErrors pins the specific
// corruption fang's ErrorText transform causes: it title-cases only the
// FIRST WORD of a message, so a path-leading error like ".env not found"
// arrives as ".Env not found" — a spelling that does not exist and that a
// --file value the user typed byte-for-byte should never grow letters it
// did not have.
func TestFangErrorSinkKeepsPathCaseForLeadingPathErrors(t *testing.T) {
	root := &cobra.Command{
		Use:          "forgectl",
		SilenceUsage: true,
		RunE: func(*cobra.Command, []string) error {
			return errors.New(".env not found")
		},
	}
	var stderr bytes.Buffer
	root.SetOut(new(bytes.Buffer))
	root.SetErr(&stderr)
	root.SetArgs(nil)

	if err := fang.Execute(context.Background(), root, fangOptions("0.0.0", "deadbeef", theme.Default())...); err == nil {
		t.Fatal("expected the command to fail")
	}
	out := stderr.String()
	if !strings.Contains(out, ".env not found.") {
		t.Errorf("path-leading error lost its original case: %q", out)
	}
	if strings.Contains(out, ".Env") {
		t.Errorf("path-leading error was title-cased: %q", out)
	}
}

// TestFangErrorSinkKeepsFlagCaseForLeadingFlagErrors is the flag-token twin
// (forgectl#670): "--limit must be ..." must not become "--Limit", and an
// ordinary message must still be capitalised.
func TestFangErrorSinkKeepsFlagCaseForLeadingFlagErrors(t *testing.T) {
	for _, tt := range []struct {
		msg, want, notWant string
	}{
		{"--limit must be at least 1, not 0", "--limit must be at least 1, not 0.", "--Limit"},
		{`".sops.yaml" not found`, `".sops.yaml" not found.`, ".Sops"},
		{`"envrc" not found`, `"envrc" not found.`, `"Envrc"`},
		{"secrets.yaml not found", "secrets.yaml not found.", "Secrets"},
		{"plain failure", "Plain failure.", ""},
	} {
		root := &cobra.Command{
			Use:          "forgectl",
			SilenceUsage: true,
			RunE:         func(*cobra.Command, []string) error { return errors.New(tt.msg) },
		}
		var stderr bytes.Buffer
		root.SetOut(new(bytes.Buffer))
		root.SetErr(&stderr)
		root.SetArgs(nil)

		if err := fang.Execute(context.Background(), root, fangOptions("0.0.0", "deadbeef", theme.Default())...); err == nil {
			t.Fatal("expected the command to fail")
		}
		out := stderr.String()
		if !strings.Contains(out, tt.want) {
			t.Errorf("message %q rendered as %q, want it to contain %q", tt.msg, out, tt.want)
		}
		if tt.notWant != "" && strings.Contains(out, tt.notWant) {
			t.Errorf("message %q was title-cased: %q", tt.msg, out)
		}
	}
}

// TestFangErrorSinkStructuredHeadlinePathLeadingKeepsCase is
// renderStructuredTerminalError's sibling of the test above — the
// structured error surface applies the same UnsetTransform guard to its
// headline.
func TestFangErrorSinkStructuredHeadlinePathLeadingKeepsCase(t *testing.T) {
	root := &cobra.Command{
		Use:          "forgectl",
		SilenceUsage: true,
		Args: func(*cobra.Command, []string) error {
			return &structuredTerminalError{headline: "/etc/passwd is unreadable"}
		},
		RunE: func(*cobra.Command, []string) error { return nil },
	}
	var stderr bytes.Buffer
	root.SetOut(new(bytes.Buffer))
	root.SetErr(&stderr)
	root.SetArgs(nil)

	if err := fang.Execute(context.Background(), root, fangOptions("0.0.0", "deadbeef", theme.Default())...); err == nil {
		t.Fatal("expected the command to fail")
	}
	out := stderr.String()
	if !strings.Contains(out, "/etc/passwd is unreadable.") {
		t.Errorf("structured headline lost its original case: %q", out)
	}
	if strings.Contains(out, "/Etc") {
		t.Errorf("structured headline was title-cased: %q", out)
	}
}

// TestUnknownCommandTailPointsToTheMenu pins the unknown-command tail's
// updated text (forgectl#479): the old fang-authored "Try --help for usage."
// grows a second clause pointing at the hub.
func TestUnknownCommandTailPointsToTheMenu(t *testing.T) {
	var buf bytes.Buffer
	err := &structuredTerminalError{headline: `unknown command "frobnicate" for "forgectl"`}
	renderStructuredTerminalError(&buf, fang.Styles{}, err)
	want := "Try --help for usage, or run forgectl with no arguments for the menu."
	if !strings.Contains(buf.String(), want) {
		t.Errorf("unknown-command tail = %q, want it to contain %q", buf.String(), want)
	}
}

// TestRootLongNamesTheMenu pins root's Long text verbatim (Architecture).
func TestRootLongNamesTheMenu(t *testing.T) {
	root := newRoot(module.Deps{Runner: &exec.FakeRunner{}})
	want := `forgectl: your workbench from one command.

Type a command (forgectl status) or run forgectl alone for the menu.
New here? forgectl init, then forgectl doctor.
Agents: state verbs take --json; forgectl menu --json <command> lists its
verbs. Exit codes: 0 ok, 1 failed, 2 usage, 3 unauthorized, 4 refused
(docs/exit-codes.md).`
	if root.Long != want {
		t.Errorf("root.Long = %q, want %q", root.Long, want)
	}
}

// TestTermsafeErrorHandler_SilentCodedError_RendersNothing pins
// silentCodedError's whole reason to exist: env check --json has already
// written its one JSON object to stderr, and fang's error frame must not
// be appended after it.
func TestTermsafeErrorHandler_SilentCodedError_RendersNothing(t *testing.T) {
	var buf bytes.Buffer
	err := &silentCodedError{code: 2}
	termsafeErrorHandler(&buf, fang.Styles{}, err)
	if buf.Len() != 0 {
		t.Errorf("termsafeErrorHandler wrote %q for a silentCodedError, want nothing", buf.String())
	}
	if got := ExitCode(err); got != 2 {
		t.Errorf("ExitCode(silentCodedError) = %d, want 2", got)
	}
}

// TestTermsafeErrorHandler_CapsAWrappedPathError is #837's backstop: a
// *PathError wrapped by fmt.Errorf before it reached the root handler was
// escaped but echoed at any length. The handler caps it now, and running it
// over an error it already made safe renders the same text.
//
// Mutation: make termsafe.Error's fallback branch SafeLine(errorText(err))
// again and the whole path reaches the output.
func TestTermsafeErrorHandler_CapsAWrappedPathError(t *testing.T) {
	long := "/" + strings.Repeat("a", 4*termsafe.PathEchoMaxRunes) + "TAIL"
	wrapped := fmt.Errorf("resolve cwd: %w", &os.PathError{Op: "stat", Path: long, Err: errors.New("denied")})
	var buf bytes.Buffer
	termsafeErrorHandler(&buf, fang.Styles{}, wrapped)
	got := buf.String()
	if n := strings.Count(got, "a"); n > 2*termsafe.PathEchoMaxRunes {
		t.Fatalf("root handler echoed %d path runes; want the path capped: %q", n, got)
	}
	if !strings.Contains(got, `TAIL"`) {
		t.Errorf("root handler output %q lost the path's tail", got)
	}
	var again bytes.Buffer
	termsafeErrorHandler(&again, fang.Styles{}, termsafe.Error(wrapped))
	if again.String() != got {
		t.Errorf("root handler is not idempotent:\n%q\nthen\n%q", got, again.String())
	}
}

func TestNeedsLegacyBoundary(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{args: nil, want: true},
		{args: []string{}, want: true},
		{args: []string{"launch"}, want: true},
		{args: []string{"launch", "--dry-run"}, want: true},
		{args: []string{"cl", "which"}, want: true},
		{args: []string{"--no-icons", "launch"}, want: true},
		{args: []string{"resume"}, want: true},
		{args: []string{"resume", "ls", "--json"}, want: true},
		{args: []string{"doctor", "--json"}, want: true},
		{args: []string{"config", "--json"}, want: true},
		{args: []string{"cfg"}, want: true},
		{args: []string{"init", "--dry-run"}, want: true},
		{args: []string{"menu", "--json"}, want: true},
		{args: []string{"resume", "snapshot", "--quiet"}, want: false},
		{args: []string{"--no-icons", "resume", "snapshot"}, want: false},
		{args: []string{"surface", "event", "--harness", "claude"}, want: false},
		{args: []string{"events", "list", "--json"}, want: false},
		{args: []string{"attention", "list", "--json"}, want: false},
		{args: []string{"--version"}, want: false},
		{args: []string{"-v"}, want: false},
		{args: []string{"version"}, want: false},
		{args: []string{"--help"}, want: false},
		{args: []string{"projects", "list"}, want: false},
	} {
		if got := needsLegacyBoundary(tt.args); got != tt.want {
			t.Errorf("needsLegacyBoundary(%q) = %v, want %v", tt.args, got, tt.want)
		}
	}
}

func TestExecute_StatelessVerbsSkipPrepareLegacyBoundary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")

	prevBoundary := prepareLegacyBoundary
	t.Cleanup(func() { prepareLegacyBoundary = prevBoundary })
	prepareLegacyBoundary = func(config.EnvSnapshot, config.MigrationFS) (*config.LegacyMigrationBoundary, error) {
		t.Error("prepareLegacyBoundary ran for a stateless invocation")
		return nil, errors.New("unexpected legacy boundary probe")
	}

	for _, argv := range [][]string{
		{"--version"},
		{"version"},
		{"surface", "event"},
	} {
		withArgs(t, argv...)
		_ = Execute(context.Background())
	}
}

func TestExecCommand_GuardsCompletionInit(t *testing.T) {
	deps := module.Deps{Runner: &exec.FakeRunner{}, Theme: theme.Default()}
	hasCompletion := func(root *cobra.Command) bool {
		for _, c := range root.Commands() {
			if c.Name() == "completion" {
				return true
			}
		}
		return false
	}

	for _, argv := range [][]string{{"version"}, {"--version"}} {
		root := newRootForArgs(deps, argv)
		root.SetOut(new(bytes.Buffer))
		root.SetErr(new(bytes.Buffer))
		if err := execCommand(context.Background(), root, argv, deps.Theme); err != nil {
			t.Fatalf("execCommand(%q): %v", argv, err)
		}
		if hasCompletion(root) {
			t.Errorf("execCommand(%q) initialized completion commands unnecessarily", argv)
		}
	}

	for _, argv := range [][]string{{"completion", "zsh"}, {"--help"}} {
		root := newRootForArgs(deps, argv)
		root.SetOut(new(bytes.Buffer))
		root.SetErr(new(bytes.Buffer))
		if err := execCommand(context.Background(), root, argv, deps.Theme); err != nil {
			t.Fatalf("execCommand(%q): %v", argv, err)
		}
		if !hasCompletion(root) {
			t.Errorf("execCommand(%q) did not initialize completion command", argv)
		}
	}

	// An unknown top-level typo of "completion" still suggests "completion".
	typoRoot := newRootForArgs(deps, []string{"completio"})
	var stderr bytes.Buffer
	typoRoot.SetOut(new(bytes.Buffer))
	typoRoot.SetErr(&stderr)
	if err := execCommand(context.Background(), typoRoot, []string{"completio"}, deps.Theme); err == nil {
		t.Fatal("completio unexpectedly succeeded")
	}
	if !strings.Contains(stderr.String(), "completion") {
		t.Errorf("typo stderr %q lacks suggestion for completion", stderr.String())
	}
}

func TestExecute_RouteTUIBuildsRootOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")

	prevTTY, prevDumb, prevRoot, prevHub := isInteractiveTTY, termIsDumb, buildRoot, runHubTUI
	t.Cleanup(func() {
		isInteractiveTTY, termIsDumb, buildRoot, runHubTUI = prevTTY, prevDumb, prevRoot, prevHub
	})

	builds := 0
	isInteractiveTTY = func() bool { return true }
	termIsDumb = func() bool { return false }
	buildRoot = func(deps module.Deps) *cobra.Command {
		builds++
		return prevRoot(deps)
	}
	runHubTUI = func(_ context.Context, opts tui.RunOptions) (tui.Action, error) {
		if len(opts.Hub) == 0 {
			t.Error("routeTUI received an incomplete hub with no entries")
		}
		return tui.Action{Kind: tui.ActionNone}, nil
	}

	withArgs(t)
	if err := Execute(context.Background()); err != nil {
		t.Fatalf("Execute() on bare TUI route = %v", err)
	}
	if builds != 1 {
		t.Errorf("routeTUI called buildRoot %d times, want 1", builds)
	}
}

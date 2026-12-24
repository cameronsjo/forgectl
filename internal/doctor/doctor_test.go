package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/bench"
	"github.com/cameronsjo/forgectl/internal/bless"
	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubapp"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/schedule"
)

// redirectConfigDir points os.UserConfigDir() at a fresh temp dir for the
// test (mirrors internal/config's own test helper of the same name) — every
// check that resolves a config-derived path needs this so tests never touch
// the real machine's forgectl config dir.
func redirectConfigDir(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
}

// fakeLookPath returns a LookPath stub that resolves only the names in
// found, erroring for everything else — the seam every PATH-presence check
// (checkBinary, checkGh, checkForgectlVersion's brew probe) goes through.
func fakeLookPath(found ...string) func(string) (string, error) {
	set := make(map[string]bool, len(found))
	for _, n := range found {
		set[n] = true
	}
	return func(name string) (string, error) {
		if set[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
}

func fakeProber(code int) bench.Prober {
	return &stubProber{code: code}
}

type stubProber struct{ code int }

func (s *stubProber) Probe(_ context.Context, _ string) (int, error) { return s.code, nil }

func TestCheckClaude(t *testing.T) {
	redirectConfigDir(t)
	// FORGECTL_CLAUDE_BIN outranks [launch.defaults].binary_path (see
	// launch.ClaudePath's precedence order) — clear it so an operator's
	// ambient override never leaks into this test's expectations.
	t.Setenv("FORGECTL_CLAUDE_BIN", "")
	dir := t.TempDir()
	claudePath := dir + "/claude"
	if err := os.WriteFile(claudePath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	d := Deps{Cfg: config.Config{Launch: config.LaunchConfig{Defaults: config.LaunchDefaults{BinaryPath: claudePath}}}}
	check := checkClaude(d)
	if check.State != StateOK {
		t.Errorf("state = %q, detail = %q; want ok", check.State, check.Detail)
	}

	d.Cfg.Launch.Defaults.BinaryPath = dir + "/does-not-exist"
	check = checkClaude(d)
	if check.State != StateFail || check.Hint == "" {
		t.Errorf("missing claude: state = %q, hint = %q; want fail with a hint", check.State, check.Hint)
	}
}

func TestCheckConfig(t *testing.T) {
	redirectConfigDir(t)
	dir, err := config.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir[:len(dir)-len("/config.toml")], 0o755); err != nil {
		t.Fatal(err)
	}

	// No file at all: valid (built-in defaults), but reported as not
	// created rather than ok, with init as the hint.
	check := checkConfig(Deps{})
	if check.State != StateSkip || !strings.Contains(check.Hint, "forgectl init") {
		t.Errorf("no config file: state = %q, hint = %q; want skip pointing at forgectl init", check.State, check.Hint)
	}

	// A valid file: ok, naming the path.
	if err := os.WriteFile(dir, []byte("log_level = \"off\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check = checkConfig(Deps{})
	if check.State != StateOK || check.Detail != dir {
		t.Errorf("valid config: state = %q, detail = %q; want ok with the path", check.State, check.Detail)
	}

	// Malformed TOML: fail, with a hint.
	if err := os.WriteFile(dir, []byte("not [ valid toml"), 0o644); err != nil {
		t.Fatal(err)
	}
	check = checkConfig(Deps{})
	if check.State != StateFail || check.Hint == "" {
		t.Errorf("malformed config: state = %q, hint = %q; want fail with a hint", check.State, check.Hint)
	}
}

func TestCheckLogPath(t *testing.T) {
	redirectConfigDir(t)

	check := checkLogPath(Deps{Cfg: config.Config{LogFile: "-"}})
	if check.State != StateOK || check.Detail == "" {
		t.Errorf("stderr log: state = %q, detail = %q; want ok with detail", check.State, check.Detail)
	}

	// A fresh redirected config dir has no forgectl subdirectory yet — the
	// auto log path's parent doesn't exist. checkLogPath must never create
	// it (a health check has no side effect of its own; config.OpenAppendFile
	// creates it on demand at the first real log write) — StateWarn, not
	// StateFail, since it's created automatically the next time forgectl logs.
	check = checkLogPath(Deps{Cfg: config.Config{}})
	if check.State != StateWarn {
		t.Errorf("auto log path, dir absent: state = %q, detail = %q; want warn", check.State, check.Detail)
	}

	// Once the directory exists (forgectl has logged before, or the operator
	// created it), the same auto path resolves to StateOK.
	autoPath := config.ResolvedLogPath("")
	if err := os.MkdirAll(filepath.Dir(autoPath), 0o700); err != nil {
		t.Fatal(err)
	}
	check = checkLogPath(Deps{Cfg: config.Config{}})
	if check.State != StateOK {
		t.Errorf("auto log path, dir present: state = %q, detail = %q; want ok", check.State, check.Detail)
	}
}

func TestCheckBinary(t *testing.T) {
	d := Deps{LookPath: fakeLookPath("rg")}

	if check := checkBinary(d, "rg", "install rg"); check.State != StateOK {
		t.Errorf("rg present: state = %q, want ok", check.State)
	}
	if check := checkBinary(d, "ghostty", "install ghostty"); check.State != StateWarn || check.Hint != "install ghostty" {
		t.Errorf("ghostty absent: state = %q, hint = %q; want warn with the given hint", check.State, check.Hint)
	}
}

func TestCheckGh(t *testing.T) {
	// gh missing entirely.
	d := Deps{LookPath: fakeLookPath()}
	if check := checkGh(context.Background(), d); check.State != StateFail {
		t.Errorf("gh absent: state = %q, want fail", check.State)
	}

	// gh present but not authenticated.
	fr := &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) {
		return "", &exec.CommandError{Name: "gh", Stderr: "not logged in", Err: errors.New("exit status 1")}
	}}
	d = Deps{LookPath: fakeLookPath("gh"), Runner: fr}
	if check := checkGh(context.Background(), d); check.State != StateFail || check.Hint == "" {
		t.Errorf("gh unauthenticated: state = %q, hint = %q; want fail with a hint", check.State, check.Hint)
	}

	// gh's stderr is host-chosen text: the Detail says gh failed without
	// repeating it (#658).
	fr = &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) {
		return "", &exec.CommandError{Name: "gh", Stderr: "STDERRMARKER\x1b[2J", Err: errors.New("exit status 1")}
	}}
	d = Deps{LookPath: fakeLookPath("gh"), Runner: fr}
	if check := checkGh(context.Background(), d); strings.Contains(check.Detail, "STDERRMARKER") || !strings.Contains(check.Detail, "gh auth status failed") {
		t.Errorf("gh failure detail = %q, want the categorical failure without gh's stderr", check.Detail)
	}

	// gh present and authenticated.
	fr = &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) { return "Logged in", nil }}
	d = Deps{LookPath: fakeLookPath("gh"), Runner: fr}
	if check := checkGh(context.Background(), d); check.State != StateOK {
		t.Errorf("gh authenticated: state = %q, want ok", check.State)
	}
}

// TestCheckGh_PinnedToConfiguredHost is the #413 regression for doctor: the
// auth question is host-scoped, so it must name the configured host with
// --hostname AND pin GH_HOST through githubauth — an ambient GH_HOST must not
// answer it for a host nobody configured.
func TestCheckGh_PinnedToConfiguredHost(t *testing.T) {
	t.Setenv("GH_HOST", "ambient.example.test")
	for _, tc := range []struct{ configured, want string }{
		{"", "github.com"},
		{"GHE.Example.test", "ghe.example.test"},
	} {
		fr := &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) { return "Logged in", nil }}
		d := Deps{LookPath: fakeLookPath("gh"), Runner: fr}
		d.Cfg.Github.Host = tc.configured
		check := checkGh(context.Background(), d)
		if check.State != StateOK {
			t.Fatalf("configured %q: state = %q, want ok", tc.configured, check.State)
		}
		call := fr.Last()
		if got := strings.Join(call.Args, " "); got != "auth status --hostname "+tc.want {
			t.Errorf("configured %q: argv = %q, want auth status --hostname %s", tc.configured, got, tc.want)
		}
		if got := call.Env["GH_HOST"]; got != tc.want {
			t.Errorf("configured %q: GH_HOST = %q, want %q", tc.configured, got, tc.want)
		}
		if !strings.Contains(check.Detail, tc.want) {
			t.Errorf("configured %q: detail = %q, want it to name %s", tc.configured, check.Detail, tc.want)
		}
	}
}

// TestCheckGh_InvalidConfiguredHostIsCategorical: a [github] host that fails
// validation fails the check without running gh and without rendering the
// rejected value.
func TestCheckGh_InvalidConfiguredHostIsCategorical(t *testing.T) {
	fr := &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) { return "Logged in", nil }}
	d := Deps{LookPath: fakeLookPath("gh"), Runner: fr}
	d.Cfg.Github.Host = "evil.test/\x1b[2J"
	check := checkGh(context.Background(), d)
	if check.State != StateFail {
		t.Fatalf("state = %q, want fail", check.State)
	}
	if len(fr.Calls) != 0 {
		t.Fatalf("gh ran %v under an invalid host", fr.Calls)
	}
	if strings.Contains(check.Detail+check.Hint, "evil.test") {
		t.Fatalf("check echoes the rejected host: %+v", check)
	}
}

func TestCheckMdroll(t *testing.T) {
	// Absent is StateSkip, not StateWarn or StateFail: `docs read` falls back
	// to the HTML reader, so a machine without mdroll is not unhealthy.
	check := checkMdroll(Deps{LookPath: fakeLookPath()})
	if check.State != StateSkip {
		t.Errorf("mdroll absent: state = %q, want skip", check.State)
	}
	if check.Hint == "" {
		t.Error("mdroll absent: hint is empty, want where to get it")
	}

	// Found only through a relative PATH entry: docs read refuses to run it,
	// so the row says that rather than OK or "not found".
	relative := func(string) (string, error) { return "mdroll", osexec.ErrDot }
	check = checkMdroll(Deps{LookPath: relative})
	if check.State != StateSkip || !strings.Contains(check.Detail, "relative PATH entry") {
		t.Errorf("mdroll via relative PATH: state = %q, detail = %q; want skip naming the relative entry", check.State, check.Detail)
	}

	check = checkMdroll(Deps{LookPath: fakeLookPath("mdroll")})
	if check.State != StateOK || check.Detail != "/usr/bin/mdroll" {
		t.Errorf("mdroll present: state = %q, detail = %q; want ok with the resolved path", check.State, check.Detail)
	}
}

func TestCheckNotifications(t *testing.T) {
	// No terminal-notifier: a warn whose hint installs it, since a click on
	// an osascript banner opens Script Editor.
	check := checkNotifications(Deps{GOOS: "darwin", LookPath: fakeLookPath()})
	if check.State != StateWarn || !strings.Contains(check.Detail, "Script Editor") || !strings.Contains(check.Hint, "brew install terminal-notifier") {
		t.Errorf("osascript only: %+v, want warn naming Script Editor and the install", check)
	}

	check = checkNotifications(Deps{GOOS: "darwin", LookPath: fakeLookPath("terminal-notifier")})
	if check.State != StateOK || !strings.Contains(check.Detail, "/usr/bin/terminal-notifier") {
		t.Errorf("terminal-notifier present: %+v, want ok with its path", check)
	}

	check = checkNotifications(Deps{GOOS: "linux", LookPath: fakeLookPath("terminal-notifier")})
	if check.State != StateSkip {
		t.Errorf("off macOS: state = %q, want skip", check.State)
	}
}

func TestCheckSops(t *testing.T) {
	// Absent is StateSkip, not StateFail: sops is needed only for
	// `env set --sops`, and a machine that never writes an encrypted secret
	// is not unhealthy for lacking it. StateFail would make `doctor` exit
	// non-zero on every machine that does not use the feature.
	d := Deps{LookPath: fakeLookPath()}
	check := checkSops(context.Background(), d)
	if check.State != StateSkip {
		t.Errorf("sops absent: state = %q, want skip", check.State)
	}
	if check.Hint == "" {
		t.Error("sops absent: hint is empty, want the install command")
	}

	// Present but unrunnable.
	fr := &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) {
		return "", &exec.CommandError{Name: "sops", Stderr: "bad binary", Err: errors.New("exit status 1")}
	}}
	d = Deps{LookPath: fakeLookPath("sops"), Runner: fr}
	if check := checkSops(context.Background(), d); check.State != StateFail || check.Hint == "" {
		t.Errorf("sops unrunnable: state = %q, hint = %q; want fail with a hint", check.State, check.Hint)
	}

	// Present and runnable: the Detail must carry the VERSION, not merely
	// "found". The behaviour `env set --sops` is built on is version-specific
	// and measured rather than documented — the editor re-invocation loop, the
	// exit status for an unchanged file, the absent trailing newline from
	// --extract — so the version is the one fact a later debugging session
	// needs from this line.
	fr = &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) {
		return "sops 3.13.3 (latest)", nil
	}}
	d = Deps{LookPath: fakeLookPath("sops"), Runner: fr}
	check = checkSops(context.Background(), d)
	if check.State != StateOK {
		t.Errorf("sops present: state = %q, want ok", check.State)
	}
	if !strings.Contains(check.Detail, "3.13.3") {
		t.Errorf("detail = %q, want it to carry the version", check.Detail)
	}

	// A multi-line answer is trimmed to its first line: `sops --version` can
	// append an update notice, and a multi-line Detail breaks the report's
	// one-check-per-line shape.
	fr = &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) {
		return "sops 3.13.3\nA new version is available!", nil
	}}
	d = Deps{LookPath: fakeLookPath("sops"), Runner: fr}
	if check := checkSops(context.Background(), d); strings.Contains(check.Detail, "\n") {
		t.Errorf("detail = %q, want a single line", check.Detail)
	}
}

func TestFromBenchComponent(t *testing.T) {
	cases := []struct {
		in   bench.State
		want State
	}{
		{bench.StateOK, StateOK},
		{bench.StateNotConfigured, StateSkip},
		{bench.StateDegraded, StateWarn},
		{bench.StateUnavailable, StateFail},
	}
	for _, c := range cases {
		got := fromBenchComponent(bench.Component{Name: "x", State: c.in})
		if got.State != c.want {
			t.Errorf("fromBenchComponent(%s) state = %q, want %q", c.in, got.State, c.want)
		}
	}
}

func TestCheckTrustStore(t *testing.T) {
	d := Deps{TrustedStore: func() (bless.Store, error) {
		return bless.Store{}, bless.ErrTrustStoreMissing
	}}
	if check := checkTrustStore(d); check.State != StateSkip {
		t.Errorf("missing trust store: state = %q, want skip (opt-in infra, not a failure)", check.State)
	}

	d = Deps{TrustedStore: func() (bless.Store, error) {
		return bless.Store{Keys: []bless.TrustedKey{{KeyID: "abc"}}}, nil
	}}
	if check := checkTrustStore(d); check.State != StateOK {
		t.Errorf("present trust store: state = %q, want ok", check.State)
	}
}

// TestCheckTrustStore_InvalidOrTamperedStoreFails pins the security-critical
// distinction ErrTrustStoreMissing's own doc comment calls out: "I never
// enrolled a key" (StateSkip — a valid, unconfigured install) must never
// read the same as "my trust store failed to verify" or "my anchor is
// missing/not root-owned" (StateFail — the exact conditions this check
// exists to catch). Before this test existed, checkTrustStore collapsed
// every TrustedStore error into StateSkip, so a tampered store or a
// world-writable anchor silently reported "-" and left Report.Healthy()
// true — the check answered the question wrongly rather than not answering
// it. ErrTrustStoreMissing wraps ErrTrustStoreInvalid (bless/verify.go), so
// the ordering in checkTrustStore matters: missing must be tested first, or
// errors.Is(err, ErrTrustStoreInvalid) would match the missing case too and
// silently restore the collapsed behavior while looking fixed.
func TestCheckTrustStore_InvalidOrTamperedStoreFails(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"invalid/tampered store", bless.ErrTrustStoreInvalid},
		{"wrapped invalid store", fmt.Errorf("trust store signed by X, not the anchor: %w", bless.ErrTrustStoreInvalid)},
		{"missing or unowned anchor", bless.ErrNoAnchor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Deps{TrustedStore: func() (bless.Store, error) { return bless.Store{}, c.err }}
			check := checkTrustStore(d)
			if check.State != StateFail {
				t.Errorf("state = %q, want fail — a tampered/invalid trust store must never read as skip", check.State)
			}
			if check.Hint == "" {
				t.Error("Fail check has no remediation hint")
			}
		})
	}
}

// TestCheckTrustStore_NoAnchorNoStoreSkips covers forgectl#635: a machine that
// never set up blessed workflows has neither anchor nor store, and doctor must
// not exit 1 for it. Every other anchor failure stays a fail.
func TestCheckTrustStore_NoAnchorNoStoreSkips(t *testing.T) {
	dir := t.TempDir()
	absentStore := func() (string, error) { return filepath.Join(dir, "trust.toml"), nil }
	presentPath := filepath.Join(dir, "present.toml")
	if err := os.WriteFile(presentPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	notInstalled := fmt.Errorf("%w: %w", bless.ErrNoAnchor, &fs.PathError{Op: "lstat", Path: "/etc/forgectl/anchor", Err: fs.ErrNotExist})
	unsafe := fmt.Errorf("%w: anchor is owned by uid 501, want 0 (root)", bless.ErrNoAnchor)

	cases := []struct {
		name      string
		err       error
		storePath func() (string, error)
		want      State
	}{
		{"no anchor, no store: never set up", notInstalled, absentStore, StateSkip},
		{"no anchor, store exists: broken", notInstalled, func() (string, error) { return presentPath, nil }, StateFail},
		{"anchor present but unsafe", unsafe, absentStore, StateFail},
		{"no anchor, store path unresolvable", notInstalled, func() (string, error) { return "", errors.New("no HOME") }, StateFail},
		{"no anchor, store seam absent", notInstalled, nil, StateFail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Deps{
				TrustedStore:   func() (bless.Store, error) { return bless.Store{}, c.err },
				TrustStorePath: c.storePath,
			}
			check := checkTrustStore(d)
			if check.State != c.want {
				t.Errorf("state = %q, want %q (detail %q)", check.State, c.want, check.Detail)
			}
			if check.Hint == "" {
				t.Error("check has no hint")
			}
		})
	}
}

func TestCheckForgectlVersion(t *testing.T) {
	orig := meta.Version
	t.Cleanup(func() { meta.Version = orig })

	meta.Version = "dev"
	if check := checkForgectlVersion(context.Background(), Deps{}); check.State != StateSkip {
		t.Errorf("source build: state = %q, want skip", check.State)
	}

	meta.Version = "1.0.0"
	d := Deps{LookPath: fakeLookPath()}
	if check := checkForgectlVersion(context.Background(), d); check.State != StateWarn {
		t.Errorf("brew absent: state = %q, want warn", check.State)
	}

	fr := &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) { return "", nil }}
	d = Deps{LookPath: fakeLookPath("brew"), Runner: fr}
	if check := checkForgectlVersion(context.Background(), d); check.State != StateOK {
		t.Errorf("up to date: state = %q, want ok", check.State)
	}

	fr = &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) {
		return "cameronsjo/tap/forgectl (0.9.0) < 0.10.0", nil
	}}
	d = Deps{LookPath: fakeLookPath("brew"), Runner: fr}
	if check := checkForgectlVersion(context.Background(), d); check.State != StateWarn || check.Hint == "" {
		t.Errorf("outdated: state = %q, hint = %q; want warn with a hint", check.State, check.Hint)
	}
}

// TestRun_AggregatesAllChecksAndFailsOnAnyFailure exercises Run end to end
// with every seam faked, pinning that a single failing check (gh, here)
// makes Report.Healthy() false even though every other check passes.
func TestRun_AggregatesAllChecksAndFailsOnAnyFailure(t *testing.T) {
	redirectConfigDir(t)
	// FORGECTL_CLAUDE_BIN outranks [launch.defaults].binary_path (see
	// launch.ClaudePath's precedence order) — clear it, same as
	// TestCheckClaude, so an operator's ambient override can't change
	// whether the claude check passes here. The test only asserts on gh's
	// own state, but leaving claude's outcome to whatever happens to be on
	// PATH is exactly the class of defect this comment now guards against
	// (a test that would read as broken on a machine without claude
	// installed, purely by coincidence rather than by construction).
	t.Setenv("FORGECTL_CLAUDE_BIN", "")
	meta.Version = "dev" // skip the brew/version check — not under test here

	fakeClaude := t.TempDir() + "/claude"
	if err := os.WriteFile(fakeClaude, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	d := Deps{
		Cfg:      config.Config{Launch: config.LaunchConfig{Defaults: config.LaunchDefaults{BinaryPath: fakeClaude}}},
		Runner:   &exec.FakeRunner{},
		LookPath: fakeLookPath("ghostty"), // gh deliberately absent
		TrustedStore: func() (bless.Store, error) {
			return bless.Store{}, bless.ErrTrustStoreMissing
		},
		Prober: fakeProber(200),
	}

	report := Run(context.Background(), d)
	if len(report.Checks) == 0 {
		t.Fatal("Run() returned no checks")
	}
	if report.Healthy() {
		t.Error("Healthy() = true with gh missing, want false")
	}

	var sawGh bool
	for _, c := range report.Checks {
		if c.Name == "gh" {
			sawGh = true
			if c.State != StateFail {
				t.Errorf("gh check state = %q, want fail", c.State)
			}
		}
	}
	if !sawGh {
		t.Error("Run() report has no gh check")
	}
}

// resumeFixture builds a throwaway ~/.claude plus a forgectl store and returns
// Deps wired to it, so the resume check never reads the developer's real tree.
func resumeFixture(t *testing.T) (resume.Paths, Deps) {
	t.Helper()
	root := t.TempDir()
	p := resume.Paths{
		ClaudeHome: filepath.Join(root, ".claude"),
		StoreDir:   filepath.Join(root, "store"),
	}
	for _, d := range []string{
		filepath.Join(p.ClaudeHome, "tasks"),
		filepath.Join(p.ClaudeHome, "sessions"),
		p.StoreDir,
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	return p, Deps{ResumePaths: func() (resume.Paths, error) { return p, nil }}
}

// mkTaskDir creates one ~/.claude/tasks/<name>/ holding a single task body.
func mkTaskDir(t *testing.T, p resume.Paths, name string) {
	t.Helper()
	dir := filepath.Join(p.ClaudeHome, "tasks", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1.json"), []byte(`{"id":"1","subject":"x"}`), 0o600); err != nil {
		t.Fatalf("write task: %v", err)
	}
}

// TestCheckResumeTasks covers the check `forgectl resume`'s own plan calls the
// tripwire for its one version coupling with Claude Code. DriftCheck is tested
// in isolation over in internal/resume; this pins the doctor WIRING — that each
// condition maps to the state an operator acts on.
func TestCheckResumeTasks(t *testing.T) {
	t.Run("no paths configured skips", func(t *testing.T) {
		if got := checkResumeTasks(Deps{}); got.State != StateSkip {
			t.Errorf("state = %q, want skip when ResumePaths is nil", got.State)
		}
	})

	t.Run("a paths error skips rather than failing", func(t *testing.T) {
		d := Deps{ResumePaths: func() (resume.Paths, error) {
			return resume.Paths{}, errors.New("no home directory")
		}}
		if got := checkResumeTasks(d); got.State != StateSkip {
			t.Errorf("state = %q, want skip — an unresolvable home is not a broken install", got.State)
		}
	})

	t.Run("empty tree skips", func(t *testing.T) {
		_, d := resumeFixture(t)
		got := checkResumeTasks(d)
		if got.State != StateSkip {
			t.Errorf("state = %q (%s), want skip on a tree with no task dirs", got.State, got.Detail)
		}
	})

	t.Run("per-session dialect present is ok", func(t *testing.T) {
		p, d := resumeFixture(t)
		mkTaskDir(t, p, "11111111-2222-3333-4444-555555555555")
		got := checkResumeTasks(d)
		if got.State != StateOK {
			t.Errorf("state = %q (%s), want ok", got.State, got.Detail)
		}
	})

	t.Run("only team dialect warns", func(t *testing.T) {
		p, d := resumeFixture(t)
		mkTaskDir(t, p, "session-abcd1234")
		got := checkResumeTasks(d)
		if got.State != StateWarn {
			t.Fatalf("state = %q (%s), want warn — restore would write where nothing reads", got.State, got.Detail)
		}
		if got.Hint == "" {
			t.Error("drift warning carries no hint; the operator needs the next action")
		}
	})

	// The capture-wiring branch is the one that actually costs data: an
	// unwired Stop hook is otherwise undetectable, because snapshot always
	// exits 0 and a missing capture looks exactly like a successful one until
	// a session exits and its tasks are gone.
	t.Run("live sessions with an empty store warns about capture", func(t *testing.T) {
		p, d := resumeFixture(t)
		mkTaskDir(t, p, "11111111-2222-3333-4444-555555555555")
		writeLiveRegistry(t, p, os.Getpid())

		got := checkResumeTasks(d)
		if got.State != StateWarn {
			t.Fatalf("state = %q (%s), want warn — a live session with no snapshot means capture is not wired", got.State, got.Detail)
		}
		if !strings.Contains(got.Detail, "no snapshots stored") {
			t.Errorf("detail = %q, want it to name the empty store", got.Detail)
		}
	})

	t.Run("live sessions with a populated store is ok", func(t *testing.T) {
		p, d := resumeFixture(t)
		mkTaskDir(t, p, "11111111-2222-3333-4444-555555555555")
		writeLiveRegistry(t, p, os.Getpid())
		if err := resume.Save(p.StoreDir, &resume.Record{ID: "11111111-2222-3333-4444-555555555555"}); err != nil {
			t.Fatalf("seed store: %v", err)
		}
		if got := checkResumeTasks(d); got.State != StateOK {
			t.Errorf("state = %q (%s), want ok once capture has produced a record", got.State, got.Detail)
		}
	})
}

// writeLiveRegistry plants a registry file for a pid that is genuinely running
// (the test process itself), so the liveness probe reports it live without any
// stubbing.
func writeLiveRegistry(t *testing.T, p resume.Paths, pid int) {
	t.Helper()
	body := fmt.Sprintf(`{"pid":%d,"sessionId":"11111111-2222-3333-4444-555555555555","cwd":"/tmp","version":"2.1.220"}`, pid)
	path := filepath.Join(p.ClaudeHome, "sessions", fmt.Sprintf("%d.json", pid))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write registry: %v", err)
	}
}

// TestDetailsNeverRenderToolOrDiskText is the #716 sweep: every Detail built
// from a subprocess, a server or a file on disk is a fixed categorical string
// (plus, for the two version lines, a version-shaped token parsed out of the
// output), never the raw text. MARKER stands for anything the tool, the tap's
// server or a planted file could choose.
func TestDetailsNeverRenderToolOrDiskText(t *testing.T) {
	const marker = "MARKER\x1b[2J"
	failing := func(name string) *exec.FakeRunner {
		return &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) {
			return "", &exec.CommandError{Name: name, Args: []string{"https://tok@evil.test/" + marker}, Stderr: marker, Err: errors.New("exit status 1")}
		}}
	}
	printing := func(out string) *exec.FakeRunner {
		return &exec.FakeRunner{RunFunc: func(_ string, _ []string) (string, error) { return out, nil }}
	}
	orig := meta.Version
	t.Cleanup(func() { meta.Version = orig })
	meta.Version = "1.0.0"

	cases := []struct {
		name  string
		check func() Check
		want  string
	}{
		{"sops unrunnable", func() Check {
			return checkSops(context.Background(), Deps{LookPath: fakeLookPath("sops"), Runner: failing("sops")})
		}, "sops --version failed"},
		{"sops version line with trailing tool text", func() Check {
			return checkSops(context.Background(), Deps{LookPath: fakeLookPath("sops"), Runner: printing("sops 3.13.3 (latest) " + marker)})
		}, "sops 3.13.3"},
		{"sops output with no version", func() Check {
			return checkSops(context.Background(), Deps{LookPath: fakeLookPath("sops"), Runner: printing(marker)})
		}, "sops present; version not recognized"},
		{"brew outdated failed", func() Check {
			return checkForgectlVersion(context.Background(), Deps{LookPath: fakeLookPath("brew"), Runner: failing("brew")})
		}, "brew outdated failed"},
		{"brew outdated verbose line", func() Check {
			return checkForgectlVersion(context.Background(), Deps{LookPath: fakeLookPath("brew"), Runner: printing("cameronsjo/tap/forgectl (0.9.0) != 0.10.0 " + marker)})
		}, "forgectl 0.9.0 installed, 0.10.0 available"},
		{"brew outdated terse line", func() Check {
			return checkForgectlVersion(context.Background(), Deps{LookPath: fakeLookPath("brew"), Runner: printing("forgectl" + marker)})
		}, "a newer forgectl is available"},
		{"trust store fails to verify", func() Check {
			err := fmt.Errorf("%w: trust store signed by %s, not the anchor", bless.ErrTrustStoreInvalid, marker)
			return checkTrustStore(Deps{TrustedStore: func() (bless.Store, error) { return bless.Store{}, err }})
		}, "trust store failed to verify under the anchor"},
		{"trust anchor unsafe", func() Check {
			err := fmt.Errorf("%w: parse anchor /etc/%s: bad", bless.ErrNoAnchor, marker)
			return checkTrustStore(Deps{TrustedStore: func() (bless.Store, error) { return bless.Store{}, err }})
		}, "trust anchor is missing or not root-owned"},
		{"trust store unreadable", func() Check {
			err := errors.New("read " + marker)
			return checkTrustStore(Deps{TrustedStore: func() (bless.Store, error) { return bless.Store{}, err }})
		}, "trust store could not be read or verified"},
		{"trust store missing", func() Check {
			err := fmt.Errorf("%w: /home/%s/trust.toml", bless.ErrTrustStoreMissing, marker)
			return checkTrustStore(Deps{TrustedStore: func() (bless.Store, error) { return bless.Store{}, err }})
		}, "trust store not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.check()
			if got.Detail != c.want {
				t.Errorf("detail = %q, want %q", got.Detail, c.want)
			}
			if strings.Contains(got.Detail+got.Hint, "MARKER") || strings.Contains(got.Detail+got.Hint, "tok@") {
				t.Errorf("check renders tool or disk text: %+v", got)
			}
		})
	}
}

// TestCheckClaude_DetailOmitsConfiguredPath: the resolution error renders the
// configured path and a wrapped filesystem error; the Detail says only that
// claude is not usable (#716).
func TestCheckClaude_DetailOmitsConfiguredPath(t *testing.T) {
	redirectConfigDir(t)
	t.Setenv("FORGECTL_CLAUDE_BIN", "")
	d := Deps{Cfg: config.Config{Launch: config.LaunchConfig{Defaults: config.LaunchDefaults{BinaryPath: t.TempDir() + "/MARKER-claude"}}}}
	check := checkClaude(d)
	if check.State != StateFail {
		t.Fatalf("state = %q, want fail", check.State)
	}
	if check.Detail != "claude binary not found or not usable" {
		t.Errorf("detail = %q, want the categorical message", check.Detail)
	}
}

// TestCheckResumeTasks_DirNameIsBounded: the drifted task directory name is
// disk text; it is quoted and capped, never rendered whole (#716).
func TestCheckResumeTasks_DirNameIsBounded(t *testing.T) {
	home := t.TempDir()
	long := "team-" + strings.Repeat("x", 200)
	if err := os.MkdirAll(filepath.Join(home, "tasks", long), 0o750); err != nil {
		t.Fatal(err)
	}
	d := Deps{ResumePaths: func() (resume.Paths, error) {
		return resume.Paths{ClaudeHome: home, StoreDir: filepath.Join(home, "store")}, nil
	}}
	check := checkResumeTasks(d)
	if check.State != StateWarn {
		t.Fatalf("state = %q (detail %q), want warn for a drifted dialect", check.State, check.Detail)
	}
	if strings.Contains(check.Detail, strings.Repeat("x", 81)) {
		t.Errorf("detail renders the whole %d-rune directory name: %q", len(long), check.Detail)
	}
	if !strings.Contains(check.Detail, "…") {
		t.Errorf("detail = %q, want the capped name's ellipsis", check.Detail)
	}
}

// TestCheckGitleaks pins the gitleaks row's states, which share
// gitleaks.Resolve with `audit secrets`: absent and relative-PATH are
// skipped (gitleaks is optional), too old and inside the projects root warn,
// and a usable one is OK with its version.
//
// Mutations that turn it red: report absent as warn; report too old as OK;
// drop the ProjectsRoot wiring (the under-root row then reads OK).
func TestCheckGitleaks(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "bin", "gitleaks")
	outside := filepath.Join(t.TempDir(), "gitleaks")
	for _, p := range []string{inside, outside} {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := func(p string, err error) func(string) (string, error) {
		return func(string) (string, error) { return p, err }
	}
	version := func(v string) *exec.FakeRunner {
		return &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return v, nil }}
	}
	cases := []struct {
		name   string
		look   func(string) (string, error)
		run    *exec.FakeRunner
		state  State
		detail string
	}{
		{"absent", at("", errors.New("not found")), version(""), StateSkip, "not found on PATH"},
		{"relative", at("", osexec.ErrDot), version(""), StateSkip, "relative PATH entry"},
		{"under root", at(inside, nil), version("8.30.1"), StateWarn, "inside the projects root"},
		{"too old", at(outside, nil), version("8.18.4"), StateWarn, "gitleaks 8.18.4 is older than 8.19.0"},
		{"unreadable version", at(outside, nil), version("dev"), StateWarn, "no recognizable version"},
		{"ok", at(outside, nil), version("8.30.1"), StateOK, "gitleaks 8.30.1"},
	}
	for _, c := range cases {
		d := Deps{LookPath: c.look, Runner: c.run, ProjectsRoot: func() (string, error) { return root, nil }}
		check := checkGitleaks(context.Background(), d)
		if check.Name != "gitleaks" || check.State != c.state || !strings.Contains(check.Detail, c.detail) {
			t.Errorf("%s: %+v, want state %s with detail containing %q", c.name, check, c.state, c.detail)
		}
		if check.State == StateWarn && check.Hint == "" {
			t.Errorf("%s: a warn row must carry a hint: %+v", c.name, check)
		}
	}
}

func TestCheckIdentity(t *testing.T) {
	ctx := context.Background()
	if c := checkIdentity(ctx, Deps{}); c.State != StateSkip {
		t.Fatalf("no table: %+v", c)
	}
	cfg, err := config.DecodeStrict([]byte("[surface.identity]\napp_id = 1\ninstallation_id = 2\nbot_login = \"w[bot]\"\nbot_user_id = 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	probe := func(err error) func(context.Context, config.IdentitySettings) error {
		return func(context.Context, config.IdentitySettings) error { return err }
	}
	for name, c := range map[string]struct {
		err   error
		state State
		hint  string
	}{
		"ok":         {nil, StateOK, ""},
		"no key":     {githubapp.ErrKeyNotFound, StateFail, "forgectl-worker-app"},
		"offline":    {fmt.Errorf("%w: %w", githubapp.ErrInstallation, githubapp.ErrUnreachable), StateWarn, "network"},
		"5xx":        {fmt.Errorf("%w: %w", githubapp.ErrInstallation, &githubapp.StatusError{Code: 502}), StateWarn, "network"},
		"bad sig":    {fmt.Errorf("%w: %w", githubapp.ErrInstallation, &githubapp.StatusError{Code: 401}), StateFail, "clock"},
		"no install": {fmt.Errorf("%w: %w", githubapp.ErrInstallation, &githubapp.StatusError{Code: 404}), StateFail, "installation_id"},
		"wrong bot":  {fmt.Errorf("%w: x", githubapp.ErrIdentityMismatch), StateFail, "bot_user_id"},
	} {
		got := checkIdentity(ctx, Deps{Cfg: cfg, IdentityProbe: probe(c.err)})
		if got.State != c.state || !strings.Contains(got.Hint, c.hint) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// The default probe reads the key through the runner; a failed read is a
	// key failure, not a GitHub call.
	runner := &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return "", errors.New("exit 44") }}
	if got := checkIdentity(ctx, Deps{Cfg: cfg, Runner: runner}); got.State != StateFail || !strings.Contains(got.Hint, "keychain") {
		t.Fatalf("default probe, no key: %+v", got)
	}
	bad, _ := config.DecodeStrict([]byte("[surface.identity]\napp_id = 1\n"))
	if c := checkIdentity(ctx, Deps{Cfg: bad}); c.State != StateFail || !strings.Contains(c.Detail, "installation_id") {
		t.Fatalf("bad table: %+v", c)
	}
	broken := config.LoadPath(writeTempConfig(t, "[surface.identity\napp_id = "))
	if c := checkIdentity(ctx, Deps{Cfg: broken}); c.State != StateFail || !strings.Contains(c.Detail, "did not load") {
		t.Fatalf("unparsable config: %+v", c)
	}
}

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckSchedule_ConfigOthersCanWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[[schedule.job]]\nname = \"a\"\ncommand = [\"x\"]\nevery = \"1h\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // G302: the test needs a loose mode to prove it is reported
		t.Fatal(err)
	}
	check := checkSchedule(t.Context(), Deps{Cfg: config.LoadPath(path)})
	if check.State != StateFail || !strings.Contains(check.Detail, "writable by group or other") {
		t.Errorf("%+v, want fail naming the mode", check)
	}
}

func TestCheckSchedule_NeverSeenJob(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	path, err := config.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	agent := schedule.Agent{GOOS: "linux", Runner: &exec.FakeRunner{}, Home: home, ConfigHome: home, Store: schedule.Store{Dir: filepath.Join(home, "schedule")}}
	timer := agent.Status(t.Context()).Path
	hourAgo := time.Now().Add(-time.Hour)
	for file, body := range map[string]string{path: "[[schedule.job]]\nname = \"a\"\ncommand = [\"x\"]\nevery = \"1h\"\n", timer: ""} {
		if err := schedule.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, hourAgo, hourAgo); err != nil {
			t.Fatal(err)
		}
	}
	d := Deps{Cfg: config.LoadPath(path), ScheduleAgent: func(exec.Runner) (schedule.Agent, error) { return agent, nil }}
	if check := checkSchedule(t.Context(), d); check.State != StateWarn || !strings.Contains(check.Detail, "never seen by the agent: a") {
		t.Errorf("%+v, want a warning naming the job", check)
	}
	if err := os.Chtimes(path, time.Time{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if check := checkSchedule(t.Context(), d); check.State != StateOK {
		t.Errorf("just declared: %+v, want ok", check)
	}
}

// Where no agent can be installed, the row must still find a job no tick runs,
// and must not name `schedule install`, which refuses there.
func TestCheckSchedule_NoAgentSupport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	path, err := config.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := schedule.WriteFile(path, []byte("[[schedule.job]]\nname = \"a\"\ncommand = [\"x\"]\nevery = \"1h\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := schedule.Agent{GOOS: "freebsd", Runner: &exec.FakeRunner{}, Home: home, ConfigHome: home, Store: schedule.Store{Dir: filepath.Join(home, "schedule")}}
	d := Deps{Cfg: config.LoadPath(path), ScheduleAgent: func(exec.Runner) (schedule.Agent, error) { return agent, nil }}
	state := func(firstSeen time.Time) {
		t.Helper()
		data := `{"a":{"schedule":"every 1h","first_seen":"` + firstSeen.UTC().Format(time.RFC3339) + `"}}`
		if err := schedule.WriteFile(filepath.Join(agent.Store.Dir, "state.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := func(what string, state State, detail string) {
		t.Helper()
		c := checkSchedule(t.Context(), d)
		if c.State != state || !strings.Contains(c.Detail, detail) || strings.Contains(c.Detail+c.Hint, "schedule install") || !strings.Contains(c.Detail+c.Hint, "forgectl schedule tick") {
			t.Errorf("%s: %+v, want %v with %q, and schedule tick named", what, c, state, detail)
		}
	}
	want("just declared", StateOK, "1 job(s)")
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}
	want("never ticked", StateWarn, "never seen by a tick: a")
	state(time.Now())
	want("ticked", StateOK, "1 job(s)")
	state(time.Now().Add(-3 * time.Hour))
	want("overdue", StateWarn, "overdue: a")
}

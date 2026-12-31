package launch

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// mycli is a declared harness used to exercise [launch.harnesses.<name>].
func agy() config.LaunchHarness {
	return config.LaunchHarness{
		Bin:                    "/stub/mycli",
		DefaultArgs:            []string{"--sandbox"},
		PassthroughSubcommands: []string{"mcp", "update"},
		PrintFlags:             []string{"-p", "--print"},
		ModelArgs:              []string{"--model", "{value}"},
		EffortArgs:             []string{"--effort={value}"},
		AddDirArgs:             []string{"--add-dir", "{value}"},
		PermissionModes: map[string][]string{
			"plan":              {"--mode", "plan"},
			"acceptEdits":       {"--mode", "accept-edits"},
			"bypassPermissions": {"--dangerously-skip-permissions"},
		},
	}
}

func agyConfig(d config.LaunchDefaults, h config.LaunchHarness) config.LaunchConfig {
	d.Harness = "mycli"
	return config.LaunchConfig{Defaults: d, Harnesses: map[string]config.LaunchHarness{"mycli": h}}
}

func buildAgy(t *testing.T, lc config.LaunchConfig, edit func(*InvocationRequest)) (BuiltInvocation, error) {
	t.Helper()
	req := InvocationRequest{
		Config: lc, CWD: projectDir(t), StdoutTerminal: true,
		Resolve: fixedResolver(ResolvedBinary{Path: "/stub/mycli", Source: BinaryHarnessConfig}),
	}
	if edit != nil {
		edit(&req)
	}
	return BuildInvocation(req)
}

func TestDeclaredHarness_Args(t *testing.T) {
	full := config.LaunchDefaults{Model: "m1", Effort: "high", AddDir: []string{"/a", "/b"}}
	tests := []struct {
		name     string
		defaults config.LaunchDefaults
		args     []string
		posture  Posture
		want     string
	}{
		// allow_danger is on by default and must add nothing.
		{"bare", config.LaunchDefaults{}, nil, PostureCustomSession, "--sandbox --mode plan"},
		{"full posture, operator last", full, []string{"--model", "m2", "task"}, PostureCustomSession,
			"--sandbox --add-dir /a --add-dir /b --mode plan --model m1 --effort=high --model m2 task"},
		{"mode translated", config.LaunchDefaults{PermissionMode: "acceptEdits"}, nil, PostureCustomSession, "--sandbox --mode accept-edits"},
		{"bypass is a mode", config.LaunchDefaults{PermissionMode: "bypassPermissions"}, nil, PostureCustomSession, "--sandbox --dangerously-skip-permissions"},
		// An alias that maps for Claude Code's models says nothing about this CLI's.
		{"effort not derived", config.LaunchDefaults{Model: "opus"}, nil, PostureCustomSession, "--sandbox --mode plan --model opus"},
		{"print", full, []string{"-p", "hi"}, PostureCustomPrint, "--sandbox --mode plan -p hi"},
		{"print, long form with a value", full, []string{"--json", "--print=hi"}, PostureCustomPrint, "--sandbox --mode plan --json --print=hi"},
		{"print flag after -- is a prompt", config.LaunchDefaults{}, []string{"--", "-p"}, PostureCustomSession, "--sandbox --mode plan -- -p"},
		{"subcommand", full, []string{"mcp", "list"}, PostureCustomPassthrough, "mcp list"},
		{"subcommand later is an argument", config.LaunchDefaults{}, []string{"fix", "mcp"}, PostureCustomSession, "--sandbox --mode plan fix mcp"},
		{"help beside a print flag keeps the mode", config.LaunchDefaults{}, []string{"--version", "-p", "hi"}, PostureCustomPrint, "--sandbox --mode plan --version -p hi"},
		{"version", full, []string{"--version"}, PostureCustomPassthrough, "--version"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			built, err := buildAgy(t, agyConfig(tc.defaults, agy()), func(r *InvocationRequest) { r.Args = tc.args })
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(built.Invocation.Args, " "); got != tc.want {
				t.Errorf("argv\n got %s\nwant %s", got, tc.want)
			}
			if built.Posture != tc.posture || built.Invocation.Harness != "mycli" {
				t.Errorf("posture = %q, harness = %q", built.Posture, built.Invocation.Harness)
			}
			if !slices.Contains(allPostures, built.Posture) {
				t.Errorf("allPostures does not list %q", built.Posture)
			}
		})
	}
}

// Two builds from one config must not share a backing array through the
// config's own slices.
func TestDeclaredHarness_ArgsDoNotAliasConfig(t *testing.T) {
	h := agy()
	h.PermissionModes["plan"] = append(make([]string, 0, 8), "--mode", "plan")
	h.DefaultArgs = append(make([]string, 0, 8), "--sandbox")
	lc := agyConfig(config.LaunchDefaults{}, h)
	for _, flag := range []string{"-p", "-x"} {
		first, err := buildAgy(t, lc, func(r *InvocationRequest) { r.Args = []string{flag, "one"} })
		if err != nil {
			t.Fatal(err)
		}
		want := slices.Clone(first.Invocation.Args)
		if _, err := buildAgy(t, lc, func(r *InvocationRequest) { r.Args = []string{flag, "two"} }); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(first.Invocation.Args, want) {
			t.Errorf("a second build changed the first's argv to %q", first.Invocation.Args)
		}
	}
}

func TestDeclaredHarness_Override(t *testing.T) {
	lc := agyConfig(config.LaunchDefaults{}, agy())
	lc.Defaults.Harness, lc.Defaults.Model = "claude", "opus"
	built, err := buildAgy(t, lc, func(r *InvocationRequest) { r.Harness = "mycli" })
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(built.Invocation.Args, " "); got != "--sandbox --mode plan" {
		t.Errorf("argv = %s; claude's model must not carry over", got)
	}
	lc.Defaults.Harness = "mycli"
	built, err = buildAgy(t, lc, func(r *InvocationRequest) { r.Harness = "claude" })
	if err != nil {
		t.Fatal(err)
	}
	if built.Profile.Custom != nil || built.Posture != PostureClaudeSession {
		t.Errorf("override back to claude kept the declared harness: %q", built.Posture)
	}
}

func TestDeclaredHarness_Refusals(t *testing.T) {
	auto := config.LaunchDefaults{PermissionMode: "auto"}
	bypass := config.LaunchDefaults{PermissionMode: "bypassPermissions"}
	tests := []struct {
		name     string
		defaults config.LaunchDefaults
		harness  func(*config.LaunchHarness)
		req      func(*InvocationRequest)
		want     error
	}{
		{"unmapped mode", auto, nil, nil, ErrHarnessMode},
		{"no-danger over a bypass mode", bypass, nil, func(r *InvocationRequest) { r.NoDanger = true }, ErrNoDanger},
		{"no mode table", config.LaunchDefaults{}, func(h *config.LaunchHarness) { h.PermissionModes = nil }, nil, ErrHarnessMode},
		{"no-danger over the declared bypass flag", config.LaunchDefaults{}, func(h *config.LaunchHarness) {
			h.PermissionModes["bypassPermissions"] = []string{"--mode", "yolo"}
		}, func(r *InvocationRequest) { r.NoDanger, r.Args = true, []string{"--mode", "yolo", "task"} }, ErrNoDanger},
		{"declared bypass flag in default_args", config.LaunchDefaults{}, func(h *config.LaunchHarness) {
			h.PermissionModes["bypassPermissions"] = []string{"--yolo"}
			h.DefaultArgs = []string{"-v", "--yolo"}
		}, nil, ErrHarnessTable},
		{"worker", config.LaunchDefaults{}, nil, func(r *InvocationRequest) { r.Worker = true }, ErrWorkerPosture},
		{"handoff", config.LaunchDefaults{}, nil, func(r *InvocationRequest) { r.Handoff, r.Prompt = true, "go" }, ErrHandoffPosture},
		{"claude-only override name", config.LaunchDefaults{}, nil, func(r *InvocationRequest) { r.Harness = "other" }, ErrHarnessOverride},
		{"bypass flag in default_args", config.LaunchDefaults{}, func(h *config.LaunchHarness) {
			h.DefaultArgs = []string{"--dangerously-skip-permissions"}
		}, nil, ErrHarnessTable},
		{"bypass pair in another mode", config.LaunchDefaults{}, func(h *config.LaunchHarness) {
			h.PermissionModes["plan"] = []string{"--permission-mode", "bypassPermissions"}
		}, nil, ErrHarnessTable},
		{"template with no value", config.LaunchDefaults{}, func(h *config.LaunchHarness) { h.ModelArgs = []string{"--model"} }, nil, ErrHarnessTable},
		{"separator ends option parsing", config.LaunchDefaults{}, func(h *config.LaunchHarness) { h.DefaultArgs = []string{"--"} }, nil, ErrHarnessTable},
		{"NUL", config.LaunchDefaults{}, func(h *config.LaunchHarness) { h.DefaultArgs = []string{"a\x00b"} }, nil, ErrHarnessTable},
		{"relative bin", config.LaunchDefaults{}, func(h *config.LaunchHarness) { h.Bin = "./agy" }, nil, ErrHarnessTable},
		{"unknown mode name", config.LaunchDefaults{}, func(h *config.LaunchHarness) { h.PermissionModes["yolo"] = nil }, nil, ErrHarnessTable},
		{"print flag that is a word", config.LaunchDefaults{}, func(h *config.LaunchHarness) { h.PrintFlags = []string{"print"} }, nil, ErrHarnessTable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := agy()
			if tc.harness != nil {
				tc.harness(&h)
			}
			resolved := false
			_, err := buildAgy(t, agyConfig(tc.defaults, h), func(r *InvocationRequest) {
				r.Resolve = func(string, config.LaunchDefaults) (ResolvedBinary, error) {
					resolved = true
					return ResolvedBinary{Path: "/stub/agy"}, nil
				}
				if tc.req != nil {
					tc.req(r)
				}
			})
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if resolved {
				t.Error("the binary was resolved before the refusal")
			}
		})
	}
}

func TestDeclaredHarness_Names(t *testing.T) {
	for _, name := range []string{"claude", "agy", "Agy", "", "-x", "a/b", strings.Repeat("a", 33)} {
		lc := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: name}, Harnesses: map[string]config.LaunchHarness{name: {}}}
		if name != "" { // an empty harness is the default, claude
			if _, err := buildAgy(t, lc, nil); !errors.Is(err, ErrHarnessTable) {
				t.Errorf("launch with [launch.harnesses.%q]: %v, want ErrHarnessTable", name, err)
			}
		}
		if errs := CheckHarnesses(lc); len(errs) != 1 {
			t.Errorf("CheckHarnesses(%q) = %v, want one error", name, errs)
		}
	}
	undeclared := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "mycli"}}
	if _, err := buildAgy(t, undeclared, nil); err == nil || !strings.Contains(err.Error(), "[launch.harnesses]") {
		t.Errorf("undeclared harness: %v, want a refusal naming [launch.harnesses]", err)
	}
}

// An empty list runs the harness in its own mode, so which has to say the mode
// is not passed.
func TestUnmappedFields(t *testing.T) {
	lc := agyConfig(config.LaunchDefaults{Model: "m"}, config.LaunchHarness{PermissionModes: map[string][]string{"plan": {}}})
	built, err := buildAgy(t, lc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(built.Invocation.Args) != 0 {
		t.Errorf("argv = %q, want none", built.Invocation.Args)
	}
	if got := UnmappedFields(built.Profile); !slices.Equal(got, []string{"model", "permission_mode"}) {
		t.Errorf("UnmappedFields = %v", got)
	}
	if got := UnmappedFields(Profile{Harness: "pi", Model: "m", PermissionMode: "plan"}); got != nil {
		t.Errorf("built-in harness: %v, want none", got)
	}
}

func TestResolverFor(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "mycli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // test fixture executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		h    config.LaunchHarness
		want BinarySource
	}{{config.LaunchHarness{Bin: bin}, BinaryHarnessConfig}, {config.LaunchHarness{}, BinaryPATH}} {
		lc := agyConfig(config.LaunchDefaults{}, tc.h)
		got, err := ResolverFor(lc)("mycli", lc.Defaults)
		if err != nil || got.Path != bin || got.Source != tc.want {
			t.Errorf("bin %q: %+v, %v; want source %q", tc.h.Bin, got, err, tc.want)
		}
	}
	if _, err := ResolverFor(config.LaunchConfig{})("mycli", config.LaunchDefaults{}); err == nil {
		t.Error("an undeclared harness on PATH was resolved")
	}
}

func TestResolveWorkerPosture_DeclaredHarnessRefused(t *testing.T) {
	w, err := ResolveWorkerPosture(agyConfig(config.LaunchDefaults{}, agy()), projectDir(t))
	if err != nil || w.Refused == "" {
		t.Errorf("worker = %+v, %v; want a refusal", w, err)
	}
}

// A review forces Harness to claude on a profile resolved for another harness.
func TestValidate_BuiltinHarnessIgnoresACarriedTable(t *testing.T) {
	h := agy()
	delete(h.PermissionModes, "plan")
	if err := (Profile{Harness: "claude", PermissionMode: "plan", Custom: &h}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestUsageHarness(t *testing.T) {
	for in, want := range map[string]string{"claude": "claude", "codex": "codex", "pi": "pi", "agy": "agy", "mycli": "custom"} {
		if got := UsageHarness(in); got != want {
			t.Errorf("UsageHarness(%q) = %q, want %q", in, got, want)
		}
	}
}

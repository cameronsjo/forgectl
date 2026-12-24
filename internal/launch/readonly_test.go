package launch

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

func buildReadOnly(t *testing.T, harness string, cfg config.LaunchConfig, role string) (BuiltInvocation, error) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	return BuildInvocation(InvocationRequest{
		Config:   cfg,
		CWD:      t.TempDir(),
		Harness:  harness,
		Worker:   true,
		ReadOnly: true,
		Role:     role,
		Prompt:   "Watch the issue.",
		BaseEnv:  []string{"PATH=/usr/bin"},
		Resolve: func(string, config.LaunchDefaults) (ResolvedBinary, error) {
			return ResolvedBinary{Path: "/stub/" + harness, Source: BinaryPATH}, nil
		},
	})
}

// TestReadOnlyWorkerHasNoToolThatWrites is forgectl#1438's control: whatever
// the config says, the argv names no tool but the three that read, exactly
// once, turns every MCP server off, and never carries a mode that approves
// edits.
func TestReadOnlyWorkerHasNoToolThatWrites(t *testing.T) {
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settings, []byte(`{"permissions":{"deny":["Read(./secrets/**)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	charter := filepath.Join(t.TempDir(), "charter.md")
	if err := os.WriteFile(charter, []byte("Watch."), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		cfg   config.LaunchConfig
		role  string
		tools string
		mode  string
	}{
		"built-in":             {tools: "Read,Grep,Glob", mode: "default"},
		"auto worker":          {cfg: config.LaunchConfig{Worker: config.LaunchWorker{PermissionMode: "auto"}}, tools: "Read,Grep,Glob", mode: "default"},
		"acceptEdits worker":   {cfg: config.LaunchConfig{Worker: config.LaunchWorker{PermissionMode: "acceptEdits"}}, tools: "Read,Grep,Glob", mode: "default"},
		"plan worker stays":    {cfg: config.LaunchConfig{Worker: config.LaunchWorker{PermissionMode: "plan"}}, tools: "Read,Grep,Glob", mode: "plan"},
		"tools list with Bash": {cfg: config.LaunchConfig{Worker: config.LaunchWorker{Tools: []string{"Bash", "Write", "Read", "WebFetch"}}}, tools: "Read", mode: "default"},
		"dangerous defaults": {cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{PermissionMode: "bypassPermissions", AddDir: []string{"/other"},
			Env: map[string]string{IDEAutoConnectEnv: "true"}}},
			tools: "Read,Grep,Glob", mode: "default"},
		"worker settings": {cfg: config.LaunchConfig{Worker: config.LaunchWorker{Settings: settings}}, tools: "Read,Grep,Glob", mode: "default"},
		"role": {cfg: config.LaunchConfig{Roles: map[string]config.LaunchRole{"watch": {CharterFile: charter}}}, role: "watch",
			tools: "Read,Grep,Glob", mode: "default"},
	} {
		t.Run(name, func(t *testing.T) {
			built, err := buildReadOnly(t, "claude", c.cfg, c.role)
			if err != nil {
				t.Fatalf("BuildInvocation: %v", err)
			}
			if !built.ReadOnly || !built.Worker {
				t.Fatalf("built.ReadOnly = %t, Worker = %t", built.ReadOnly, built.Worker)
			}
			flags := built.Invocation.Args[:slices.Index(built.Invocation.Args, "--")]
			count := func(flag string) (n int) {
				for _, a := range flags {
					if a == flag || strings.HasPrefix(a, flag+"=") {
						n++
					}
				}
				return n
			}
			if got, _ := toolsArg(flags); got != c.tools || count("--tools") != 1 {
				t.Errorf("--tools = %q (%d times), want %q once: %q", got, count("--tools"), c.tools, flags)
			}
			if count("--strict-mcp-config") != 1 || count("--mcp-config") != 0 {
				t.Errorf("MCP servers are not turned off: %q", flags)
			}
			if i := slices.Index(flags, "--permission-mode"); i < 0 || flags[i+1] != c.mode || count("--permission-mode") != 1 {
				t.Errorf("permission mode is not %q: %q", c.mode, flags)
			}
			for _, bad := range []string{"--add-dir", "--allowedTools", "--allowed-tools", "--allow-dangerously-skip-permissions", "--dangerously-skip-permissions"} {
				if count(bad) != 0 {
					t.Errorf("argv carries %s: %q", bad, flags)
				}
			}
			var doc struct {
				Permissions struct{ Deny []string }
			}
			if err := json.Unmarshal([]byte(settingsArg(flags)), &doc); err != nil || !slices.Contains(doc.Permissions.Deny, "mcp__*") {
				t.Errorf("--settings does not deny every MCP tool (err %v): %s", err, settingsArg(flags))
			}
			if name == "worker settings" && !slices.Contains(doc.Permissions.Deny, "Read(./secrets/**)") {
				t.Errorf("the operator's own deny rule was lost: %q", doc.Permissions.Deny)
			}
			if got := envLookup(built.Invocation.Env, IDEAutoConnectEnv); got != "false" {
				t.Errorf("%s = %q, want false", IDEAutoConnectEnv, got)
			}
			source := PostureFromReadOnly
			if c.mode == "plan" {
				source = PostureFromWorker
			}
			if want := []PostureValue{{Field: "permission_mode", Value: c.mode, Source: source}}; !slices.Equal(built.WorkerPosture, want) {
				t.Errorf("posture = %+v, want %+v", built.WorkerPosture, want)
			}
		})
	}
}

// TestReadOnlyIsRefusedWhereItCannotHold: codex, pi, a launch that is not a
// worker, and a tools list with nothing left to read with.
func TestReadOnlyIsRefusedWhereItCannotHold(t *testing.T) {
	for _, harness := range []string{"codex", "pi"} {
		if _, err := buildReadOnly(t, harness, config.LaunchConfig{}, ""); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: err = %v, want ErrReadOnly", harness, err)
		}
	}
	if _, err := buildReadOnly(t, "claude", config.LaunchConfig{Worker: config.LaunchWorker{Tools: []string{"Bash"}}}, ""); !errors.Is(err, ErrReadOnly) {
		t.Errorf("no readable tool: err = %v, want ErrReadOnly", err)
	}
	if _, err := buildReadOnly(t, "claude", config.LaunchConfig{Worker: config.LaunchWorker{PermissionMode: "bypassPermissions"}}, ""); !errors.Is(err, ErrWorkerPosture) {
		t.Errorf("bypassPermissions: err = %v, want the worker cap's refusal", err)
	}
	_, err := BuildInvocation(InvocationRequest{CWD: t.TempDir(), Harness: "claude", ReadOnly: true,
		Resolve: func(string, config.LaunchDefaults) (ResolvedBinary, error) { return ResolvedBinary{}, nil }})
	if !errors.Is(err, ErrReadOnly) {
		t.Errorf("not a worker: err = %v, want ErrReadOnly", err)
	}
}

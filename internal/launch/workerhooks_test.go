package launch

import (
	"encoding/json"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// workerSettingsOf returns the --settings value in args, or "".
func workerSettingsOf(args []string) string {
	for i := 0; i+1 < len(args) && args[i] != "--"; i++ {
		if args[i] == "--settings" {
			return args[i+1]
		}
	}
	return ""
}

// turnHookCommands decodes the hooks in a settings document: event to command.
// Each event must carry the matcher the worker's turns need.
func turnHookCommands(t *testing.T, settings string) map[string]string {
	t.Helper()
	var doc struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(settings), &doc); err != nil {
		t.Fatalf("settings do not parse: %v\n%s", err, settings)
	}
	got := map[string]string{}
	for event, groups := range doc.Hooks {
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("%s: %+v, want one hook", event, groups)
		}
		wantMatcher := ""
		if event == "Notification" {
			wantMatcher = "permission_prompt|elicitation_dialog|elicitation_url_dialog"
		}
		if got := groups[0].Matcher; got != wantMatcher {
			t.Errorf("%s matcher = %q, want %q", event, got, wantMatcher)
		}
		h := groups[0].Hooks[0]
		if h.Type != "command" || h.Timeout != TurnHookTimeoutSeconds {
			t.Errorf("%s: %+v", event, h)
		}
		got[event] = h.Command
	}
	return got
}

// TestWorkerTurnHook: a claude worker given a turn hook runs it when a prompt
// is submitted, when a turn stops or fails and when a dialog opens, in every mode, and the document stays
// one Claude Code's settings schema accepts. A launch that is not a claude
// worker, or has no hook, sets none.
func TestWorkerTurnHook(t *testing.T) {
	const hook = `'/opt/my tools/forgectl' surface event --harness claude`
	build := func(t *testing.T, harness, mode, hook string, worker bool) BuiltInvocation {
		t.Helper()
		built, err := BuildInvocation(InvocationRequest{
			Config:   config.LaunchConfig{Worker: config.LaunchWorker{PermissionMode: mode}},
			CWD:      t.TempDir(),
			Harness:  harness,
			Worker:   worker,
			TurnHook: hook,
			Resolve: func(string, config.LaunchDefaults) (ResolvedBinary, error) {
				return ResolvedBinary{Path: "/bin/x"}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return built
	}
	schema := workerSettingsSchema(t)
	for _, mode := range []string{"", "acceptEdits", "plan"} {
		settings := workerSettingsOf(build(t, "claude", mode, hook, true).Invocation.Args)
		got := turnHookCommands(t, settings)
		if len(got) != 4 || got["Stop"] != hook || got["UserPromptSubmit"] != hook || got["StopFailure"] != hook || got["Notification"] != hook {
			t.Errorf("mode %q: hooks = %q", mode, got)
		}
		var doc any
		if err := json.Unmarshal([]byte(settings), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); err != nil {
			t.Errorf("mode %q: Claude Code's schema rejects the settings: %v", mode, err)
		}
	}
	if got := turnHookCommands(t, workerSettingsOf(build(t, "claude", "", "", true).Invocation.Args)); len(got) != 0 {
		t.Errorf("no hook asked for, got %q", got)
	}
	if got := workerSettingsOf(build(t, "claude", "", hook, false).Invocation.Args); got != "" {
		t.Errorf("an interactive launch got worker settings %s", got)
	}
	for _, harness := range []string{"codex", "pi"} {
		if got := workerSettingsOf(build(t, harness, "", hook, true).Invocation.Args); got != "" {
			t.Errorf("%s got settings %s", harness, got)
		}
	}
}

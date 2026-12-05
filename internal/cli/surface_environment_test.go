package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
)

// TestSurfaceLaunchEnvironment_StripsOnlyTheClaudeChildMarker pins Cameron's
// ruling for forgectl#363: a new surface is independent, so it must not inherit
// Claude's child-session classification. Every other inherited value outside
// the CLAUDE_ prefix remains byte-for-byte and in order, including similarly
// named keys. (The CLAUDE_ prefix as a whole is dropped since #1386:
// TestHcScrubAndLaunchStripAgree.)
func TestSurfaceLaunchEnvironment_StripsOnlyTheClaudeChildMarker(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"CLAUDE_CODE_CHILD_SESSION=1",
		"XCLAUDE_CODE_CHILD_SESSION=keep-me",
		"AUTH_TOKEN=preserved",
		"CLAUDE_CODE_CHILD_SESSION=duplicate-must-also-go",
	}
	want := []string{
		"PATH=/usr/bin:/bin",
		"XCLAUDE_CODE_CHILD_SESSION=keep-me",
		"AUTH_TOKEN=preserved",
	}

	got := surfaceLaunchEnvironment(base)
	if !slices.Equal(got, want) {
		t.Fatalf("surface environment = %q, want %q", got, want)
	}

	// The filter must not mutate the process snapshot it was handed.
	if base[1] != "CLAUDE_CODE_CHILD_SESSION=1" {
		t.Errorf("input environment was mutated: %q", base)
	}
}

func TestSurfaceLaunchEnvironment_WithoutMarkerIsUnchanged(t *testing.T) {
	base := []string{"PATH=/usr/bin:/bin", "HOME=/Users/example"}
	got := surfaceLaunchEnvironment(base)
	if !slices.Equal(got, base) {
		t.Fatalf("surface environment = %q, want unchanged %q", got, base)
	}
}

// TestSurfaceLaunchEnvironment_StripsTheLaunchersHerdrPane is the T0 finding
// I1: a worker launched from a herdr pane must not carry that pane's ids, or
// its agent-state reports land on the launcher's pane. The server path stays,
// because launcher and worker share the server.
func TestSurfaceLaunchEnvironment_StripsTheLaunchersHerdrPane(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"HERDR_PANE_ID=w83:p5",
		"HERDR_TAB_ID=w83:t5",
		"HERDR_WORKSPACE_ID=w83",
		"HERDR_SOCKET_PATH=/tmp/herdr.sock",
		"HERDR_ENV=1",
	}
	want := []string{"PATH=/usr/bin:/bin", "HERDR_SOCKET_PATH=/tmp/herdr.sock", "HERDR_ENV=1"}
	if got := surfaceLaunchEnvironment(base); !slices.Equal(got, want) {
		t.Fatalf("surface environment = %q, want %q", got, want)
	}
}

// TestSurfaceLaunchEnvironment_StripsTheLaunchersRexBlock pins
// forgectl#1459: a surface launched from inside a Rex block must not carry
// that block's session and block ids, on any surface, or the worker's own
// `rex` calls act on the launcher's block. An unknown REX_ variable goes by
// default. REX_SERVER and REX_BIN_DIR name the server both share and stay,
// as do look-alike keys and PATH.
func TestSurfaceLaunchEnvironment_StripsTheLaunchersRexBlock(t *testing.T) {
	base := []string{
		"PATH=/opt/rex/bin:/usr/bin:/bin",
		"REX_SESSION=s1",
		"REX_BLOCK=b1",
		"REX_SERVER=/tmp/rex/server.sock",
		"REX_BIN_DIR=/opt/rex/bin",
		"REX_FUTURE_HANDLE=x",
		"XREX_SESSION=keep-me",
		"REXSESSION=keep-me",
		"rex_session=keep-me",
	}
	want := []string{
		"PATH=/opt/rex/bin:/usr/bin:/bin",
		"REX_SERVER=/tmp/rex/server.sock",
		"REX_BIN_DIR=/opt/rex/bin",
		"XREX_SESSION=keep-me",
		"REXSESSION=keep-me",
		"rex_session=keep-me",
	}
	if got := surfaceLaunchEnvironment(base); !slices.Equal(got, want) {
		t.Fatalf("surface environment = %q, want %q", got, want)
	}
}

// TestSurfaceInvocationRequest_DropsRexBlockEnv: the strip reaches the base
// environment every surface launch, worker or not, builds its invocation
// from.
func TestSurfaceInvocationRequest_DropsRexBlockEnv(t *testing.T) {
	t.Setenv("REX_SESSION", "s1")
	t.Setenv("REX_BLOCK", "b1")
	req := surfaceInvocationRequest(config.LaunchConfig{}, t.TempDir(), nil, nil, "claude")
	for _, e := range req.BaseEnv {
		if strings.HasPrefix(e, "REX_SESSION=") || strings.HasPrefix(e, "REX_BLOCK=") {
			t.Errorf("surface launch base environment carries %q", e)
		}
	}
}

// TestPaneIdentityEnv_Rex: a Rex launch gets its new block's own session and
// block ids back from the trampoline's environment, shape-checked; no other
// backend does, and a value the invocation already names is not replaced.
func TestPaneIdentityEnv_Rex(t *testing.T) {
	own := map[string]string{
		"REX_SESSION": "session:01a1db33-0000-4000-8000-000000000001",
		"REX_BLOCK":   "block:01a1db33-0000-4000-8000-000000000002",
		"REX_SERVER":  "/tmp/own.sock",
	}
	getenv := func(k string) string { return own[k] }
	got := paneIdentityEnv(markPane([]string{"PATH=/bin", "REX_SERVER=/tmp/shared.sock"}, "rex"), getenv)
	want := []string{"PATH=/bin", "REX_SERVER=/tmp/shared.sock", "REX_SESSION=" + own["REX_SESSION"], "REX_BLOCK=" + own["REX_BLOCK"]}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}
	if got := paneIdentityEnv(markPane([]string{"PATH=/bin"}, "hc"), getenv); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("an hc launch took Rex ids: %q", got)
	}
	for _, bad := range []string{"", "a b", "s\x1b", "s/1", "s=1", strings.Repeat("a", maxRexHandleLen+1)} {
		own["REX_BLOCK"] = bad
		if got := paneIdentityEnv(markPane(nil, "rex"), getenv); slices.ContainsFunc(got, func(e string) bool { return strings.HasPrefix(e, "REX_BLOCK=") }) {
			t.Errorf("block id %q crossed into the harness", bad)
		}
	}
}

// The launcher's Claude inbox must not reach the new surface, or a Codex or
// pi agent there resolves the launcher's mail ledger and sends as the
// coordinator (security review on #674).
func TestSurfaceLaunchEnvironment_StripsTheLaunchersInbox(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"CLAUDE_CODE_MESSAGING_SOCKET=/tmp/claude/inbox.sock",
		"CLAUDE_CODE_MESSAGING_TOKEN=secret",
	}
	want := []string{"PATH=/usr/bin:/bin"}
	if got := surfaceLaunchEnvironment(base); !slices.Equal(got, want) {
		t.Fatalf("surface environment = %q, want %q", got, want)
	}
}

// TestLaunchExec_StripsTheLaunchersInbox: a harness `forgectl launch` starts
// from a Claude shell must not inherit that session's inbox, or surface send
// in it would resolve as the coordinator.
func TestLaunchExec_StripsTheLaunchersInbox(t *testing.T) {
	t.Setenv("CLAUDE_CODE_MESSAGING_SOCKET", "/tmp/claude/inbox.sock")
	t.Setenv("CLAUDE_CODE_MESSAGING_TOKEN", "secret")
	for _, harness := range []string{"claude", "codex", "pi"} {
		t.Run(harness, func(t *testing.T) {
			run := launchExecProbe(t, t.TempDir(), harness, nil)
			if len(run.env) == 0 {
				t.Fatal("the exec seam saw no environment")
			}
			for _, entry := range run.env {
				key, _, _ := strings.Cut(entry, "=")
				if slices.Contains(claudeMessagingEnv, key) {
					t.Errorf("%s reached the harness", key)
				}
			}
		})
	}
}

// mail repeats launch.DrainWorkerEnv rather than import launch.
func TestMailDrainWorkerEnvMatchesLaunch(t *testing.T) {
	if mail.EnvDrainWorker != launch.DrainWorkerEnv {
		t.Fatalf("mail.EnvDrainWorker = %q, launch.DrainWorkerEnv = %q", mail.EnvDrainWorker, launch.DrainWorkerEnv)
	}
}

// TestPaneIdentityEnv carries the new pane's own ids, and only those, and
// never overrides a value the invocation already set.
func TestPaneIdentityEnv(t *testing.T) {
	own := map[string]string{
		"HERDR_PANE_ID":      "w90:p1",
		"HERDR_TAB_ID":       "w90:t1",
		"HERDR_WORKSPACE_ID": "w90",
		"SECRET":             "must-not-cross",
	}
	got := paneIdentityEnv(markHerdrPane([]string{"PATH=/bin"}), func(k string) string { return own[k] })
	want := []string{"PATH=/bin", "HERDR_PANE_ID=w90:p1", "HERDR_TAB_ID=w90:t1", "HERDR_WORKSPACE_ID=w90"}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}

	got = paneIdentityEnv(markHerdrPane([]string{"HERDR_PANE_ID=set"}), func(k string) string { return own[k] })
	if got[0] != "HERDR_PANE_ID=set" || slices.Contains(got, "HERDR_PANE_ID=w90:p1") {
		t.Errorf("an invocation's own value was overridden: %q", got)
	}

	for _, bad := range []string{"", "w1;rm", "w1\x1b[0m", strings.Repeat("a", 65)} {
		got := paneIdentityEnv(markHerdrPane(nil), func(string) string { return bad })
		if len(got) != 0 {
			t.Errorf("value %q crossed: %q", bad, got)
		}
	}
}

// TestPaneIdentityEnv_OnlyForHerdr is the polish finding behind the marker: a
// tmux or cmux pane can inherit stale HERDR_* values from whatever started its
// server, so without the herdr backend's mark nothing crosses — and the mark
// itself never reaches the harness.
func TestPaneIdentityEnv_OnlyForHerdr(t *testing.T) {
	stale := func(string) string { return "w1:p9" }
	if got := paneIdentityEnv([]string{"PATH=/bin"}, stale); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("an unmarked invocation gained pane ids: %q", got)
	}
	got := paneIdentityEnv(markHerdrPane([]string{"PATH=/bin"}), stale)
	for _, e := range got {
		if strings.HasPrefix(e, paneMarkerEnv+"=") {
			t.Errorf("the marker reached the harness: %q", got)
		}
	}
}

// TestSurfaceLaunchEnvironment_StripsTmuxAndCmuxPanes is forgectl#1044: the
// launcher's tmux and cmux pane ids go like herdr's, and the variables naming
// the server they share stay.
func TestSurfaceLaunchEnvironment_StripsTmuxAndCmuxPanes(t *testing.T) {
	base := []string{
		"PATH=/bin",
		"TMUX=/tmp/tmux-501/default,123,0",
		"TMUX_PANE=%3",
		"CMUX_SOCKET_PATH=/tmp/cmux.sock",
		"CMUX_WORKSPACE_ID=0F1E2D3C-0000-0000-0000-000000000001",
		"CMUX_SURFACE_ID=0F1E2D3C-0000-0000-0000-000000000002",
		"CMUX_TAB_ID=0F1E2D3C-0000-0000-0000-000000000003",
		"CMUX_PANEL_ID=0F1E2D3C-0000-0000-0000-000000000004",
		"CMUX_TERMINAL_LIFECYCLE_ID=0F1E2D3C-0000-0000-0000-000000000005",
	}
	want := []string{"PATH=/bin", "TMUX=/tmp/tmux-501/default,123,0", "CMUX_SOCKET_PATH=/tmp/cmux.sock"}
	if got := surfaceLaunchEnvironment(base); !slices.Equal(got, want) {
		t.Fatalf("surface environment = %q, want %q", got, want)
	}
}

// TestSurfaceLaunchEnvironment_StripsTheLauncherFocusAndHcTerminal: the pane
// focus herdr gives a custom command, and the launcher's hc terminal address
// scope token and core socket, do not reach a new surface; the hc session,
// which selects the core the two share, stays.
func TestSurfaceLaunchEnvironment_StripsTheLauncherFocusAndHcTerminal(t *testing.T) {
	base := []string{
		"PATH=/bin",
		"HERDR_ACTIVE_WORKSPACE_ID=w2",
		"HERDR_ACTIVE_TAB_ID=w2:t1",
		"HERDR_ACTIVE_PANE_ID=w2:p4",
		"HERDR_ACTIVE_PANE_CWD=/elsewhere",
		"HC_TERMINAL_ID=t9",
		"HC_SCOPE=0123abcd-0000-0000-0000-000000000000",
		"HC_TERMINAL_SOCKET=/tmp/hc/default.sock",
		"HC_SESSION=default",
	}
	want := []string{"PATH=/bin", "HC_SESSION=default"}
	if got := surfaceLaunchEnvironment(base); !slices.Equal(got, want) {
		t.Fatalf("surface environment = %q, want %q", got, want)
	}
}

// TestPaneIdentityEnv_HcScope: an hc launch puts back the new terminal's own
// address and scope token, which the launch stripped as the launcher's.
func TestPaneIdentityEnv_HcScope(t *testing.T) {
	own := map[string]string{"HC_TERMINAL_ID": "t4", "HC_SCOPE": "feed-0001", "HC_TERMINAL_SOCKET": "/s/hc/x.sock", "HERDR_PANE_ID": "w1:p1"}
	got := paneIdentityEnv(markPane([]string{"PATH=/bin"}, "hc"), func(k string) string { return own[k] })
	want := []string{"PATH=/bin", "HC_TERMINAL_ID=t4", "HC_SCOPE=feed-0001", "HC_TERMINAL_SOCKET=/s/hc/x.sock"}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}
	for _, bad := range []string{"rel/x.sock", "/a/../b.sock", "/a/b\x1b.sock", "/a/b\x7f.sock", "/a/\u009b.sock", "/a/\u202e.sock", "/a/\xff.sock", "/" + strings.Repeat("a", maxHcSocketPathLen), ""} {
		own["HC_TERMINAL_SOCKET"] = bad
		if got := paneIdentityEnv(markPane(nil, "hc"), func(k string) string { return own[k] }); slices.ContainsFunc(got, func(e string) bool { return strings.HasPrefix(e, "HC_TERMINAL_SOCKET=") }) {
			t.Errorf("socket %q crossed into the harness", bad)
		}
	}
}

// TestPaneIdentityEnv_PerBackend carries back the marked backend's own pane
// ids and no other manager's: a tmux pane started from inside cmux still holds
// the cmux ids of the server's starter, and those must not cross.
func TestPaneIdentityEnv_PerBackend(t *testing.T) {
	own := map[string]string{
		"TMUX_PANE":                  "%7",
		"CMUX_WORKSPACE_ID":          "ws-1",
		"CMUX_SURFACE_ID":            "sf-2",
		"CMUX_TAB_ID":                "tb-3",
		"CMUX_PANEL_ID":              "pn-4",
		"CMUX_TERMINAL_LIFECYCLE_ID": "lc-5",
		"HERDR_PANE_ID":              "w1:p1",
		"HERDR_TAB_ID":               "w1:t1",
		"HERDR_WORKSPACE_ID":         "w1",
	}
	getenv := func(k string) string { return own[k] }
	cases := map[string][]string{
		"tmux":  {"PATH=/bin", "TMUX_PANE=%7"},
		"cmux":  {"PATH=/bin", "CMUX_WORKSPACE_ID=ws-1", "CMUX_SURFACE_ID=sf-2", "CMUX_TAB_ID=tb-3", "CMUX_PANEL_ID=pn-4", "CMUX_TERMINAL_LIFECYCLE_ID=lc-5"},
		"herdr": {"PATH=/bin", "HERDR_PANE_ID=w1:p1", "HERDR_TAB_ID=w1:t1", "HERDR_WORKSPACE_ID=w1"},
		"other": {"PATH=/bin"},
	}
	for backend, want := range cases {
		if got := paneIdentityEnv(markPane([]string{"PATH=/bin"}, backend), getenv); !slices.Equal(got, want) {
			t.Errorf("%s: env = %q, want %q", backend, got, want)
		}
	}
}

// TestPaneIdentityEnv_LegacyMarker: an older launcher's herdr-only marker
// is stripped and still reads as a herdr launch.
func TestPaneIdentityEnv_LegacyMarker(t *testing.T) {
	got := paneIdentityEnv([]string{"PATH=/bin", legacyHerdrPaneMarkerEnv + "=1"}, func(k string) string {
		return map[string]string{"HERDR_PANE_ID": "w1:p1"}[k]
	})
	if want := []string{"PATH=/bin", "HERDR_PANE_ID=w1:p1"}; !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}

// TestSurfaceInvocationRequest_StdoutIsATerminal is #816: the surface launches
// the harness into a TTY pane, so the request says its stdout is a terminal
// rather than leaving the zero value, which means "not a terminal" and lets
// --output-format alone select the print posture (forgectl#795).
//
// Mutation: drop StdoutTerminal from surfaceInvocationRequest and this fails.
func TestSurfaceInvocationRequest_StdoutIsATerminal(t *testing.T) {
	req := surfaceInvocationRequest(config.LaunchConfig{}, "/p", nil, nil, "")
	if !req.StdoutTerminal {
		t.Error("surface request leaves StdoutTerminal false; the harness runs in a TTY pane")
	}
	if req.Args != nil || req.CWD != "/p" {
		t.Errorf("request = %+v, want no args and CWD /p", req)
	}
}

// launchKeepsHcDrops lists every key that every hc call drops
// (exec.IsLauncherSessionHandle) and a surface launch deliberately keeps,
// with the reason. TestHcScrubAndLaunchStripAgree fails on a key in the hc
// scrub that is neither stripped at launch nor listed here, so a key added to
// one list alone is a decision someone has to write down.
var launchKeepsHcDrops = map[string]string{
	"CLAUDECODE":        "a launched harness keeps the Claude Code marker (forgectl#363); only the child-session marker and the other CLAUDE_ variables go",
	mail.EnvWorker:      "a worker's identity follows what it launches, so mail still resolves it as that worker",
	mail.EnvLedger:      "a worker's identity follows what it launches",
	mail.EnvInbox:       "a worker's identity follows what it launches",
	mail.EnvDrainWorker: "the drain-worker containment flag must survive a launch, or a worker could shed it by starting a surface",
}

// claudeNames are CLAUDE_ variables a live Claude Code session sets, plus a
// made-up one standing for a name a later release adds, and whether each
// passes both an hc call and a launch. Only exec.ClaudeConfigEnv passes.
var claudeNames = map[string]bool{
	"CLAUDE_PID":                    false,
	"CLAUDE_TIMELINE_PATH":          false,
	"CLAUDE_CODE_BRIDGE_SESSION_ID": false,
	"CLAUDE_CODE_SESSION_ID":        false,
	"CLAUDE_CODE_SESSION_ATTENDED":  false,
	"CLAUDE_CODE_CHILD_SESSION":     false,
	"CLAUDE_CODE_MESSAGING_SOCKET":  false,
	"CLAUDE_CODE_MESSAGING_TOKEN":   false,
	"CLAUDE_CODE_ENTRYPOINT":        false,
	"CLAUDE_CODE_MAX_OUTPUT_TOKENS": false,
	"CLAUDE_EFFORT":                 false,
	"CLAUDE_FOO":                    false,
	"CLAUDE_CONFIG_DIR":             true,
	"CLAUDE_CODE_USE_BEDROCK":       true,
	"CLAUDE_CODE_USE_VERTEX":        true,
	"CLAUDE_CODE_SKIP_BEDROCK_AUTH": true,
	"CLAUDE_CODE_SKIP_VERTEX_AUTH":  true,
}

// TestHcScrubAndLaunchStripAgree pins the hc calls' environment scrub and the
// surface launch strip to each other, in both directions.
//
// Forward: every variable a launch strips as the launcher's, and every worker
// identity name forgectl sets, is one every hc call drops too. The hc scrub
// is built on the launch strip (exec.IsLaunchStripKey), so this holds by
// construction; the check pins that it stays built that way.
//
// Reverse: every key and prefix the hc scrub names is either stripped by a
// launch or listed in launchKeepsHcDrops with its reason.
func TestHcScrubAndLaunchStripAgree(t *testing.T) {
	var stripped []string
	for _, backend := range []string{"herdr", "hc", "tmux", "cmux"} {
		ids := exec.PaneIdentityEnv(backend)
		if len(ids) == 0 {
			t.Fatalf("no pane identity variables for %s", backend)
		}
		stripped = append(stripped, ids...)
	}
	stripped = append(stripped, exec.LauncherFocusEnv()...)
	stripped = append(stripped, claudeCodeChildSessionEnv, "HC_TERMINAL_SOCKET")
	stripped = append(stripped, claudeMessagingEnv...)
	if got := surfaceLaunchEnvironment(asEnv(stripped)); len(got) != 0 {
		t.Fatalf("the launch strip kept %v; this list no longer matches it", got)
	}
	identity := []string{mail.EnvWorker, mail.EnvLedger, mail.EnvInbox, mail.EnvDrainWorker, launch.DrainWorkerEnv}
	for _, k := range append(slices.Clone(stripped), identity...) {
		if !exec.IsLauncherSessionHandle(k) {
			t.Errorf("forward: %s is a launcher handle on the launch path but reaches every hc call", k)
		}
	}

	keys, prefixes := exec.LauncherSessionHandleNames()
	for _, k := range keys {
		if _, kept := launchKeepsHcDrops[k]; kept {
			if len(surfaceLaunchEnvironment(asEnv([]string{k}))) == 0 {
				t.Errorf("reverse: %s is listed as kept by a launch, but the launch strips it; drop it from launchKeepsHcDrops", k)
			}
			continue
		}
		if got := surfaceLaunchEnvironment(asEnv([]string{k})); len(got) != 0 {
			t.Errorf("reverse: hc calls drop %s but a launch keeps it; strip it at launch or list it in launchKeepsHcDrops with the reason", k)
		}
	}
	for _, p := range prefixes {
		probe := p + "FORGECTL_DRIFT_PROBE"
		if !exec.IsLauncherSessionHandle(probe) {
			t.Fatalf("prefix %s does not match %s", p, probe)
		}
		if got := surfaceLaunchEnvironment(asEnv([]string{probe})); len(got) != 0 {
			t.Errorf("reverse: hc calls drop every %s* key but a launch keeps %s; strip the prefix at launch", p, probe)
		}
	}
	for k := range launchKeepsHcDrops {
		if !slices.Contains(keys, k) {
			t.Errorf("launchKeepsHcDrops lists %s, which the hc scrub no longer names", k)
		}
	}

	for k, passes := range claudeNames {
		if exec.IsLauncherSessionHandle(k) == passes {
			t.Errorf("%s: hc calls drop it = %v, want %v", k, !passes, !passes)
		}
		if kept := len(surfaceLaunchEnvironment(asEnv([]string{k}))) == 1; kept != passes {
			t.Errorf("%s: a launch keeps it = %v, want %v", k, kept, passes)
		}
	}
	for _, k := range exec.ClaudeConfigEnv() {
		if !strings.HasPrefix(k, "CLAUDE_") {
			t.Errorf("ClaudeConfigEnv lists %s, which the CLAUDE_ prefix never drops; the entry does nothing", k)
		}
		if _, listed := claudeNames[k]; !listed {
			t.Errorf("ClaudeConfigEnv passes %s; list it in claudeNames so the decision is pinned", k)
		}
	}

	for _, k := range []string{"HC_SESSION", "HERDR_SOCKET_PATH", "TMUX", "CMUX_SOCKET_PATH", "PATH", "HOME", "FORGECTL_SURFACE_PANE", "ANTHROPIC_MODEL"} {
		if exec.IsLauncherSessionHandle(k) {
			t.Errorf("%s names a shared server, the user, a backend or configuration, but hc calls drop it", k)
		}
	}
}

func asEnv(keys []string) []string {
	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"=x")
	}
	return env
}

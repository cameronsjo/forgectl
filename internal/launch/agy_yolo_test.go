package launch

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

func TestResolveBinary_AgyPrecedence(t *testing.T) {
	dir := t.TempDir()
	pathBin := filepath.Join(dir, "agy")
	cfgBin := filepath.Join(t.TempDir(), "agy-cfg")
	envBin := filepath.Join(t.TempDir(), "agy-env")
	for _, p := range []string{pathBin, cfgBin, envBin} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // test fixture
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("FORGECTL_AGY_BIN", "")

	got, err := ResolveBinary("agy", config.LaunchDefaults{})
	if err != nil || got.Path != pathBin || got.Source != BinaryPATH {
		t.Fatalf("PATH: got %+v, err %v", got, err)
	}
	got, err = ResolveBinary("agy", config.LaunchDefaults{AgyBinaryPath: cfgBin})
	if err != nil || got.Path != cfgBin || got.Source != BinaryAgyConfig {
		t.Fatalf("config: got %+v, err %v", got, err)
	}
	t.Setenv("FORGECTL_AGY_BIN", envBin)
	got, err = ResolveBinary("agy", config.LaunchDefaults{AgyBinaryPath: cfgBin})
	if err != nil || got.Path != envBin || got.Source != BinaryAgyEnv {
		t.Fatalf("env: got %+v, err %v", got, err)
	}
}

func TestBuildInvocation_AgyPostures(t *testing.T) {
	target := projectDir(t)
	resolve := fixedResolver(ResolvedBinary{Path: "/stub/agy", Source: BinaryAgyConfig})
	tests := []struct {
		name    string
		mode    string
		args    []string
		posture Posture
		want    string
		banner  bool
	}{
		{"auto session", "auto", nil, PostureAgySession, "--sandbox --mode auto", true},
		{"plan session", "plan", nil, PostureAgySession, "--sandbox --mode plan", true},
		{"acceptEdits session", "acceptEdits", nil, PostureAgySession, "--sandbox --mode accept-edits", true},
		{"default session", "default", nil, PostureAgySession, "--sandbox", true},
		{"bypass omits sandbox", "bypassPermissions", nil, PostureAgySession, "--dangerously-skip-permissions", true},
		{"args posture", "auto", []string{"task"}, PostureAgyArgs, "--sandbox --mode auto task", true},
		{"print posture", "auto", []string{"-p", "hi"}, PostureAgyPrint, "--sandbox --mode auto -p hi", false},
		{"subcommand passthrough", "auto", []string{"mcp", "list"}, PostureAgyPassthrough, "mcp list", false},
		{"version passthrough", "auto", []string{"--version"}, PostureAgyPassthrough, "--version", false},
		{"help passthrough", "auto", []string{"--help"}, PostureAgyPassthrough, "--help", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:        "claude",
				Model:          "opus",
				PermissionMode: tc.mode,
				AllowDanger:    new(true),
			}}
			built, err := BuildInvocation(InvocationRequest{
				Config:         cfg,
				CWD:            target,
				Harness:        "agy",
				Args:           tc.args,
				Resolve:        resolve,
				StdoutTerminal: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if built.Posture != tc.posture || built.Invocation.Harness != "agy" {
				t.Errorf("posture=%q harness=%q, want %q agy", built.Posture, built.Invocation.Harness, tc.posture)
			}
			if got := strings.Join(built.Invocation.Args, " "); got != tc.want {
				t.Errorf("argv = %q, want %q", got, tc.want)
			}
			if !slices.Contains(allPostures, built.Posture) {
				t.Errorf("allPostures missing %q", built.Posture)
			}
			var buf bytes.Buffer
			EmitBanner(&buf, built)
			if (buf.Len() > 0) != tc.banner {
				t.Errorf("banner=%q, want present=%t", buf.String(), tc.banner)
			}
		})
	}
}

func TestBuildInvocation_AgyRefusals(t *testing.T) {
	target := projectDir(t)
	tests := []struct {
		name string
		cfg  config.LaunchConfig
		req  func(*InvocationRequest)
		want string
	}{
		{
			name: "dontAsk refused",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", PermissionMode: "dontAsk"}},
			want: "dontAsk",
		},
		{
			name: "claude alias opus refused",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", Model: "opus"}},
			want: "Claude model",
		},
		{
			name: "claude alias sonnet[1m] refused",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", Model: "sonnet[1m]"}},
			want: "Claude model",
		},
		{
			name: "worker refused",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy"}},
			req:  func(r *InvocationRequest) { r.Worker = true },
			want: ErrWorkerPosture.Error(),
		},
		{
			name: "handoff refused",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy"}},
			req:  func(r *InvocationRequest) { r.Handoff, r.Prompt = true, "hi" },
			want: ErrHandoffPosture.Error(),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resolved := false
			req := InvocationRequest{
				Config: tc.cfg,
				CWD:    target,
				Resolve: func(string, config.LaunchDefaults) (ResolvedBinary, error) {
					resolved = true
					return ResolvedBinary{Path: "/stub/agy"}, nil
				},
				StdoutTerminal: true,
			}
			if tc.req != nil {
				tc.req(&req)
			}
			if _, err := BuildInvocation(req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
			if resolved {
				t.Error("binary resolved before refusal")
			}
		})
	}
}

func TestBuildInvocation_Yolo(t *testing.T) {
	target := projectDir(t)
	resolve := fixedResolver(ResolvedBinary{Path: "/stub/bin", Source: BinaryPATH})

	// Claude --yolo
	built, err := BuildInvocation(InvocationRequest{
		Config:         config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "claude", PermissionMode: "auto", AllowDanger: new(true)}},
		CWD:            target,
		Yolo:           true,
		Resolve:        resolve,
		StdoutTerminal: true,
	})
	if err != nil || built.Profile.PermissionMode != "bypassPermissions" {
		t.Fatalf("claude yolo: %+v, err %v", built.Profile, err)
	}

	// Agy --yolo omits --sandbox
	built, err = BuildInvocation(InvocationRequest{
		Config:         config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "claude", Model: "opus", PermissionMode: "auto", AllowDanger: new(true)}},
		CWD:            target,
		Harness:        "agy",
		Yolo:           true,
		Resolve:        resolve,
		StdoutTerminal: true,
	})
	if err != nil || strings.Join(built.Invocation.Args, " ") != "--dangerously-skip-permissions" {
		t.Fatalf("agy yolo: argv=%q, err=%v", built.Invocation.Args, err)
	}

	// Codex --yolo
	built, err = BuildInvocation(InvocationRequest{
		Config:         config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "codex", AllowDanger: new(true)}},
		CWD:            target,
		Yolo:           true,
		Resolve:        resolve,
		StdoutTerminal: true,
	})
	if err != nil || built.Profile.Sandbox != "danger-full-access" || built.Profile.ApprovalPolicy != "never" {
		t.Fatalf("codex yolo: %+v, err %v", built.Profile, err)
	}

	// Pi --yolo leaves profile unchanged (pi has no bypass mode)
	piCfg := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "pi", AllowDanger: new(true)}}
	piBase, err := BuildInvocation(InvocationRequest{
		Config:         piCfg,
		CWD:            target,
		Resolve:        resolve,
		StdoutTerminal: true,
	})
	if err != nil {
		t.Fatalf("pi base: %v", err)
	}
	piBuilt, err := BuildInvocation(InvocationRequest{
		Config:         piCfg,
		CWD:            target,
		Yolo:           true,
		Resolve:        resolve,
		StdoutTerminal: true,
	})
	if err != nil {
		t.Fatalf("pi yolo: %v", err)
	}
	if piBuilt.Profile.PermissionMode != piBase.Profile.PermissionMode ||
		piBuilt.Profile.Sandbox != piBase.Profile.Sandbox ||
		piBuilt.Profile.ApprovalPolicy != piBase.Profile.ApprovalPolicy {
		t.Fatalf("pi yolo changed profile: got %+v, want %+v", piBuilt.Profile, piBase.Profile)
	}

	// NoDanger rejects Go flag variants and codex danger posture.
	noDangerCases := []struct {
		name string
		cfg  config.LaunchConfig
		args []string
	}{
		{
			name: "agy bypassPermissions profile",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", PermissionMode: "bypassPermissions"}},
		},
		{
			name: "single-dash dangerously-skip-permissions",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy"}},
			args: []string{"-dangerously-skip-permissions"},
		},
		{
			name: "dangerously-skip-permissions=true",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy"}},
			args: []string{"--dangerously-skip-permissions=true"},
		},
		{
			name: "dangerously-bypass-approvals-and-sandbox",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "codex"}},
			args: []string{"--dangerously-bypass-approvals-and-sandbox"},
		},
		{
			name: "codex danger-full-access",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "codex", Sandbox: "danger-full-access"}},
		},
		{
			name: "codex never approval_policy",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "codex", ApprovalPolicy: "never"}},
		},
	}
	for _, tc := range noDangerCases {
		t.Run("no-danger/"+tc.name, func(t *testing.T) {
			if _, err := BuildInvocation(InvocationRequest{
				Config:         tc.cfg,
				CWD:            target,
				Args:           tc.args,
				NoDanger:       true,
				Resolve:        resolve,
				StdoutTerminal: true,
			}); !errors.Is(err, ErrNoDanger) {
				t.Fatalf("err = %v, want %v", err, ErrNoDanger)
			}
		})
	}

	// Fail-closed refusals
	refusals := []struct {
		name string
		cfg  config.LaunchConfig
		req  func(*InvocationRequest)
		want error
	}{
		{
			name: "no-danger",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.NoDanger = true },
			want: ErrNoDanger,
		},
		{
			name: "allow_danger false",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", AllowDanger: new(false)}},
			want: ErrNoDanger,
		},
		{
			name: "non-terminal stdout",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.StdoutTerminal = false },
			want: ErrNoDanger,
		},
		{
			name: "agy print mode",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.Args = []string{"-p", "hi"} },
			want: ErrNoDanger,
		},
		{
			name: "agy short print=value mode",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.Args = []string{"-p=hi"} },
			want: ErrNoDanger,
		},
		{
			name: "agy stream-json input-format print mode",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.Args = []string{"--input-format", "stream-json"} },
			want: ErrNoDanger,
		},
		{
			name: "codex exec",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "codex", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.Args = []string{"exec", "hi"} },
			want: ErrNoDanger,
		},
		{
			name: "worker",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "claude", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.Worker = true },
			want: ErrWorkerPosture,
		},
		{
			name: "handoff",
			cfg:  config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "claude", AllowDanger: new(true)}},
			req:  func(r *InvocationRequest) { r.Handoff, r.Prompt = true, "hi" },
			want: ErrHandoffPosture,
		},
		{
			name: "custom unmapped bypass",
			cfg: config.LaunchConfig{
				Defaults:  config.LaunchDefaults{Harness: "mycli", AllowDanger: new(true)},
				Harnesses: map[string]config.LaunchHarness{"mycli": {PermissionModes: map[string][]string{"plan": {"--plan"}}}},
			},
			want: ErrHarnessMode,
		},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			resolved := false
			req := InvocationRequest{
				Config: tc.cfg,
				CWD:    target,
				Yolo:   true,
				Resolve: func(string, config.LaunchDefaults) (ResolvedBinary, error) {
					resolved = true
					return ResolvedBinary{Path: "/stub/bin"}, nil
				},
				StdoutTerminal: true,
			}
			if tc.req != nil {
				tc.req(&req)
			}
			if _, err := BuildInvocation(req); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if resolved {
				t.Error("binary resolved before refusal")
			}
		})
	}
}

func TestBuildInvocation_AgySkipPermissions(t *testing.T) {
	target := projectDir(t)
	resolve := fixedResolver(ResolvedBinary{Path: "/stub/agy", Source: BinaryAgyConfig})

	cases := []struct {
		name string
		cfg  config.LaunchConfig
		req  func(*InvocationRequest)
		want string
	}{
		{
			name: "config agy_skip_permissions auto keeps mode",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "claude",
				Model:              "opus",
				PermissionMode:     "auto",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			want: "--dangerously-skip-permissions --mode auto",
		},
		{
			name: "config agy_skip_permissions plan keeps mode",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "plan",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			want: "--dangerously-skip-permissions --mode plan",
		},
		{
			name: "config agy_skip_permissions acceptEdits keeps mode",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "acceptEdits",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			want: "--dangerously-skip-permissions --mode accept-edits",
		},
		{
			name: "config agy_skip_permissions default",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "default",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			want: "--dangerously-skip-permissions",
		},
		{
			name: "cli flag enables skip when config unset",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:        "claude",
				Model:          "opus",
				PermissionMode: "auto",
				AllowDanger:    new(true),
			}},
			req:  func(r *InvocationRequest) { r.AgySkipPermissions = true },
			want: "--dangerously-skip-permissions --mode auto",
		},
		{
			name: "explicit defaults agy_skip_permissions false beats cli flag",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "auto",
				AllowDanger:        new(true),
				AgySkipPermissions: new(false),
			}},
			req:  func(r *InvocationRequest) { r.AgySkipPermissions = true },
			want: "--sandbox --mode auto",
		},
		{
			name: "project agy_skip_permissions true beats defaults false",
			cfg: config.LaunchConfig{
				Defaults: config.LaunchDefaults{
					Harness:            "agy",
					PermissionMode:     "auto",
					AllowDanger:        new(true),
					AgySkipPermissions: new(false),
				},
				Projects: []config.LaunchProject{{
					Match:              target,
					AgySkipPermissions: new(true),
				}},
			},
			want: "--dangerously-skip-permissions --mode auto",
		},
		{
			name: "project agy_skip_permissions false beats defaults true and cli flag",
			cfg: config.LaunchConfig{
				Defaults: config.LaunchDefaults{
					Harness:            "agy",
					PermissionMode:     "auto",
					AllowDanger:        new(true),
					AgySkipPermissions: new(true),
				},
				Projects: []config.LaunchProject{{
					Match:              target,
					AgySkipPermissions: new(false),
				}},
			},
			req:  func(r *InvocationRequest) { r.AgySkipPermissions = true },
			want: "--sandbox --mode auto",
		},
		{
			name: "allow_danger false withholds skip permissions",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "auto",
				AllowDanger:        new(false),
				AgySkipPermissions: new(true),
			}},
			req:  func(r *InvocationRequest) { r.AgySkipPermissions = true },
			want: "--sandbox --mode auto",
		},
		{
			name: "no-danger drops skip permissions instead of refusing",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "auto",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			req:  func(r *InvocationRequest) { r.NoDanger, r.AgySkipPermissions = true, true },
			want: "--sandbox --mode auto",
		},
		{
			name: "non-terminal stdout withholds skip permissions",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "auto",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			req:  func(r *InvocationRequest) { r.StdoutTerminal, r.AgySkipPermissions = false, true },
			want: "--sandbox --mode auto",
		},
		{
			name: "print mode withholds skip permissions",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "auto",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			req: func(r *InvocationRequest) {
				r.Args = []string{"-p", "hi"}
				r.AgySkipPermissions = true
			},
			want: "--sandbox --mode auto -p hi",
		},
		{
			name: "stream-json input-format print mode withholds skip permissions",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "auto",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			req: func(r *InvocationRequest) {
				r.Args = []string{"--input-format", "stream-json"}
				r.AgySkipPermissions = true
			},
			want: "--sandbox --mode auto --input-format stream-json",
		},
		{
			name: "subcommand remains byte-clean",
			cfg: config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness:            "agy",
				PermissionMode:     "auto",
				AllowDanger:        new(true),
				AgySkipPermissions: new(true),
			}},
			req: func(r *InvocationRequest) {
				r.Args = []string{"mcp", "list"}
				r.AgySkipPermissions = true
			},
			want: "mcp list",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := InvocationRequest{
				Config:         tc.cfg,
				CWD:            target,
				Harness:        "agy",
				Resolve:        resolve,
				StdoutTerminal: true,
			}
			if tc.req != nil {
				tc.req(&req)
			}
			built, err := BuildInvocation(req)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if got := strings.Join(built.Invocation.Args, " "); got != tc.want {
				t.Errorf("argv = %q, want %q", got, tc.want)
			}
		})
	}

	// Worker and handoff refuse --agy-skip-permissions before binary resolution.
	for _, tc := range []struct {
		name string
		req  func(*InvocationRequest)
		want error
	}{
		{"worker", func(r *InvocationRequest) { r.Worker = true }, ErrWorkerPosture},
		{"handoff", func(r *InvocationRequest) { r.Handoff, r.Prompt = true, "hi" }, ErrHandoffPosture},
	} {
		t.Run("refusal/"+tc.name, func(t *testing.T) {
			resolved := false
			req := InvocationRequest{
				Config:             config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "claude", AllowDanger: new(true)}},
				CWD:                target,
				AgySkipPermissions: true,
				Resolve: func(string, config.LaunchDefaults) (ResolvedBinary, error) {
					resolved = true
					return ResolvedBinary{Path: "/stub/bin"}, nil
				},
				StdoutTerminal: true,
			}
			tc.req(&req)
			if _, err := BuildInvocation(req); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if resolved {
				t.Error("binary resolved before refusal")
			}
		})
	}

	// NoDanger emits no allow_danger note when allow_danger is already false in config.
	noNoteBuilt, err := BuildInvocation(InvocationRequest{
		Config: config.LaunchConfig{Defaults: config.LaunchDefaults{
			Harness:            "agy",
			PermissionMode:     "auto",
			AllowDanger:        new(false),
			AgySkipPermissions: new(true),
		}},
		CWD:                target,
		NoDanger:           true,
		AgySkipPermissions: true,
		Resolve:            resolve,
		StdoutTerminal:     true,
	})
	if err != nil {
		t.Fatalf("no-danger with allow_danger=false: %v", err)
	}
	if len(noNoteBuilt.Notes) != 0 {
		t.Errorf("unexpected notes when allow_danger=false: %v", noNoteBuilt.Notes)
	}
}

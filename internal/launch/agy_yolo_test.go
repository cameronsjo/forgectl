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

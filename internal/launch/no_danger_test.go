package launch

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

const dangerFlag = "--allow-dangerously-skip-permissions"

func noDangerConfig(allow *bool, mode string) config.LaunchConfig {
	return config.LaunchConfig{Defaults: config.LaunchDefaults{
		Model:          "opus",
		Effort:         "low",
		PermissionMode: mode,
		AllowDanger:    allow,
		AddDir:         []string{"/shared"},
	}}
}

// TestBuildInvocation_NoDangerDropsAllowDanger pins CAM-2422: with allow_danger
// on in config, a NoDanger launch carries no --allow-dangerously-skip-permissions
// in any claude posture that would otherwise inject it, on a terminal, and the
// reported profile says allow_danger is off. The rest of the posture stays.
//
// Staged break: removing `p.AllowDanger = false` from applyNoDanger turned the
// session, builder and agents rows red ("carries ... want none").
func TestBuildInvocation_NoDangerDropsAllowDanger(t *testing.T) {
	target := projectDir(t)
	cfg := noDangerConfig(new(true), "plan")
	for _, tc := range []struct {
		name    string
		args    []string
		posture Posture
	}{
		{"session", nil, PostureClaudeSession},
		{"builder", []string{"task"}, PostureClaudeBuilder},
		{"agents", []string{"agents", "list"}, PostureClaudeAgents},
		{"print", []string{"-p", "task"}, PostureClaudePrint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Control: the same request without NoDanger carries the flag,
			// so the assertion below is about the switch, not the posture.
			req := InvocationRequest{
				Config:         cfg,
				CWD:            target,
				Args:           tc.args,
				Resolve:        fixedResolver(ResolvedBinary{Path: "/stub/claude", Source: BinaryPATH}),
				StdoutTerminal: true,
			}
			if tc.posture != PostureClaudePrint {
				ctl, err := BuildInvocation(req)
				if err != nil {
					t.Fatalf("control BuildInvocation: %v", err)
				}
				if !slices.Contains(ctl.Invocation.Args, dangerFlag) {
					t.Fatalf("control Args = %q, want %s (test setup)", ctl.Invocation.Args, dangerFlag)
				}
			}

			req.NoDanger = true
			built, err := BuildInvocation(req)
			if err != nil {
				t.Fatalf("BuildInvocation: %v", err)
			}
			if built.Posture != tc.posture {
				t.Errorf("Posture = %q, want %q", built.Posture, tc.posture)
			}
			if slices.Contains(built.Invocation.Args, dangerFlag) {
				t.Errorf("Args = %q carries %s, want none", built.Invocation.Args, dangerFlag)
			}
			if !slices.Contains(built.Invocation.Args, "--permission-mode") {
				t.Errorf("Args = %q lost --permission-mode", built.Invocation.Args)
			}
			if built.Profile.AllowDanger {
				t.Error("Profile.AllowDanger = true, want false under NoDanger")
			}
			if len(built.Notes) != 1 || !strings.Contains(built.Notes[0], "allow_danger") {
				t.Errorf("Notes = %q, want one allow_danger note", built.Notes)
			}
		})
	}
}

// TestBuildInvocation_NoDangerLeavesAllowDangerOffUnchanged pins that the
// switch only removes: with allow_danger off in config, a NoDanger launch is
// byte-identical to one without it, and adds no note.
//
// Staged break: making applyNoDanger set `p.AllowDanger = true` when it was off
// turned every row red (argv differs, flag present).
func TestBuildInvocation_NoDangerLeavesAllowDangerOffUnchanged(t *testing.T) {
	target := projectDir(t)
	cfg := noDangerConfig(new(false), "plan")
	for _, args := range [][]string{nil, {"task"}, {"agents", "list"}, {"-p", "task"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			req := InvocationRequest{
				Config:         cfg,
				CWD:            target,
				Args:           args,
				Resolve:        fixedResolver(ResolvedBinary{Path: "/stub/claude", Source: BinaryPATH}),
				StdoutTerminal: true,
			}
			plain, err := BuildInvocation(req)
			if err != nil {
				t.Fatalf("plain BuildInvocation: %v", err)
			}
			req.NoDanger = true
			off, err := BuildInvocation(req)
			if err != nil {
				t.Fatalf("NoDanger BuildInvocation: %v", err)
			}
			if !slices.Equal(plain.Invocation.Args, off.Invocation.Args) {
				t.Errorf("Args = %q, want unchanged %q", off.Invocation.Args, plain.Invocation.Args)
			}
			if slices.Contains(off.Invocation.Args, dangerFlag) {
				t.Errorf("Args = %q carries %s", off.Invocation.Args, dangerFlag)
			}
			if off.Profile.AllowDanger || len(off.Notes) != 0 {
				t.Errorf("Profile.AllowDanger = %t, Notes = %q; want false and none", off.Profile.AllowDanger, off.Notes)
			}
		})
	}
}

// TestBuildInvocation_NoDangerRefusesOtherBypassRoutes pins the fail-closed
// half: a NoDanger launch whose profile starts in bypassPermissions, or whose
// args name a bypass flag, is refused rather than run, and refused before any
// binary is resolved. Without NoDanger the same requests build.
//
// Staged break: deleting the permission-mode check in applyNoDanger turned the
// "profile in bypass" row red; disabling the single-token lookup turned the
// three single-token rows red.
func TestBuildInvocation_NoDangerRefusesOtherBypassRoutes(t *testing.T) {
	target := projectDir(t)
	for _, tc := range []struct {
		name string
		mode string
		args []string
	}{
		{"profile in bypass", "bypassPermissions", nil},
		{"allow flag typed", "plan", []string{dangerFlag, "task"}},
		{"skip flag typed", "plan", []string{"--dangerously-skip-permissions", "task"}},
		{"permission-mode pair", "plan", []string{"--permission-mode", "bypassPermissions", "task"}},
		{"permission-mode joined", "plan", []string{"--permission-mode=bypassPermissions", "task"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolved := false
			req := InvocationRequest{
				Config: noDangerConfig(new(false), tc.mode),
				CWD:    target,
				Args:   tc.args,
				Resolve: func(string, config.LaunchDefaults) (ResolvedBinary, error) {
					resolved = true
					return ResolvedBinary{Path: "/stub/claude", Source: BinaryPATH}, nil
				},
				StdoutTerminal: true,
			}
			if _, err := BuildInvocation(req); err != nil {
				t.Fatalf("control BuildInvocation without NoDanger: %v", err)
			}
			resolved = false
			req.NoDanger = true
			_, err := BuildInvocation(req)
			if !errors.Is(err, ErrNoDanger) {
				t.Fatalf("err = %v, want ErrNoDanger", err)
			}
			if resolved {
				t.Error("binary resolved before the refusal")
			}
		})
	}
}

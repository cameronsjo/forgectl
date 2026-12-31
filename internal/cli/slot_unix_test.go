// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/slot"
)

// slotCmd is the built forgectl in a state directory of its own.
func slotCmd(t *testing.T, state string, args ...string) (cmd *exec.Cmd, stdout, stderr *bytes.Buffer) {
	t.Helper()
	cmd = exec.CommandContext(t.Context(), builtBinPath, append([]string{"slot"}, args...)...) //nolint:gosec // G204: the binary TestMain built
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_STATE_HOME="+state, slotEnv+"=")
	stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd, stdout, stderr
}

func exitOf(t *testing.T, err error) int {
	t.Helper()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.ExitCode()
	}
	t.Fatalf("run: %v", err)
	return -1
}

// holdSlot takes the machine's only slot in this test process.
func holdSlot(t *testing.T, state string) *slot.Held {
	t.Helper()
	h, err := slot.New(filepath.Join(state, "forgectl")).Acquire(t.Context(), slot.Request{Max: 1, Program: "go", Dir: "/work/a"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Release)
	return h
}

func TestSlotRun_PassesTheExitCodeThrough(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want int
	}{
		{"success", []string{"run", "--", "true"}, 0},
		{"the command's code", []string{"run", "--", "sh", "-c", "exit 7"}, 7},
		{"killed by a signal", []string{"run", "--", "sh", "-c", "kill -KILL $$"}, 137},
		{"no command", []string{"run"}, 2},
		{"command not found", []string{"run", "--", "zz-no-such-command"}, 2},
		{"zero max", []string{"run", "--max", "0", "--", "true"}, 2},
		{"negative wait", []string{"run", "--wait", "-1s", "--", "true"}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cmd, _, stderr := slotCmd(t, t.TempDir(), tt.args...)
			if got := exitOf(t, cmd.Run()); got != tt.want {
				t.Errorf("exit = %d, want %d; stderr %q", got, tt.want, stderr)
			}
			if tt.want != 2 && stderr.Len() != 0 {
				t.Errorf("stderr = %q, want nothing of forgectl's own", stderr)
			}
		})
	}
}

// Everything after the command's name is the command's, with or without `--`.
func TestSlotRun_LeavesTheCommandsFlagsAlone(t *testing.T) {
	for _, args := range [][]string{
		{"run", "--", "echo", "--json", "--help", "--max"},
		{"run", "echo", "--json", "--help", "--max"},
	} {
		cmd, stdout, stderr := slotCmd(t, t.TempDir(), args...)
		if got := exitOf(t, cmd.Run()); got != 0 || strings.TrimSpace(stdout.String()) != "--json --help --max" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, got, stdout, stderr)
		}
	}
}

func TestSlotRun_WaitsSaysSoAndRuns(t *testing.T) {
	state := t.TempDir()
	held := holdSlot(t, state)
	cmd, stdout, stderr := slotCmd(t, state, "run", "--max", "1", "--", "echo", "ran")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line := slot.New(filepath.Join(state, "forgectl"))
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		st, err := line.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Waiting) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the caller never joined the line")
		}
	}
	held.Release()
	if got := exitOf(t, cmd.Wait()); got != 0 || stdout.String() != "ran\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", got, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "waiting up to 30m0s") || !strings.Contains(lines[0], "longest running: go (pid ") ||
		!strings.Contains(lines[0], "in /work/a") || !strings.Contains(lines[1], "got a slot after") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestSlotRun_TimeoutExits75AndDoesNotRun(t *testing.T) {
	state := t.TempDir()
	holdSlot(t, state)
	cmd, stdout, stderr := slotCmd(t, state, "run", "--max", "1", "--wait", "100ms", "--", "echo", "ran")
	if got := exitOf(t, cmd.Run()); got != exitSlotTimeout || stdout.Len() != 0 || !strings.Contains(stderr.String(), "did not run") {
		t.Errorf("exit %d, stdout %q, stderr %q", got, stdout, stderr)
	}
}

// With --max 1 an inner run that queued for a slot of its own could never
// start. A stale FORGECTL_SLOT, though, must not skip the line.
//
// Mutations: drop the Holds check (the stale row runs); drop slotEnv from the
// command's environment (the nested row exits 75).
func TestSlotRun_NestedUsesTheOuterSlot(t *testing.T) {
	cmd, stdout, stderr := slotCmd(t, t.TempDir(), "run", "--max", "1", "--", builtBinPath, "slot", "run", "--max", "1", "--wait", "0", "--", "echo", "inner")
	if got := exitOf(t, cmd.Run()); got != 0 || stdout.String() != "inner\n" {
		t.Errorf("nested: exit %d, stdout %q, stderr %q", got, stdout, stderr)
	}

	state := t.TempDir()
	holdSlot(t, state)
	cmd, _, stderr = slotCmd(t, state, "run", "--max", "1", "--wait", "0", "--", "true")
	cmd.Env = append(cmd.Env, slotEnv+"=run-000000000009-1")
	if got := exitOf(t, cmd.Run()); got != exitSlotTimeout {
		t.Errorf("stale %s: exit %d, stderr %q", slotEnv, got, stderr)
	}
}

// A SIGTERM aimed at forgectl alone ends the command too, and the slot is held
// until it has ended. Mutation: drop the Signal call in startRelayed (the
// command runs on and the test times out).
func TestSlotRun_PassesSignalsOn(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			state := t.TempDir()
			ready := filepath.Join(t.TempDir(), "ready")
			cmd, stdout, stderr := slotCmd(t, state, "run", "--", "sh", "-c",
				`trap 'echo stopped; exit 9' TERM INT; : > "$0"; i=0; while [ $i -lt 400 ]; do sleep 0.05; i=$((i+1)); done`, ready)
			// A session of its own has no terminal, so nothing else delivers SIGINT.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the command never started; stderr %q", stderr)
				}
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if got := exitOf(t, cmd.Wait()); got != 9 || stdout.String() != "stopped\n" {
				t.Errorf("exit %d, stdout %q, stderr %q", got, stdout, stderr)
			}
		})
	}
}

func TestSlotLs(t *testing.T) {
	state := t.TempDir()
	cmd, stdout, _ := slotCmd(t, state, "ls", "--json")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if s := stdout.String(); !strings.Contains(s, `"running": []`) || !strings.Contains(s, `"waiting": []`) {
		t.Errorf("empty line = %s, want empty arrays", s)
	}

	holdSlot(t, state)
	cmd, stdout, _ = slotCmd(t, state, "ls", "--json")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	var got slotReport
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Running) != 1 || got.Running[0].PID != os.Getpid() || got.Running[0].Program != "go" || got.DefaultMax < 1 {
		t.Errorf("report = %+v", got)
	}

	cmd, stdout, _ = slotCmd(t, state, "ls")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if s := stdout.String(); !strings.HasPrefix(s, "1 running, 0 waiting") || !strings.Contains(s, "running  go (pid ") {
		t.Errorf("ls = %q", s)
	}
}

// A program name is another process's text: it must not reach the terminal raw.
func TestSlotWho_EscapesWhatOthersWrote(t *testing.T) {
	got := slotWho(slot.Entry{PID: 1, Program: "x\x1b[31m\n", Dir: "/a\nb"}, time.Now())
	if strings.ContainsAny(got, "\x1b\n") {
		t.Errorf("slotWho = %q", got)
	}
}

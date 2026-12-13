//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// watchLine returns the command on out's watch= line, without its
// "forgectl desk " prefix, as words.
func watchLine(t *testing.T, out string) (string, []string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if cmd, ok := strings.CutPrefix(line, "watch="); ok {
			rest, ok := strings.CutPrefix(cmd, "forgectl desk ")
			if !ok {
				t.Fatalf("watch= line %q does not start with forgectl desk", line)
			}
			return cmd, strings.Fields(rest)
		}
	}
	t.Fatalf("no watch= line in %q", out)
	return "", nil
}

// noTerminalShortDefault makes every watch run as an agent's would (no
// terminal on stdin) and shortens the default deadline such a watch gets to
// one second, so a test can wait past it.
func noTerminalShortDefault(t *testing.T) {
	t.Helper()
	prevTTY, prevStdin, prevDeadline := deskHasTerminal, deskStdinIsTerminal, deskWatchDefaultDeadline
	t.Cleanup(func() {
		deskHasTerminal, deskStdinIsTerminal, deskWatchDefaultDeadline = prevTTY, prevStdin, prevDeadline
	})
	deskHasTerminal = func() bool { return false }
	deskStdinIsTerminal = func() bool { return false }
	deskWatchDefaultDeadline = 1
}

// startWatch runs `desk ARGS` in the background and returns a channel that
// carries its error once it exits. The HERDR_* variables must already be
// blank (deskRun blanks them).
func startWatch(ctx context.Context, args []string) <-chan error {
	done := make(chan error, 1)
	go func() {
		cmd := newDeskCmd(module.Deps{Theme: theme.Default(), Runner: &exec.FakeRunner{}, SensitiveRunner: &exec.FakeSensitiveRunner{}})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		done <- cmd.ExecuteContext(ctx)
	}()
	return done
}

// approvalDelay is how long the operator "takes": past the one-second
// default deadline noTerminalShortDefault sets, so a watch bounded by it
// would already have exited 75.
const approvalDelay = 2500 * time.Millisecond

// waitWatch waits for a background watch to exit, failing the test if it
// does not within a generous bound.
func waitWatch(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("watch did not exit within 30s of the run ending")
		return nil
	}
}

// desk add --watch prints a watch= line whose command, run with no terminal
// on stdin, waits past the default deadline for however long the approval
// takes, then exits with the run's outcome: 0 for rc=0, 1 for another rc or
// a skip (CAM-2554).
func TestDeskAddWatch_WaitsForTheRunPastTheDefaultDeadline(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	noTerminalShortDefault(t)
	d := openTestDesk(t, dir)
	for _, tc := range []struct {
		name string
		end  func(name, sha string)
		exit int
	}{
		{"rc 0", func(name, sha string) { finishRun(t, d, name, sha, 0) }, 0},
		{"rc 3", func(name, sha string) { finishRun(t, d, name, sha, 3) }, 1},
		{"skipped", func(name, _ string) {
			if err := d.Skip(name, "not now"); err != nil {
				t.Fatal(err)
			}
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := deskRun(t, deskDeps(), "add", writeTemp(t, "wait.sh", "echo "+tc.name+"\n"),
				"--what", "a test item", "--why", "a test", "--watch")
			wantExit(t, err, 0)
			lines := strings.Split(strings.TrimSpace(out), "\n")
			name := strings.TrimPrefix(lines[0], "name=")
			sha := strings.TrimPrefix(lines[2], "sha256=")
			cmdline, args := watchLine(t, out)
			if want := "forgectl desk watch " + name + " --deadline 0"; cmdline != want {
				t.Fatalf("watch= %q, want %q", cmdline, want)
			}
			if last := lines[len(lines)-1]; last != "watch="+cmdline {
				t.Errorf("watch= is not the last line: %q", lines)
			}

			start := time.Now()
			done := startWatch(t.Context(), args)
			select {
			case err := <-done:
				t.Fatalf("watch exited before the run (after %v): %v", time.Since(start), err)
			case <-time.After(approvalDelay):
			}
			tc.end(name, sha)
			wantExit(t, waitWatch(t, done), tc.exit)
		})
	}
}

// Without --watch, add prints no watch= line and its JSON no watch field;
// with it, the JSON carries the command, and --dir goes into it so the watch
// names the same desk.
func TestDeskAddWatch_LineAndJSON(t *testing.T) {
	newDeskDir(t)
	out, _, err := deskRun(t, deskDeps(), "add", writeTemp(t, "a.sh", "echo a\n"), "--what", "a", "--why", "a test")
	wantExit(t, err, 0)
	if strings.Contains(out, "watch=") {
		t.Errorf("add without --watch printed a watch= line: %q", out)
	}
	out, _, err = deskRun(t, deskDeps(), "add", writeTemp(t, "b.sh", "echo b\n"), "--what", "b", "--why", "a test", "--json")
	wantExit(t, err, 0)
	if strings.Contains(out, `"watch"`) {
		t.Errorf("add --json without --watch has a watch field: %s", out)
	}

	other := filepath.Join(t.TempDir(), "other desk")
	out, _, err = deskRun(t, deskDeps(), "add", writeTemp(t, "c.sh", "echo c\n"), "--what", "c", "--why", "a test", "--watch", "--json", "--dir", other)
	wantExit(t, err, 0)
	var a deskAddJSON
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatal(err)
	}
	if want := "forgectl desk watch " + a.Name + " --deadline 0 --dir '" + other + "'"; a.Watch != want {
		t.Errorf("watch = %q, want %q", a.Watch, want)
	}

	// A --dir no watch= line could name is refused before anything is queued.
	bad := filepath.Join(t.TempDir(), "bad\ndesk")
	_, _, err = deskRun(t, deskDeps(), "add", writeTemp(t, "d.sh", "echo d\n"), "--what", "d", "--why", "a test", "--watch", "--dir", bad)
	wantExit(t, err, deskExitUsage)
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Errorf("a refused add created the desk: %v", err)
	}
}

// desk ask --watch prints a watch= line with --deadline 0 whose watch, with
// no terminal on stdin, waits past the default deadline until the ask is
// answered and exits 0; without --watch the line keeps the default deadline
// (CAM-2554).
func TestDeskAskWatch_WaitsForTheAnswerPastTheDefaultDeadline(t *testing.T) {
	fastWatch(t)
	newDeskDir(t)
	noTerminalShortDefault(t)

	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "Plain ask")
	wantExit(t, err, 0)
	id := askID(t, out)
	if cmdline, _ := watchLine(t, out); cmdline != "forgectl desk watch --responses "+id+" --deadline 1" {
		t.Errorf("ask without --watch: watch= %q", cmdline)
	}

	out, _, err = deskRun(t, deskDeps(), "ask", "--title", "Watched ask", "--watch", "--json")
	wantExit(t, err, 0)
	var j struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Watch string `json:"watch"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatal(err)
	}
	if j.Title != "Watched ask" || j.Watch != "forgectl desk watch --responses "+j.ID+" --deadline 0" {
		t.Errorf("ask --watch --json = %s", out)
	}

	out, _, err = deskRun(t, deskDeps(), "ask", "--title", "Approve it", "--watch")
	wantExit(t, err, 0)
	id = askID(t, out)
	cmdline, args := watchLine(t, out)
	if want := "forgectl desk watch --responses " + id + " --deadline 0"; cmdline != want {
		t.Fatalf("watch= %q, want %q", cmdline, want)
	}
	start := time.Now()
	done := startWatch(t.Context(), args)
	select {
	case err := <-done:
		t.Fatalf("watch exited before the answer (after %v): %v", time.Since(start), err)
	case <-time.After(approvalDelay):
	}
	_, _, err = deskRun(t, deskDeps(), "respond", id, "done")
	wantExit(t, err, 0)
	wantExit(t, waitWatch(t, done), 0)
}

// runInterrupted runs `desk ARGS` until ctx's one-second timeout interrupts it
// and returns its stdout and error. The HERDR_* variables must already be
// blank (deskRun blanks them).
func runInterrupted(t *testing.T, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	cmd := newDeskCmd(module.Deps{Theme: theme.Default(), Runner: &exec.FakeRunner{}, SensitiveRunner: &exec.FakeSensitiveRunner{}})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return out.String(), err
}

// A --deadline 0 watch that is interrupted prints a resume= line that keeps
// --deadline 0, so the resumed watch, with no terminal, does not fall back to
// the default bound. A watch at a terminal with no --deadline still prints
// none.
func TestDeskWatch_ResumeKeepsDeadlineZero(t *testing.T) {
	fastWatch(t)
	newDeskDir(t)
	noTerminalShortDefault(t)
	name, _ := queueItem(t, "wait.sh", "true\n")
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "Wait")
	wantExit(t, err, 0)
	id := askID(t, out)

	out, err = runInterrupted(t, "watch", name, "--deadline", "0")
	wantExit(t, err, deskExitInterrupted)
	if want := "resume=forgectl desk watch " + name + " --skip 0 --deadline 0\n"; out != want {
		t.Errorf("run watch: output = %q, want %q", out, want)
	}
	out, err = runInterrupted(t, "watch", "--responses", id, "--deadline", "0")
	wantExit(t, err, deskExitInterrupted)
	if !strings.HasPrefix(out, "resume=forgectl desk watch --responses "+id+" --since ") || !strings.HasSuffix(out, " --deadline 0\n") {
		t.Errorf("responses watch: output = %q, want a resume= line ending in --deadline 0", out)
	}

	deskStdinIsTerminal = func() bool { return true }
	out, err = runInterrupted(t, "watch", name)
	wantExit(t, err, deskExitInterrupted)
	if want := "resume=forgectl desk watch " + name + " --skip 0\n"; out != want {
		t.Errorf("terminal watch: output = %q, want %q", out, want)
	}
	out, err = runInterrupted(t, "watch", "--responses", id)
	wantExit(t, err, deskExitInterrupted)
	if strings.Contains(out, "--deadline") {
		t.Errorf("terminal responses watch: output = %q, want no --deadline", out)
	}
}

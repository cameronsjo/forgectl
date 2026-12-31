// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
	"github.com/cameronsjo/forgectl/internal/tui"
	"github.com/cameronsjo/forgectl/internal/workstate"
)

// deskRun runs `desk ARGS` against a fresh command tree and returns stdout,
// stderr and the error (ExitCode(err) is the process exit code).
func deskRun(t *testing.T, deps module.Deps, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := deskRunTo(t, deps, &out, &errOut, args...)
	return out.String(), errOut.String(), err
}

// deskRunTo is deskRun with the writers given. It never lets a test reach a
// real herdr: both runners must be fakes, and the herdr session variables a
// test process may inherit from a herdr pane are blanked, so a layout test
// that forgets its stub is refused rather than splitting a live tab.
func deskRunTo(t *testing.T, deps module.Deps, out, errOut io.Writer, args ...string) error {
	t.Helper()
	if deps.Runner == nil {
		deps.Runner = &exec.FakeRunner{}
	}
	if deps.SensitiveRunner == nil {
		deps.SensitiveRunner = &exec.FakeSensitiveRunner{}
	}
	if _, ok := deps.Runner.(*exec.FakeRunner); !ok {
		t.Fatalf("desk tests must use exec.FakeRunner, got %T", deps.Runner)
	}
	if _, ok := deps.SensitiveRunner.(*exec.FakeSensitiveRunner); !ok {
		t.Fatalf("desk tests must use exec.FakeSensitiveRunner, got %T", deps.SensitiveRunner)
	}
	for _, k := range []string{"HERDR_ENV", "HERDR_SOCKET_PATH", "HERDR_PANE_ID"} {
		t.Setenv(k, "")
	}
	cmd := newDeskCmd(deps)
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	cmd.SetArgs(args)
	return cmd.ExecuteContext(t.Context())
}

func deskDeps() module.Deps { return module.Deps{Theme: theme.Default()} }

// newDeskDir is an empty desk directory; DESK_DIR names it, so commands run
// without --dir resolve to it.
func newDeskDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "desk")
	stubDeskEnv(t, map[string]string{"DESK_DIR": dir})
	return dir
}

func stubDeskEnv(t *testing.T, env map[string]string) {
	t.Helper()
	prevGet, prevHome := deskGetenv, deskUserHome
	deskGetenv = func(k string) string { return env[k] }
	deskUserHome = func() (string, error) { return "/home/nobody", nil }
	t.Cleanup(func() { deskGetenv, deskUserHome = prevGet, prevHome })
}

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func openTestDesk(t *testing.T, dir string) *desk.Desk {
	t.Helper()
	d, err := desk.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// queueItem adds a script through the CLI and returns its name and hash. It
// passes --allow-duplicate: tests queue several items with one filler body and
// need each to be its own item; duplicate detection has its own tests.
func queueItem(t *testing.T, file, body string) (name, sha string) {
	t.Helper()
	out, _, err := deskRun(t, deskDeps(), "add", writeTemp(t, file, body), "--what", "a test item", "--why", "a test", "--json", "--allow-duplicate")
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	var a deskAddJSON
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatalf("add --json: %v\n%s", err, out)
	}
	return a.Name, a.SHA256
}

// finishRun claims name and records a run that ended with rc, in process.
func finishRun(t *testing.T, d *desk.Desk, name, sha string, rc int) {
	t.Helper()
	run := startRun(t, d, name, sha, os.Getpid())
	if err := run.Finish(rc, "exit"); err != nil {
		t.Fatal(err)
	}
}

func startRun(t *testing.T, d *desk.Desk, name, sha string, pid int) *desk.Run {
	t.Helper()
	if _, err := d.Scan(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Claim(name, sha); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	run, err := d.BeginRun(name, pid)
	if err != nil {
		t.Fatalf("BeginRun: %v", err)
	}
	return run
}

// markLost claims name and records a dead process as its owner, the way a
// supervisor that was killed leaves it: no lock held, no RUN-END.
func markLost(t *testing.T, d *desk.Desk, dir, name, sha string) {
	t.Helper()
	if _, err := d.Scan(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Claim(name, sha); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	p := filepath.Join(dir, desk.DirRunning, name+".meta.json")
	data, err := os.ReadFile(p) //nolint:gosec // G304: a test desk under t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	var m desk.Meta
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m.PID = deadPID(t)
	if data, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func deadPID(t *testing.T) int {
	t.Helper()
	p, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "exit 0"}, &os.ProcAttr{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	return p.Pid
}

func wantExit(t *testing.T, err error, code int) {
	t.Helper()
	got := 0
	if err != nil {
		got = ExitCode(err)
	}
	if got != code {
		t.Fatalf("exit = %d (err %v), want %d", got, err, code)
	}
}

func jsonKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, raw)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestDeskAdd_RefusesMissingOrEmptyWhatAndWhy(t *testing.T) {
	dir := newDeskDir(t)
	src := writeTemp(t, "x.sh", "echo hi\n")
	for _, args := range [][]string{
		{"add", src, "--why", "y"},
		{"add", src, "--what", "   ", "--why", "y"},
		{"add", src, "--what", "w"},
		{"add", src, "--what", "w", "--why", ""},
	} {
		_, _, err := deskRun(t, deskDeps(), args...)
		wantExit(t, err, deskExitUsage)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused add touched the desk dir: %v", err)
	}
}

func TestDeskAdd_PrintsNameAndHash(t *testing.T) {
	newDeskDir(t)
	out, _, err := deskRun(t, deskDeps(), "add", writeTemp(t, "merge.sh", "#!/bin/bash\necho hi\n"), "--what", "merge it", "--why", "you own merges")
	wantExit(t, err, 0)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || lines[0] != "name=01-merge" || lines[1] != "kind=script" || !sha256Re.MatchString(strings.TrimPrefix(lines[2], "sha256=")) || lines[3] != "duplicate=false" {
		t.Fatalf("output = %q", out)
	}
	name, sha := queueItem(t, "second.sh", "echo two\n")
	if name != "02-second" || !sha256Re.MatchString(sha) {
		t.Errorf("second add = %s %s", name, sha)
	}
}

func TestDeskAdd_JSONContract(t *testing.T) {
	newDeskDir(t)
	out, _, err := deskRun(t, deskDeps(), "add", writeTemp(t, "a.sh", "echo a\n"), "--what", "w", "--why", "y", "--json")
	wantExit(t, err, 0)
	if got, want := jsonKeys(t, []byte(out)), []string{"duplicate", "kind", "name", "path", "sha256", "signal", "warnings"}; !reflect.DeepEqual(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

func TestDeskAdd_Stdin(t *testing.T) {
	newDeskDir(t)
	prevIn, prevTTY := deskStdin, deskStdinIsTerminal
	t.Cleanup(func() { deskStdin, deskStdinIsTerminal = prevIn, prevTTY })
	deskStdinIsTerminal = func() bool { return false }

	deskStdin = strings.NewReader("echo from stdin\n")
	out, _, err := deskRun(t, deskDeps(), "add", "-", "--name", "piped.sh", "--what", "w", "--why", "y")
	wantExit(t, err, 0)
	if !strings.HasPrefix(out, "name=01-piped\n") {
		t.Errorf("output = %q", out)
	}
	for _, args := range [][]string{
		{"add", "-", "--what", "w", "--why", "y"},                                         // no --name
		{"add", "-", "--name", "../x.sh", "--what", "w", "--why", "y"},                    // a path
		{"add", writeTemp(t, "f.sh", "x"), "--name", "f.sh", "--what", "w", "--why", "y"}, // --name without stdin
	} {
		_, _, err := deskRun(t, deskDeps(), args...)
		wantExit(t, err, deskExitUsage)
	}
	deskStdinIsTerminal = func() bool { return true }
	_, _, err = deskRun(t, deskDeps(), "add", "-", "--name", "t.sh", "--what", "w", "--why", "y")
	wantExit(t, err, deskExitUsage)
}

func TestDeskAdd_ManifestIsPlannedFirst(t *testing.T) {
	dir := newDeskDir(t)
	_, errOut, err := deskRun(t, deskDeps(), "add", writeTemp(t, "b.manifest", "a -- echo $OUT_b_k\nb -- true\n"), "--what", "w", "--why", "y")
	wantExit(t, err, 0)
	if !strings.Contains(errOut, "warning: a uses OUT_b_k but b is not an ancestor") {
		t.Errorf("stderr = %q, want the planner's warning", errOut)
	}
	_, _, err = deskRun(t, deskDeps(), "add", writeTemp(t, "cyc.manifest", "a after=b -- true\nb after=a -- true\n"), "--what", "w", "--why", "y")
	wantExit(t, err, 1)
	entries, _ := os.ReadDir(filepath.Join(dir, desk.DirPending))
	for _, e := range entries {
		if strings.Contains(e.Name(), "cyc") {
			t.Errorf("a manifest with a cycle was queued: %s", e.Name())
		}
	}
}

func TestDeskAdd_TTYStdinRedirectIsAWarning(t *testing.T) {
	newDeskDir(t)
	src := writeTemp(t, "login.sh", "#!/bin/bash\nbun login < /dev/tty\n")
	out, errOut, err := deskRun(t, deskDeps(), "add", src, "--what", "w", "--why", "y", "--tty")
	wantExit(t, err, 0)
	if !strings.HasPrefix(out, "name=01-login\n") {
		t.Errorf("stdout = %q, want the item queued", out)
	}
	if want := "warning: line 2 redirects stdin from /dev/tty"; strings.Count(errOut, want) != 1 {
		t.Errorf("stderr = %q, want %q once", errOut, want)
	}
}

func TestDeskPlan(t *testing.T) {
	newDeskDir(t)
	src := writeTemp(t, "demo.manifest", "a -- echo k=v >> \"$STEP_OUT\"\nb -- true\nc after=a -- echo $OUT_a_k $OUT_b_x\n")
	out, _, err := deskRun(t, deskDeps(), "plan", src)
	wantExit(t, err, 0)
	for _, want := range []string{"name=demo.manifest\n", "steps=3\n", "order=a,b -> c\n", "warning: c uses OUT_b_x"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan output %q lacks %q", out, want)
		}
	}
	if !regexp.MustCompile(`(?m)^sha256=[0-9a-f]{64}$`).MatchString(out) {
		t.Errorf("plan output %q has no full sha256 line", out)
	}

	name, _ := queueItemManifest(t, "q.manifest", "x -- true\ny after=x -- true\n")
	out, _, err = deskRun(t, deskDeps(), "plan", name, "--json")
	wantExit(t, err, 0)
	if got, want := jsonKeys(t, []byte(out)), []string{"name", "order", "sha256", "steps", "warnings", "waves"}; !reflect.DeepEqual(got, want) {
		t.Errorf("plan --json keys = %v, want %v", got, want)
	}
	var plan deskPlanJSON
	if err := json.Unmarshal([]byte(out), &plan); err != nil || plan.Order != "x -> y" || len(plan.Steps) != 2 || plan.Steps[1].After[0] != "x" {
		t.Errorf("plan --json = %s (%v)", out, err)
	}

	script, _ := queueItem(t, "s.sh", "true\n")
	_, _, err = deskRun(t, deskDeps(), "plan", script)
	wantExit(t, err, 1)
	_, _, err = deskRun(t, deskDeps(), "plan", "99-nothing")
	wantExit(t, err, 1)
}

func queueItemManifest(t *testing.T, file, body string) (string, string) {
	t.Helper()
	return queueItem(t, file, body)
}

func TestDeskStatus(t *testing.T) {
	dir := newDeskDir(t)
	waiting, sha := queueItem(t, "wait.sh", "echo wait\n")
	done, doneSHA := queueItem(t, "done.sh", "echo done\n")
	finishRun(t, openTestDesk(t, dir), done, doneSHA, 3)

	out, _, err := deskRun(t, deskDeps(), "status")
	wantExit(t, err, 0)
	if !strings.Contains(out, ": 1 waiting, 0 running, 1 done, 0 skipped\n") {
		t.Errorf("status header: %q", out)
	}
	if !regexp.MustCompile(`(?m)^waiting  ` + waiting + `  age=\d+s  sha256=` + sha[:12] + `  what="a test item"$`).MatchString(out) {
		t.Errorf("status lacks the waiting line: %q", out)
	}
	if !regexp.MustCompile(`(?m)^done     ` + done + `  age=\d+s  exit=3  took=\d+s$`).MatchString(out) {
		t.Errorf("status lacks the done line: %q", out)
	}

	out, _, err = deskRun(t, deskDeps(), "status", "--json")
	wantExit(t, err, 0)
	if got, want := jsonKeys(t, []byte(out)), []string{"dir", "done", "found", "pending", "running", "skipped", "taken"}; !reflect.DeepEqual(got, want) {
		t.Errorf("status --json keys = %v, want %v", got, want)
	}
	var snap deskStatusJSON
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Pending) != 1 || snap.Pending[0].SHA256 != sha || len(snap.Done) != 1 || snap.Done[0].ExitCode == nil || *snap.Done[0].ExitCode != 3 {
		t.Errorf("status --json = %+v", snap)
	}
	// A done item that exited 3 did not meet its goal: it is blocked on the
	// operator, not resolved.
	if len(snap.Pending) == 1 && snap.Pending[0].Work != (workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "approve or skip"}) {
		t.Errorf("waiting item work = %+v", snap.Pending[0].Work)
	}
	if len(snap.Done) == 1 && snap.Done[0].Work != (workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "failed: exit 3"}) {
		t.Errorf("done item work = %+v", snap.Done[0].Work)
	}

	out, _, err = deskRun(t, deskDeps(), "status", waiting)
	wantExit(t, err, 0)
	for _, want := range []string{"name=" + waiting + "\n", "state=waiting\n", "sha256=" + sha + "\n", "what=a test item\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("detail %q lacks %q", out, want)
		}
	}
	out, _, err = deskRun(t, deskDeps(), "status", done, "--json")
	wantExit(t, err, 0)
	if got, want := jsonKeys(t, []byte(out)), []string{"events", "events_exists", "hash_matches", "item", "log", "output", "output_cut", "output_utf8", "record", "script", "script_hidden_runes", "script_sha256", "script_utf8", "staged", "steps", "summary"}; !reflect.DeepEqual(got, want) {
		t.Errorf("detail --json keys = %v, want %v", got, want)
	}
	_, _, err = deskRun(t, deskDeps(), "status", "77-missing")
	wantExit(t, err, 1)
	_, _, err = deskRun(t, deskDeps(), "status", "not a name")
	wantExit(t, err, deskExitUsage)
}

func fastWatch(t *testing.T) {
	t.Helper()
	prev := deskWatchInterval
	deskWatchInterval = 20 * time.Millisecond
	t.Cleanup(func() { deskWatchInterval = prev })
}

func TestDeskWatch_ExitsWithTheRun(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	d := openTestDesk(t, dir)
	for _, tc := range []struct {
		rc, exit int
	}{{0, 0}, {3, 1}} {
		name, sha := queueItem(t, "run.sh", "true\n")
		finishRun(t, d, name, sha, tc.rc)
		out, _, err := deskRun(t, deskDeps(), "watch", name)
		wantExit(t, err, tc.exit)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "RUN-START id="+name) || !strings.HasPrefix(lines[1], "RUN-END rc=") {
			t.Errorf("rc %d: lines %q", tc.rc, lines)
		}
		// Resumed past RUN-END, the recorded exit is still the outcome.
		out, _, err = deskRun(t, deskDeps(), "watch", name, "--skip", "2")
		wantExit(t, err, tc.exit)
		if out != "" {
			t.Errorf("resumed watch printed %q", out)
		}
	}
}

func TestDeskWatch_RunLostExits1(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	name, sha := queueItem(t, "lost.sh", "true\n")
	markLost(t, openTestDesk(t, dir), dir, name, sha)
	out, _, err := deskRun(t, deskDeps(), "watch", name)
	wantExit(t, err, 1)
	if !strings.Contains(out, "RUN-LOST id="+name) {
		t.Errorf("output %q lacks RUN-LOST", out)
	}
}

func TestDeskWatch_DeadlineExits75WithAResumeLine(t *testing.T) {
	fastWatch(t)
	newDeskDir(t)
	name, _ := queueItem(t, "wait.sh", "true\n")
	start := time.Now()
	out, _, err := deskRun(t, deskDeps(), "watch", name, "--deadline", "1")
	wantExit(t, err, deskExitTempFail)
	if time.Since(start) > 10*time.Second {
		t.Errorf("watch took %v", time.Since(start))
	}
	if want := "resume=forgectl desk watch " + name + " --skip 0 --deadline 1\n"; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestDeskWatch_SkippedAndMissing(t *testing.T) {
	fastWatch(t)
	newDeskDir(t)
	name, _ := queueItem(t, "skip.sh", "true\n")
	_, _, err := deskRun(t, deskDeps(), "skip", name, "--reason", "not now")
	wantExit(t, err, 0)
	_, _, err = deskRun(t, deskDeps(), "watch", name)
	wantExit(t, err, 1)
	_, _, err = deskRun(t, deskDeps(), "watch", "55-none")
	wantExit(t, err, 1)
	_, _, err = deskRun(t, deskDeps(), "watch", "bad name")
	wantExit(t, err, deskExitUsage)
	_, _, err = deskRun(t, deskDeps(), "watch", name, "--deadline", "-1")
	wantExit(t, err, deskExitUsage)
}

// bareCobraError is what a bare cobra command, as these tests run, prints for
// an error with no text. The binary's error handler prints nothing for it.
const bareCobraError = "Error: \n"

// watch NAME --json prints desk run's verdict object and no event lines, with
// the exit codes of the text form and nothing on stderr (forgectl#1095).
func TestDeskWatch_JSONVerdict(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	d := openTestDesk(t, dir)
	passed, passedSHA := queueItem(t, "pass.sh", "true\n")
	finishRun(t, d, passed, passedSHA, 0)
	failed, failedSHA := queueItem(t, "fail.sh", "exit 3\n")
	finishRun(t, d, failed, failedSHA, 3)
	lost, lostSHA := queueItem(t, "lost.sh", "echo lost\n")
	markLost(t, d, dir, lost, lostSHA)
	skipped, _ := queueItem(t, "skip.sh", "echo skip\n")
	if err := d.Skip(skipped, "not now"); err != nil {
		t.Fatal(err)
	}
	waiting, _ := queueItem(t, "wait.sh", "echo wait\n")
	for _, tc := range []struct {
		name, outcome, rc, resume string
		exit                      int
	}{
		{passed, "finished", "0", "", 0},
		{failed, "finished", "3", "", 1},
		{lost, "lost", "null", "", 1},
		{skipped, "skipped", "null", "", 1},
		{"55-none", "not_found", "null", "", 1},
		{waiting, "running", "null", "forgectl desk watch " + waiting + " --skip 0 --deadline 1 --json", deskExitTempFail},
	} {
		out, stderr, err := deskRun(t, deskDeps(), "watch", tc.name, "--json", "--deadline", "1")
		wantExit(t, err, tc.exit)
		if err != nil && err.Error() != "" {
			t.Errorf("%s: error %q would print after the verdict", tc.outcome, err)
		}
		if stderr = strings.TrimSuffix(stderr, bareCobraError); stderr != "" {
			t.Errorf("%s: stderr %q", tc.outcome, stderr)
		}
		var v struct {
			Outcome, Resume string
			RC              json.RawMessage
			Detail          *deskDetailJSON
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%s: stdout is not one JSON object: %v\n%s", tc.outcome, err, out)
		}
		if v.Outcome != tc.outcome || string(v.RC) != tc.rc || v.Resume != tc.resume {
			t.Errorf("%s: got outcome %q rc %s resume %q, want rc %s resume %q", tc.outcome, v.Outcome, v.RC, v.Resume, tc.rc, tc.resume)
		}
		if tc.outcome == "not_found" {
			if v.Detail != nil {
				t.Errorf("not_found: detail %+v, want null", v.Detail)
			}
		} else if v.Detail == nil || v.Detail.Item.Name != tc.name {
			t.Errorf("%s: detail %+v, want item %s", tc.outcome, v.Detail, tc.name)
		}
	}

	_, _, err := deskRun(t, deskDeps(), "watch", "--responses", "--json", "--deadline", "1")
	wantExit(t, err, deskExitUsage)
}

// An interrupted or unread watch --json has no verdict on stdout; its one
// stderr object carries the resume command.
func TestDeskWatch_JSONFailureCarriesResume(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	waiting, _ := queueItem(t, "wait.sh", "true\n")
	passed, sha := queueItem(t, "pass.sh", "echo pass\n")
	finishRun(t, openTestDesk(t, dir), passed, sha, 0)
	check := func(stderr []byte, resume string) {
		t.Helper()
		stderr = bytes.TrimSuffix(stderr, []byte(bareCobraError))
		var obj deskRunFailureJSON
		if err := json.Unmarshal(stderr, &obj); err != nil {
			t.Fatalf("stderr is not one JSON object: %v\n%s", err, stderr)
		}
		if obj.Code != jsonCodeFailed || obj.Error == "" || obj.Resume != resume {
			t.Errorf("failure %+v, want code failed and resume %q", obj, resume)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	cmd := newDeskCmd(module.Deps{Theme: theme.Default(), Runner: &exec.FakeRunner{}, SensitiveRunner: &exec.FakeSensitiveRunner{}})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"watch", waiting, "--json", "--deadline", "0"})
	wantExit(t, cmd.ExecuteContext(ctx), deskExitInterrupted)
	if out.Len() != 0 {
		t.Errorf("interrupted: stdout %q", out.String())
	}
	check(errOut.Bytes(), "forgectl desk watch "+waiting+" --skip 0 --deadline 0 --json")

	pr, pw := io.Pipe()
	_ = pr.Close()
	errOut.Reset()
	wantExit(t, deskRunTo(t, deskDeps(), pw, &errOut, "watch", passed, "--json", "--deadline", "0"), deskExitBrokenPipe)
	check(errOut.Bytes(), "forgectl desk watch "+passed+" --skip 2 --deadline 0 --json")
}

// deskWatchHelperEnv makes the test binary run one desk command as a child
// process, with the real stdout: the args are its JSON value.
const deskWatchHelperEnv = "FORGECTL_DESK_CLI_HELPER"

func TestDeskCLIHelperProcess(t *testing.T) {
	raw := os.Getenv(deskWatchHelperEnv)
	if raw == "" {
		t.Skip("runs only as a child of a desk CLI test")
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	err := deskRunTo(t, deskDeps(), os.Stdout, os.Stderr, args...)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(ExitCode(err))
	}
	os.Exit(0)
}

// A watch whose reader closed the pipe stops at once with 141 and names the
// resume point on stderr, even though the run it watches is still going.
// The child writes to a real closed pipe on fd 1, the case where Go would
// otherwise kill it with SIGPIPE before it said anything.
func TestDeskWatch_ClosedPipeExits141(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "live.sh", "true\n")
	run := startRun(t, openTestDesk(t, dir), name, sha, os.Getpid())
	t.Cleanup(func() { _ = run.Finish(0, "ok") })

	args, err := json.Marshal([]string{"watch", "--dir", dir, name})
	if err != nil {
		t.Fatal(err)
	}
	// The waits below are on events (the first line, the exit). This context
	// only stops a hung child. A re-exec of the test binary on a loaded host
	// has taken over 20 s to print its first line (#1120), so the bound is
	// generous.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := reExecTest(ctx, "TestDeskCLIHelperProcess", deskWatchHelperEnv+"="+string(args))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	first, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.HasPrefix(first, "RUN-START id="+name) {
		t.Fatalf("first line %q, %v", first, err)
	}
	if err := stdout.Close(); err != nil { // the monitor goes away
		t.Fatal(err)
	}
	if err := run.Events.Emit("STEP-WARN id=x msg=after the reader left"); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var ee *osexec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("wait = %v, want an exit status", err)
	}
	if got := ee.ExitCode(); got != deskExitBrokenPipe {
		t.Fatalf("exit = %d (%v), want %d; stderr %q", got, ee, deskExitBrokenPipe, stderr.String())
	}
	if want := "resume with forgectl desk watch " + name + " --skip 1"; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want %q", stderr.String(), want)
	}
}

// A FIFO given to add or plan is refused at once, never read (a blocking
// read would hang the agent's tool call).
func TestDeskAddAndPlanRefuseAFIFO(t *testing.T) {
	newDeskDir(t)
	tmp := t.TempDir()
	for _, f := range []string{"pipe.sh", "pipe.manifest"} {
		if err := syscall.Mkfifo(filepath.Join(tmp, f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"add", filepath.Join(tmp, "pipe.sh"), "--what", "w", "--why", "y"},
		{"plan", filepath.Join(tmp, "pipe.manifest")},
	} {
		done := make(chan error, 1)
		go func() { _, _, err := deskRun(t, deskDeps(), args...); done <- err }()
		select {
		case err := <-done:
			wantExit(t, err, 1)
			if !errors.Is(err, desk.ErrRefused) {
				t.Errorf("%v: err = %v, want ErrRefused", args, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v hung on a FIFO", args)
		}
	}
}

// Text that becomes a script header or a skip note is plain: a control or
// bidi character exits 2, CR included.
func TestDeskFlagTextRefusesControls(t *testing.T) {
	newDeskDir(t)
	src := writeTemp(t, "x.sh", "true\n")
	for _, bad := range []string{"a\x1b[31mred", "a\rb", "a\nb", "a\u0085b", "a\u202eb"} {
		_, _, err := deskRun(t, deskDeps(), "add", src, "--what", bad, "--why", "y")
		wantExit(t, err, deskExitUsage)
		_, _, err = deskRun(t, deskDeps(), "add", src, "--what", "w", "--why", bad)
		wantExit(t, err, deskExitUsage)
	}
	name, _ := queueItem(t, "s.sh", "true\n")
	_, _, err := deskRun(t, deskDeps(), "skip", name, "--reason", "x\x1b]0;t\a")
	wantExit(t, err, deskExitUsage)
}

// A --dir that cannot be one shell word is refused before the watch starts,
// rather than dropped from the resume= line.
func TestDeskWatch_RefusesADirItCannotResume(t *testing.T) {
	stubDeskEnv(t, map[string]string{})
	_, _, err := deskRun(t, deskDeps(), "watch", "01-x", "--dir", filepath.Join(t.TempDir(), "desk\x01e"), "--deadline", "1")
	wantExit(t, err, deskExitUsage)
	if !strings.Contains(err.Error(), "resume= line") {
		t.Errorf("err = %v", err)
	}
}

// The review's probe: a meta file whose sha256 carries a terminal escape.
// readMeta refuses it, so `desk status` never prints it, in the list or the
// detail, whether the item is pending or skipped.
func TestDeskStatus_EscapeInSHAIsNeverPrinted(t *testing.T) {
	dir := newDeskDir(t)
	openTestDesk(t, dir) // lay out the protocol dirs
	hostile := `{"sha256":"\u001b]0;PWNED\u0007` + strings.Repeat("a", 40) + `","kind":"script"}`
	for _, sub := range []string{desk.DirPending, desk.DirSkipped} {
		name := map[string]string{desk.DirPending: "01-evil", desk.DirSkipped: "02-evil"}[sub]
		if err := os.WriteFile(filepath.Join(dir, sub, name+".sh"), []byte("# WHAT: x\n# WHY: y\ntrue\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sub, name+".meta.json"), []byte(hostile), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"status"}, {"status", "01-evil"}, {"status", "02-evil"}, {"status", "--json"}} {
		out, _, err := deskRun(t, deskDeps(), args...)
		wantExit(t, err, 0)
		if strings.ContainsAny(out, "\x1b\a") || strings.Contains(out, "PWNED") {
			t.Errorf("%v printed the hostile hash: %q", args, out)
		}
	}
	out, _, _ := deskRun(t, deskDeps(), "status", "01-evil")
	if !strings.Contains(out, "state=refused\n") || !strings.Contains(out, "refusal=its meta's sha256 is not 64 lowercase hex characters\n") {
		t.Errorf("the item with the hostile meta should read as refused: %q", out)
	}
}

// A legacy done/: 40 protocol logs with an exit, and four old logs whose
// names have no NN- number. status and the frame show all 44, the four as no
// exit recorded; the verbs that act on an item refuse the legacy names.
func TestDeskLegacyDoneNames(t *testing.T) {
	dir := newDeskDir(t)
	openTestDesk(t, dir)
	done := filepath.Join(dir, desk.DirDone)
	for i := 1; i <= 40; i++ {
		if err := os.WriteFile(filepath.Join(done, fmt.Sprintf("%02d-job.log", i)), []byte("EXIT=0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	legacy := []string{"07b-cleanup", "operator-grow", "nightly-t4-grow", "host.restart_x"}
	for _, n := range legacy {
		if err := os.WriteFile(filepath.Join(done, n+".log"), []byte("ran\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	out, _, err := deskRun(t, deskDeps(), "status", "--json")
	wantExit(t, err, 0)
	var snap deskStatusJSON
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	legacyRows := 0
	for _, it := range snap.Done {
		if it.Legacy {
			legacyRows++
			if it.Number != nil || it.ExitCode != nil {
				t.Errorf("%s: number %v exit %v, want both null", it.Name, it.Number, it.ExitCode)
			}
		}
	}
	if len(snap.Done) != 44 || legacyRows != 4 {
		t.Fatalf("status --json: %d done, %d legacy; want 44 and 4", len(snap.Done), legacyRows)
	}

	stubDeskEnv(t, map[string]string{"DESK_DIR": dir, "COLUMNS": "100", "LINES": "200"})
	frame, _, err := deskRun(t, deskDeps(), "--frame")
	wantExit(t, err, 0)
	rows := 0 // timeline entries: "│ ended with no exit recorded"
	for _, l := range strings.Split(frame, "\n") {
		if strings.Contains(l, "ended with no exit recorded") {
			rows++
		}
	}
	if rows != 4 {
		t.Errorf("the timeline shows %d no-exit rows, want 4:\n%s", rows, frame)
	}
	for _, n := range []string{"07b-cleanup", "operator-grow"} {
		if !strings.Contains(frame, n) {
			t.Errorf("the frame does not show %s whole:\n%s", n, frame)
		}
	}

	for _, args := range [][]string{
		{"watch", "07b-cleanup"},
		{"skip", "operator-grow", "--reason", "x"},
		{"status", "07b-cleanup"},
		{"_supervise", "--sha", strings.Repeat("0", 64), "--kind", "script", "operator-grow"},
	} {
		_, _, err := deskRun(t, deskDeps(), args...)
		if err == nil {
			t.Errorf("%v accepted a legacy name", args)
		}
	}
}

func TestDeskSkip(t *testing.T) {
	dir := newDeskDir(t)
	d := openTestDesk(t, dir)
	waiting, _ := queueItem(t, "w.sh", "true\n")
	_, _, err := deskRun(t, deskDeps(), "skip", waiting)
	wantExit(t, err, deskExitUsage)
	out, _, err := deskRun(t, deskDeps(), "skip", waiting, "--reason", "superseded by 03")
	wantExit(t, err, 0)
	if out != "skipped="+waiting+" reason=operator note=\"superseded by 03\"\n" {
		t.Errorf("output = %q", out)
	}

	lost, lostSHA := queueItem(t, "l.sh", "true\n")
	markLost(t, d, dir, lost, lostSHA)
	out, _, err = deskRun(t, deskDeps(), "skip", lost, "--reason", "supervisor died")
	wantExit(t, err, 0)
	if out != "skipped="+lost+" reason=lost note=\"supervisor died\"\n" {
		t.Errorf("output = %q", out)
	}

	live, liveSHA := queueItem(t, "r.sh", "true\n")
	startRun(t, d, live, liveSHA, os.Getpid())
	_, _, err = deskRun(t, deskDeps(), "skip", live, "--reason", "x")
	wantExit(t, err, 1)
	_, _, err = deskRun(t, deskDeps(), "skip", "66-none", "--reason", "x")
	wantExit(t, err, 1)

	out, _, err = deskRun(t, deskDeps(), "status", waiting)
	wantExit(t, err, 0)
	if !strings.Contains(out, "skip_reason=operator\nskipped_by=cli\nskip_note=superseded by 03\n") || !strings.Contains(out, "\nskipped_at=") {
		t.Errorf("detail = %q", out)
	}
}

func TestDeskPrune(t *testing.T) {
	newDeskDir(t)
	out, _, err := deskRun(t, deskDeps(), "prune", "--json")
	wantExit(t, err, 0)
	if got, want := jsonKeys(t, []byte(out)), []string{"days", "found", "removed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("prune --json keys = %v, want %v", got, want)
	}
	out, _, err = deskRun(t, deskDeps(), "prune", "--days", "7")
	wantExit(t, err, 0)
	if out != "pruned=0 days=7\n" {
		t.Errorf("output = %q", out)
	}
	_, _, err = deskRun(t, deskDeps(), "prune", "--days", "0")
	wantExit(t, err, deskExitUsage)
}

func TestDeskDashboard_RefusesWithoutATerminal(t *testing.T) {
	dir := newDeskDir(t)
	prev := deskHasTerminal
	deskHasTerminal = func() bool { return false }
	t.Cleanup(func() { deskHasTerminal = prev })
	_, _, err := deskRun(t, deskDeps())
	wantExit(t, err, deskExitUsage)
	if !errors.Is(err, tui.ErrDeskNeedsTerminal) {
		t.Errorf("err = %v, want ErrDeskNeedsTerminal", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refusal created the desk dir: %v", err)
	}
}

// TERM=dumb cannot draw the dashboard: it refuses with a usage exit and
// points at --frame, before the desk dir is opened; --frame still works
// there (#1152).
func TestDeskDashboard_RefusesOnADumbTerminal(t *testing.T) {
	dir := newDeskDir(t)
	prev := deskHasTerminal
	deskHasTerminal = func() bool { return true }
	t.Cleanup(func() { deskHasTerminal = prev })
	stubTermIsDumb(t, true)
	_, _, err := deskRun(t, deskDeps())
	wantExit(t, err, deskExitUsage)
	if !errors.Is(err, tui.ErrDumbTerminal) || !strings.Contains(err.Error(), "desk --frame") {
		t.Errorf("err = %v, want the TERM=dumb refusal naming desk --frame", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refusal created the desk dir: %v", err)
	}
	_, _, err = deskRun(t, deskDeps(), "--frame")
	wantExit(t, err, 0)
}

func TestDeskFrame(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "desk")
	stubDeskEnv(t, map[string]string{"DESK_DIR": dir, "COLUMNS": "100", "LINES": "30"})
	t.Setenv("NO_COLOR", "1")
	queueItem(t, "frame.sh", "echo frame\n")
	out, _, err := deskRun(t, deskDeps(), "--frame")
	wantExit(t, err, 0)
	if strings.Contains(out, "\x1b") {
		t.Error("the frame carries escape sequences under NO_COLOR on a pipe")
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) > 30 {
		t.Errorf("frame has %d lines, want at most 30", len(lines))
	}
	for _, l := range lines {
		if n := utf8.RuneCountInString(l); n > 100 {
			t.Errorf("line is %d columns wide: %q", n, l)
		}
	}
	if !strings.Contains(out, "frame") || !strings.Contains(out, "queue") {
		t.Errorf("frame lacks the item or the queue panel:\n%s", out)
	}
}

// A failed run's focus panel in `desk --frame` shows its log's last line,
// with the log's escape sequences dropped (#1484).
func TestDeskFrameFailedRunShowsLogTail(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "desk")
	stubDeskEnv(t, map[string]string{"DESK_DIR": dir, "COLUMNS": "100", "LINES": "30"})
	t.Setenv("NO_COLOR", "1")
	name, sha := queueItem(t, "broken.sh", "exit 1\n")
	d, err := desk.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	finishRun(t, d, name, sha, 1)
	log := "start\n\x1b[31merror: CHANGELOG.md has no 0.69.0 section\x1b[0m\x1b]0;pwned\x07\nEXIT=1\n"
	if err := os.WriteFile(filepath.Join(dir, desk.DirDone, name+".log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := deskRun(t, deskDeps(), "--frame")
	wantExit(t, err, 0)
	if strings.Contains(out, "\x1b") || strings.Contains(out, "\x07") {
		t.Errorf("the frame carries a raw escape:\n%q", out)
	}
	for _, want := range []string{"error: CHANGELOG.md has no 0.69.0 section", "l to view the log"} {
		if !strings.Contains(out, want) {
			t.Errorf("frame lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "pwned") {
		t.Errorf("the OSC title payload is shown:\n%s", out)
	}
}

// The core refuses off Unix; this build has it, so the gate must be open.
func TestDeskSupported(t *testing.T) {
	if !deskSupported {
		t.Fatal("deskSupported is false on a Unix build")
	}
}

// --no-icons draws the desk in ASCII (#1107): before the fix the frame was
// byte-identical with and without it. The flag is the root's persistent
// one, so the test mounts desk under a root that has it, as production does.
func TestDeskFrameNoIcons(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "desk")
	stubDeskEnv(t, map[string]string{"DESK_DIR": dir, "COLUMNS": "100", "LINES": "30"})
	t.Setenv("NO_COLOR", "1")
	queueItem(t, "frame.sh", "echo frame\n")
	for _, k := range []string{"HERDR_ENV", "HERDR_SOCKET_PATH", "HERDR_PANE_ID"} {
		t.Setenv(k, "")
	}
	frame := func(args ...string) string {
		t.Helper()
		root := &cobra.Command{Use: "forgectl"}
		root.PersistentFlags().Bool("no-icons", false, "")
		root.AddCommand(newDeskCmd(deskDeps()))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs(append([]string{"desk", "--frame"}, args...))
		if err := root.ExecuteContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	icons, ascii := frame(), frame("--no-icons")
	if icons == ascii {
		t.Fatal("--no-icons changed nothing")
	}
	for _, r := range ascii {
		if r >= 0x80 && !strings.ContainsRune("·…±", r) {
			t.Errorf("--no-icons frame still draws %q", r)
			break
		}
	}
	il, al := strings.Split(icons, "\n"), strings.Split(ascii, "\n")
	if len(il) != len(al) {
		t.Fatalf("line counts differ: %d vs %d", len(il), len(al))
	}
	for i := range il {
		if utf8.RuneCountInString(il[i]) != utf8.RuneCountInString(al[i]) {
			t.Errorf("line %d changed width: %q vs %q", i, il[i], al[i])
		}
	}
}

// no_icons in the config draws the desk in ASCII too, as it does the hub.
func TestDeskNoIconsHonorsConfig(t *testing.T) {
	cmd := &cobra.Command{}
	deps := deskDeps()
	if deskNoIcons(cmd, deps) {
		t.Fatal("ASCII with neither the flag nor the config")
	}
	deps.Cfg.NoIcons = true
	if !deskNoIcons(cmd, deps) {
		t.Error("config no_icons did not select ASCII")
	}
}

// desk --help's key list stays within 80 columns (#1107 review: a word
// was left alone on its own line), and lists every dashboard key from the
// table the footer and ? draw from, so it cannot drift (#1159).
func TestDeskHelpKeysParagraphWraps(t *testing.T) {
	out, _, err := deskRun(t, deskDeps(), "--help")
	wantExit(t, err, 0)
	_, para, ok := strings.Cut(out, "Dashboard keys")
	para, _, _ = strings.Cut(para, "\n\n")
	if !ok {
		t.Fatalf("no dashboard keys paragraph:\n%s", out)
	}
	for _, l := range strings.Split(para, "\n") {
		if len(l) > 80 {
			t.Errorf("keys paragraph line is %d columns: %q", len(l), l)
		}
	}
	if !strings.Contains(para, tui.DeskKeysHelp(deskHelpWidth)) {
		t.Errorf("keys paragraph is not the generated key list:\n%s", para)
	}
	for _, want := range []string{"\n  t    open the timeline", "\n  h    show the finished runs", "\n  j/k  move", "\n  ?    show these keys", "\n  q    quit"} {
		if !strings.Contains(para, want) {
			t.Errorf("keys paragraph lacks %q:\n%s", want, para)
		}
	}
}

// TestDeskReadVerbsNeverCreateADesk pins forgectl#1150: status, runs, show,
// watch and plan, pointed at a directory that is not a desk, neither create
// nor chmod it. status and runs report the empty result (found=false for
// status) with a note on stderr, exit 0; a verb given a NAME exits 1 and
// names the path.
func TestDeskReadVerbsNeverCreateADesk(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t) // DESK_DIR names it; nothing has created it

	out, errOut, err := deskRun(t, deskDeps(), "status")
	wantExit(t, err, 0)
	if !strings.Contains(out, ": not found; 0 waiting") || !strings.Contains(errOut, "note: desk not found at") {
		t.Errorf("status: stdout %q stderr %q", out, errOut)
	}
	out, _, err = deskRun(t, deskDeps(), "status", "--json")
	wantExit(t, err, 0)
	var snap deskStatusJSON
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatalf("status --json: %v\n%s", err, out)
	}
	if snap.Found || snap.Dir != dir || snap.Pending == nil || len(snap.Pending) != 0 {
		t.Errorf("status --json = %+v; want found=false, dir %s, empty lists", snap, dir)
	}

	out, errOut, err = deskRun(t, deskDeps(), "runs", "--json")
	wantExit(t, err, 0)
	if strings.TrimSpace(out) != "[]" || !strings.Contains(errOut, "is not a desk") {
		t.Errorf("runs --json: stdout %q stderr %q", out, errOut)
	}

	for _, args := range [][]string{{"status", "01-x"}, {"show", "01-x"}, {"watch", "01-x"}, {"plan", "01-x"}} {
		_, _, err := deskRun(t, deskDeps(), args...)
		wantExit(t, err, 1)
		if err == nil || !strings.Contains(err.Error(), "is not a desk") || !strings.Contains(err.Error(), "DESK_DIR") {
			t.Errorf("%v: err = %v; want it to name the path and how to check it", args, err)
		}
	}

	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a read verb created the desk directory (lstat err %v)", err)
	}

	// A directory that exists but is not a desk is not chmodded either.
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil { //nolint:gosec // G302: a test dir whose group bit proves status did not narrow it to 0700
		t.Fatal(err)
	}
	_, _, err = deskRun(t, deskDeps(), "status")
	wantExit(t, err, 0)
	if fi, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	} else if fi.Mode().Perm() != 0o750 {
		t.Errorf("status changed a non-desk directory's mode to %v", fi.Mode())
	}
	if ok, _ := desk.Present(dir); ok {
		t.Error("status made the directory a desk")
	}
}

// TestDeskNotFoundNamesTheListingVerb pins forgectl#1095: a name that matches
// nothing says which command lists the valid names.
func TestDeskNotFoundNamesTheListingVerb(t *testing.T) {
	newDeskDir(t)
	queueItem(t, "w.sh", "true\n")
	for verb, want := range map[string]string{
		"status": "forgectl desk status lists every item",
		"watch":  "forgectl desk status lists every item",
		"show":   "forgectl desk runs lists every run",
		"plan":   "forgectl desk status lists every item",
	} {
		_, _, err := deskRun(t, deskDeps(), verb, "99-nope")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("desk %s 99-nope: err = %v; want %q", verb, err, want)
		}
	}
}

// TestDeskStatus_SkippedItemNamesNoMissingEventsFile pins forgectl#1095: a
// skipped item never ran, so status does not name an events file that is not
// there; a waiting item still names where its events will be.
func TestDeskStatus_SkippedItemNamesNoMissingEventsFile(t *testing.T) {
	newDeskDir(t)
	skipped, _ := queueItem(t, "s.sh", "true\n")
	waiting, _ := queueItem(t, "w.sh", "true\n")
	if _, _, err := deskRun(t, deskDeps(), "skip", skipped, "--reason", "dup"); err != nil {
		t.Fatal(err)
	}
	out, _, err := deskRun(t, deskDeps(), "status", skipped)
	wantExit(t, err, 0)
	if strings.Contains(out, "events=") {
		t.Errorf("skipped item detail names an events file: %q", out)
	}
	out, _, err = deskRun(t, deskDeps(), "status", skipped, "--json")
	wantExit(t, err, 0)
	var res deskDetailJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.EventsExists || !strings.HasSuffix(res.Events, skipped+".events") {
		t.Errorf("skipped item events = %q exists=%v (err %v); want the path, unchanged, and events_exists false", res.Events, res.EventsExists, err)
	}
	out, _, err = deskRun(t, deskDeps(), "status", waiting)
	wantExit(t, err, 0)
	if !strings.Contains(out, "events=") {
		t.Errorf("waiting item detail lacks its events path: %q", out)
	}
}

// TestDeskStatus_DetailSaysWhatTheStateLeavesOut pins forgectl#1095: the text
// detail says a done item failed, as the dashboard and --json's work do, and
// says whether the events path it names is there yet.
func TestDeskStatus_DetailSaysWhatTheStateLeavesOut(t *testing.T) {
	dir := newDeskDir(t)
	failed, failedSHA := queueItem(t, "f.sh", "false\n")
	passed, passedSHA := queueItem(t, "p.sh", "true\n")
	waiting, _ := queueItem(t, "w.sh", "true\n")
	d, err := desk.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	finishRun(t, d, failed, failedSHA, 1)
	finishRun(t, d, passed, passedSHA, 0)
	for _, tt := range []struct {
		name     string
		want, no []string
	}{
		{failed, []string{"state=done\n", "work_status=blocked\n", "work_on=operator\n", "work_reason=failed: exit 1\n"}, []string{"events_exists=false"}},
		{passed, []string{"state=done\n", "work_status=resolved\n"}, []string{"work_on=", "work_reason="}},
		{waiting, []string{"state=waiting\n", "events=" + d.EventsPath(waiting) + "\nevents_exists=false\n"}, nil},
	} {
		out, _, err := deskRun(t, deskDeps(), "status", tt.name)
		wantExit(t, err, 0)
		for _, w := range tt.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: detail lacks %q:\n%s", tt.name, w, out)
			}
		}
		for _, n := range tt.no {
			if strings.Contains(out, n) {
				t.Errorf("%s: detail has %q:\n%s", tt.name, n, out)
			}
		}
	}
}

// TestDeskReadVerbsLeaveANonDeskDirAlone is the review finding on #1270: a
// project directory that happens to hold a done/ folder is read, never
// migrated. Its modes and entries are unchanged after every read verb, and
// a script in it keeps its execute bit.
func TestDeskReadVerbsLeaveANonDeskDirAlone(t *testing.T) {
	fastWatch(t)
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(filepath.Join(dir, "done"), 0o750); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "done", "01-x.sh")
	if err := os.WriteFile(script, []byte("echo hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, filepath.Join(dir, "done"), script} {
		if err := os.Chmod(p, 0o755); err != nil { //nolint:gosec // G302: the wide modes are what the test proves are left alone
			t.Fatal(err)
		}
	}
	state := func() map[string]os.FileMode {
		t.Helper()
		m := map[string]os.FileMode{}
		err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			m[p] = fi.Mode()
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	before := state()
	for _, args := range [][]string{
		{"status"}, {"status", "--json"}, {"status", "01-x"}, {"runs", "--json"},
		{"show", "01-x"}, {"plan", "01-x"}, {"--frame"}, {"prune", "--dry-run"},
	} {
		_, _, _ = deskRun(t, deskDeps(), append(args, "--dir", dir)...)
		if after := state(); !reflect.DeepEqual(after, before) {
			t.Fatalf("desk %v changed the directory:\nbefore %v\nafter  %v", args, before, after)
		}
	}
}

// TestDeskFrameAndSkipNeverCreateADesk: --frame and skip on a path that is
// not a desk create nothing.
func TestDeskFrameAndSkipNeverCreateADesk(t *testing.T) {
	dir := newDeskDir(t)
	out, errOut, err := deskRun(t, deskDeps(), "--frame")
	wantExit(t, err, 0)
	if !strings.Contains(out, "not found") || !strings.Contains(errOut, "note: desk not found") {
		t.Errorf("--frame: stdout %q stderr %q", out, errOut)
	}
	_, _, err = deskRun(t, deskDeps(), "skip", "01-x", "--reason", "dup")
	wantExit(t, err, 1)
	if err == nil || !strings.Contains(err.Error(), "is not a desk") {
		t.Errorf("skip: err = %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("--frame or skip created the desk directory (lstat err %v)", err)
	}
}

// TestDeskStatus_UnreadablePathIsAnError: a DESK_DIR that is a regular file
// is an error, not "not a desk" with a desk-add hint and exit 0.
func TestDeskStatus_UnreadablePathIsAnError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "desk")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stubDeskEnv(t, map[string]string{"DESK_DIR": file})
	_, _, err := deskRun(t, deskDeps(), "status", "--json")
	if err == nil || strings.Contains(err.Error(), "desk add creates one") {
		t.Errorf("status on a regular file: err = %v; want the real error", err)
	}
}

// dropRunEndLine removes RUN-END from done/NAME.events: a run that finished
// (meta has its exit code, the item is in done/) but whose RUN-END is not
// written yet.
func dropRunEndLine(t *testing.T, d *desk.Desk, name string) {
	t.Helper()
	p := d.EventsPath(name)
	data, err := os.ReadFile(p) //nolint:gosec // G304: a test desk under t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	var keep []string
	for _, l := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if !strings.HasPrefix(l, desk.EventRunEnd+" ") {
			keep = append(keep, l)
		}
	}
	if err := os.WriteFile(p, []byte(strings.Join(keep, "\n")+"\n"), 0o600); err != nil { //nolint:gosec // G703: test fixtures under t.TempDir
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); strings.Contains(string(got), desk.EventRunEnd+" ") { //nolint:gosec // G304: a test desk under t.TempDir
		t.Fatal("RUN-END was not dropped")
	}
}

// A run in done/ with its exit code recorded and no RUN-END yet is ended
// with that rc, never lost, through desk watch (the path desk run follows).
func TestDeskWatch_FinishedBeforeRunEndIsEndedNotLost(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	d := openTestDesk(t, dir)
	for _, tc := range []struct{ rc, exit int }{{0, 0}, {3, 1}} {
		name, sha := queueItem(t, "run.sh", "true\n")
		finishRun(t, d, name, sha, tc.rc)
		dropRunEndLine(t, d, name)
		out, _, err := deskRun(t, deskDeps(), "watch", name)
		wantExit(t, err, tc.exit)
		if strings.Contains(out, "RUN-LOST") {
			t.Errorf("rc %d: output %q says lost", tc.rc, out)
		}
	}
}

// A done/ item whose meta has no exit code stays lost.
func TestDeskWatch_DoneWithNoExitCodeStaysLost(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	d := openTestDesk(t, dir)
	name, sha := queueItem(t, "run.sh", "true\n")
	finishRun(t, d, name, sha, 0)
	dropRunEndLine(t, d, name)
	p := filepath.Join(dir, desk.DirDone, name+".meta.json")
	data, err := os.ReadFile(p) //nolint:gosec // G304: a test desk under t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	var m desk.Meta
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m.ExitCode = nil
	if data, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := deskRun(t, deskDeps(), "watch", name)
	wantExit(t, err, 1)
	if !strings.Contains(out, "RUN-LOST id="+name) {
		t.Errorf("output %q lacks RUN-LOST", out)
	}
}

// desk run follows its launched run with followDeskRun. A run in done/ with
// its exit code recorded and no RUN-END reports finished with that rc.
func TestFollowDeskRun_FinishedBeforeRunEndReportsItsRC(t *testing.T) {
	fastWatch(t)
	dir := newDeskDir(t)
	d := openTestDesk(t, dir)
	for _, rc := range []int{0, 3} {
		name, sha := queueItem(t, "run.sh", "true\n")
		finishRun(t, d, name, sha, rc)
		dropRunEndLine(t, d, name)
		var out bytes.Buffer
		cmd := &cobra.Command{Use: "run"}
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetContext(t.Context())
		err := followDeskRun(cmd, dir, name, 30, func() bool { return false }, true)
		if rc == 0 && err != nil {
			t.Errorf("rc 0: %v", err)
		}
		if rc != 0 {
			wantExit(t, err, 1)
		}
		var v deskRunVerdictJSON
		if jerr := json.Unmarshal(out.Bytes(), &v); jerr != nil {
			t.Fatalf("rc %d: verdict %q: %v", rc, out.String(), jerr)
		}
		if v.Outcome != deskRunFinished || v.RC == nil || *v.RC != rc {
			t.Errorf("rc %d: verdict %+v, want finished with rc %d", rc, v, rc)
		}
	}
}

// desk ui without a terminal names its own fallbacks, not the dashboard's
// (#1095).
func TestDeskUI_RefusesWithoutATerminalNamingItsOwnFallbacks(t *testing.T) {
	newDeskDir(t)
	prev := deskHasTerminal
	deskHasTerminal = func() bool { return false }
	t.Cleanup(func() { deskHasTerminal = prev })
	_, _, err := deskRun(t, deskDeps(), "ui")
	wantExit(t, err, deskExitUsage)
	msg := err.Error()
	if !strings.Contains(msg, "desk ui --frame") || !strings.Contains(msg, "desk asks") || strings.Contains(msg, "dashboard") {
		t.Errorf("err = %q, want desk ui's own refusal naming desk ui --frame and desk asks", msg)
	}
}

func TestDeskStatusSingleItemWithScriptMatchesSnapshotDetail(t *testing.T) {
	dir := newDeskDir(t)
	fixedNow := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	prevNow := deskNow
	deskNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { deskNow = prevNow })

	waiting, _ := queueItem(t, "wait.sh", "echo waiting\n")
	done, doneSHA := queueItem(t, "done.sh", "echo finished\n")
	skipped, _ := queueItem(t, "skip.sh", "echo skipped\n")
	d := openTestDesk(t, dir)
	finishRun(t, d, done, doneSHA, 0)
	if _, _, err := deskRun(t, deskDeps(), "skip", skipped, "--reason", "not needed"); err != nil {
		t.Fatal(err)
	}

	ro, err := desk.OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })
	snap, err := ro.Scan()
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{waiting, done, skipped} {
		out, _, err := deskRun(t, deskDeps(), "status", name, "--json", "--script")
		wantExit(t, err, 0)
		var got deskDetailJSON
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%s: unmarshal: %v\n%s", name, err, out)
		}
		want, err := deskDetail(ro, snap, name, fixedNow, true)
		if err != nil {
			t.Fatalf("%s: deskDetail: %v", name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: single-item detail mismatch:\ngot:  %+v\nwant: %+v", name, got, want)
		}
	}
}

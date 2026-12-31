//go:build linux

package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// endGroupMain leaves a zombie in a process group of its own and times
// endGroup on it. It runs in a helper process with no other children, so
// reaping any child takes nothing from the test binary.
func endGroupMain(adopted bool) int {
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		fmt.Println("error", err)
		return 2
	}
	pgid := cmd.Process.Pid
	// Never waited on: once it exits it stays a zombie, as an orphan does
	// under a PID 1 that never reaps.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, zombie, err := procStart(pgid); err == nil && zombie {
			break
		}
		if time.Now().After(deadline) {
			fmt.Println("error: child never became a zombie")
			return 2
		}
	}
	d := &Desk{grace: DefaultGrace}
	start := time.Now()
	d.endGroup(pgid, adopted)
	fmt.Println("ms", time.Since(start).Milliseconds())
	return 0
}

func runEndGroupHelper(t *testing.T, mode string) time.Duration {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), os.Args[0], endGroupHelper, mode).Output() //nolint:gosec // G204: the test binary itself
	line := strings.TrimSpace(string(out))
	ms, perr := strconv.Atoi(strings.TrimPrefix(line, "ms "))
	if err != nil || perr != nil {
		t.Fatalf("helper said %q, %v", line, err)
	}
	return time.Duration(ms) * time.Millisecond
}

// A real supervisor adopts its script's orphans: a grandchild whose parent
// exits is reparented to the supervisor, not to init. Without that, a PID 1
// that never reaps keeps the orphan's zombie in the group.
func TestSupervisorAdoptsTheScriptsOrphans(t *testing.T) {
	d := openDesk(t)
	dir := t.TempDir()
	gcFile := filepath.Join(dir, "gc.pid")
	ppidFile := filepath.Join(dir, "gc.ppid")
	supFile := filepath.Join(dir, "sup.pid")
	body := "( sleep 30 & echo $! > " + gcFile + " )\n" +
		"read gc < " + gcFile + "\n" +
		"for i in 1 2 3 4 5 6 7 8 9 10; do p=$(awk '{print $4}' /proc/$gc/stat); [ \"$p\" = \"$PPID\" ] && break; sleep 0.1; done\n" +
		"echo \"$p\" > " + ppidFile + "\n" +
		"echo $PPID > " + supFile + "\n"
	c := queue(t, d, "adopt.sh", body)
	t.Cleanup(func() {
		if pid, err := strconv.Atoi(strings.TrimSpace(readFileOr(gcFile))); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	if _, err := d.Launch(c); err != nil {
		t.Fatal(err)
	}
	if _, state := watchUntil(t, d, c.Name, 20*time.Second); state != WatchEnded {
		t.Fatalf("state = %s", state)
	}
	sup, ppid := strings.TrimSpace(readFileOr(supFile)), strings.TrimSpace(readFileOr(ppidFile))
	if sup == "" || ppid != sup {
		t.Errorf("the orphaned grandchild's parent is %q, want the supervisor %q", ppid, sup)
	}
}

// A group whose only member is a zombie is still found by signal 0, so
// endGroup waits out the grace unless this process reaps it. A supervisor that
// adopted the script's orphans reaps them and returns at once.
func TestEndGroupReapsAdoptedZombies(t *testing.T) {
	if waited := runEndGroupHelper(t, "reap"); waited > 2*time.Second {
		t.Errorf("endGroup with adopted orphans waited %v; it should reap and return", waited)
	}
	if waited := runEndGroupHelper(t, "no-reap"); waited < DefaultGrace-time.Second {
		t.Errorf("control: without reaping, endGroup returned after %v; the zombie should have held the group for the grace", waited)
	}
}

// batchReapGrace is the grace the batch-reap helper gives a signalled step.
const batchReapGrace = 4 * time.Second

// batchReapMain runs a batch as a supervisor does, as the steps' subreaper,
// and reports how long a timed-out step took to end and the rc of a step that
// ran alongside it. It runs in a helper process: a subreaper adopts every
// orphan below it, which the test binary must not do.
//
// Step z leaves a zombie in its own group: its leader (sleep 30, exec'd from
// sh) never reaps the `sleep 0.1` it started, so when the timeout kills the
// leader that zombie is reparented here. A setsid'd sleep, outside the group,
// holds the output pipe, so the step ends only once the group probe finds the
// group empty (then heldAfter later). Step other runs while z's group is
// reaped; its rc shows that no wait took its exit status from its cmd.Wait.
func batchReapMain(mode string) int {
	if mode == "scope" {
		return reapScopeMain()
	}
	reap := mode == "reap"
	if !adoptOrphans() {
		fmt.Println("error: could not become the subreaper")
		return 2
	}
	tmp, err := os.MkdirTemp("", "batchreap-")
	if err != nil {
		fmt.Println("error", err)
		return 2
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // best effort
	esc := filepath.Join(tmp, "esc.pid")
	defer func() {
		if pid, err := strconv.Atoi(strings.TrimSpace(readFileOr(esc))); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}()
	text := "z timeout=1 -- exec sh -c 'setsid sleep 30 & echo $! > " + esc + "; sleep 0.1 & exec sleep 30'\n" +
		"other -- sleep 2; exit 3\n"
	m, err := ParseManifest(text, "t.manifest")
	if err != nil {
		fmt.Println("error", err)
		return 2
	}
	dir := filepath.Join(tmp, "t.d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		fmt.Println("error", err)
		return 2
	}
	b := NewBatch(m, BatchOptions{ID: "t", Dir: dir, Grace: batchReapGrace, ReapOrphans: reap})
	b.Run()
	data, err := os.ReadFile(filepath.Join(dir, "summary.json")) //nolint:gosec // G304: the helper's own temp dir
	if err != nil {
		fmt.Println("error", err)
		return 2
	}
	var sum Summary
	if err := json.Unmarshal(data, &sum); err != nil {
		fmt.Println("error", err)
		return 2
	}
	got := map[string]SummaryStep{}
	for _, s := range sum.Steps {
		got[s.ID] = s
	}
	z, other := got["z"], got["other"]
	if z.Duration == nil || other.RC == nil || z.Reason != "timeout" {
		fmt.Printf("error: summary %s\n", data)
		return 2
	}
	fmt.Println("ms", int(*z.Duration*1000), "rc", *other.RC)
	return 0
}

// reapScopeMain leaves two zombie children, each in a process group of its
// own, and reaps with only the first group named. The second must survive:
// reapGroupOrphans waits by pid, never on -1, and only in the groups it is
// given. It runs in a helper process with no other children.
func reapScopeMain() int {
	zombie := func() (int, error) {
		cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "exit 0")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		pid := cmd.Process.Pid
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, z, err := procStart(pid); err == nil && z {
				return pid, nil
			}
			if time.Now().After(deadline) {
				return 0, errors.New("child never became a zombie")
			}
		}
	}
	reaped, kept := 0, 0
	var err error
	if reaped, err = zombie(); err == nil {
		kept, err = zombie()
	}
	if err != nil {
		fmt.Println("error", err)
		return 2
	}
	reapGroupOrphans(map[int]bool{reaped: true}, func(int) bool { return false })
	_, _, reapedErr := procStart(reaped)
	_, keptZombie, keptErr := procStart(kept)
	fmt.Println("reaped", reapedErr != nil, "kept", keptErr == nil && keptZombie)
	return 0
}

func runBatchReapHelper(t *testing.T, mode string) (time.Duration, int) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), os.Args[0], batchReapHelper, mode).Output() //nolint:gosec // G204: the test binary itself
	line := strings.TrimSpace(string(out))
	var ms, rc int
	if _, serr := fmt.Sscanf(line, "ms %d rc %d", &ms, &rc); err != nil || serr != nil {
		t.Fatalf("helper said %q, %v", line, err)
	}
	return time.Duration(ms) * time.Millisecond, rc
}

// A batch supervisor adopts its steps' orphans and reaps the zombies in a
// finished step's group, so a timed-out step whose group holds only a zombie
// ends without waiting out the grace (CAM-2576). It reaps by pid, never
// wait4(-1): a step still running keeps its own exit status.
func TestBatchReapsZombiesInAFinishedStepsGroup(t *testing.T) {
	t.Parallel()
	took, rc := runBatchReapHelper(t, "reap")
	if took >= batchReapGrace {
		t.Errorf("a timed-out step whose group held only an adopted zombie took %v; it should reap and end before the %v grace", took, batchReapGrace)
	}
	if rc != 3 {
		t.Errorf("the step running alongside ended rc=%d, want 3: its exit status was taken from its cmd.Wait", rc)
	}
	took, _ = runBatchReapHelper(t, "no-reap")
	if took < batchReapGrace {
		t.Errorf("control: without reaping, the step ended after %v; the zombie should have held its group for the %v grace", took, batchReapGrace)
	}
}

// reapGroupOrphans reaps only zombies in the groups it is given, each by its
// own pid: a wait4(-1) would also take a zombie outside them, as it would take
// a running step's exit status from its cmd.Wait.
func TestReapGroupOrphansWaitsOnlyInTheGivenGroups(t *testing.T) {
	t.Parallel()
	out, err := exec.CommandContext(t.Context(), os.Args[0], batchReapHelper, "scope").Output() //nolint:gosec // G204: the test binary itself
	if line := strings.TrimSpace(string(out)); err != nil || line != "reaped true kept true" {
		t.Fatalf("helper said %q, %v; want the named group's zombie reaped and the other kept", line, err)
	}
}

//go:build linux

package desk

import (
	"context"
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

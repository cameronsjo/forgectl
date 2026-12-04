//go:build unix

package proctest

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunning(t *testing.T) {
	if !Running(os.Getpid()) {
		t.Fatal("this test process reads as stopped")
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if Running(cmd.Process.Pid) {
		t.Fatalf("a reaped child %d reads as running", cmd.Process.Pid)
	}
}

// A child that has exited but is not yet waited for is a zombie, which
// kill(pid, 0) still finds; Running must call it stopped.
func TestRunning_ZombieIsStopped(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no procfs here; Running falls back to kill(pid, 0)")
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() { _ = cmd.Wait() }) // reap it; its exit status is not under test
	stat := "/proc/" + strconv.Itoa(pid) + "/stat"
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(stat) //nolint:gosec // G304: a procfs path built from a child pid
		if err != nil {
			t.Fatalf("read %s: %v", stat, err)
		}
		s := string(b)
		if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) && s[i+2] == 'Z' {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d never became a zombie: %s", pid, s)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if Running(pid) {
		t.Fatalf("zombie child %d reads as running", pid)
	}
}

func TestRunning_LiveChildIsRunning(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill() // stop the sleeper; the test is over
		_ = cmd.Wait()
	})
	if !Running(cmd.Process.Pid) {
		t.Fatalf("live child %d reads as stopped", cmd.Process.Pid)
	}
}

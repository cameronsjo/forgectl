//go:build unix

package proctest

import (
	"os"
	"os/exec"
	"testing"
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

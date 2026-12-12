//go:build darwin || linux

package procstart

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestMatches(t *testing.T) {
	self := os.Getpid()
	start, err := Of(self)
	if err != nil || start == 0 {
		t.Fatalf("Of(self) = %d, %v", start, err)
	}
	if ok, err := Matches(self, start); !ok || err != nil {
		t.Fatalf("Matches(self, own start) = %v, %v; want true", ok, err)
	}
	if ok, _ := Matches(self, 0); ok {
		t.Error("a zero recorded start time matched; it must refuse")
	}
	if ok, _ := Matches(self, start+1); ok {
		t.Error("a different start time matched; the pid must count as reused")
	}
}

func TestMatchesExitedProcess(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	start, err := Of(pid)
	if err != nil {
		// Exited and reaped already on a fast machine: nothing to compare.
		start = 1
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	ok, err := Matches(pid, start)
	if ok {
		t.Fatal("an exited, reaped process matched")
	}
	if !errors.Is(err, ErrNoProcess) && !errors.Is(err, ErrZombie) {
		t.Logf("err %v (the pid may have been reused)", err)
	}
}

func TestNear(t *testing.T) {
	sec := int64(unitsPerSecond)
	for _, tc := range []struct {
		a, b int64
		want bool
	}{
		{100 * sec, 100 * sec, true},
		{100 * sec, 159 * sec, true},
		{159 * sec, 100 * sec, true},
		{100 * sec, 161 * sec, false},
		{0, 0, false},
		{0, 100 * sec, false},
	} {
		if got := Near(tc.a, tc.b, time.Minute); got != tc.want {
			t.Errorf("Near(%d, %d) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

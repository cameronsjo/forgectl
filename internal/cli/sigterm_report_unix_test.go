// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// expectedSIGTERMs counts the SIGTERMs this package's tests sent to their own
// process that the watch below has not seen yet.
var expectedSIGTERMs atomic.Int32

// raiseSIGTERM sends this process a SIGTERM on a test's behalf. Tests use it
// rather than syscall.Kill, so the watch below can tell their signal from one
// nobody here sent. The caller has a handler registered first.
func raiseSIGTERM() error {
	expectedSIGTERMs.Add(1)
	err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	if err != nil {
		expectedSIGTERMs.Add(-1)
	}
	return err
}

// reportUnexpectedSIGTERM makes a SIGTERM that no test sent say what was
// running. By default the signal ends the test binary at once and `go test`
// prints only "signal: terminated", with no test named (forgectl#1120). Go
// does not expose the sender, so the report is the time, this process's ids
// and every goroutine's stack, which holds the running test. The signal is
// then raised again, so it does what it would have done without the watch:
// it ends the binary, or goes to the handler of the command under test. In the
// second case the binary can go on to pass, and `go test` without -v then
// hides the report.
//
// The watch covers one unexpected signal. Being subscribed, it also keeps a
// raiseSIGTERM with no other handler from ending the binary: such a test must
// notice for itself that its signal was not handled.
func reportUnexpectedSIGTERM(w io.Writer) {
	// Notify would re-enable a signal inherited as ignored.
	if signal.Ignored(syscall.SIGTERM) {
		return
	}
	ch := make(chan os.Signal, 8)
	signal.Notify(ch, syscall.SIGTERM)
	go func() {
		for range ch {
			if expectedSIGTERMs.Add(-1) >= 0 {
				continue
			}
			buf := make([]byte, 4<<20)
			buf = buf[:runtime.Stack(buf, true)]
			_, _ = fmt.Fprintf(w, "\nSIGTERM that no test in this package sent, at %s (pid %d, parent %d, group %d); the running test is in the stacks below (forgectl#1120)\n\n%s\n",
				time.Now().UTC().Format(time.RFC3339Nano), os.Getpid(), os.Getppid(), syscall.Getpgrp(), buf)
			signal.Stop(ch)
			_ = syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
			return
		}
	}()
}

// TestReportUnexpectedSIGTERM_NamesTheRunningTest: in a child process, a
// SIGTERM the test raised itself ends nothing, and one from outside is
// reported with the running test's name before the child dies by it.
func TestReportUnexpectedSIGTERM_NamesTheRunningTest(t *testing.T) {
	if os.Getenv("FORGECTL_SIGTERM_REPORT_HELPER") == "1" {
		reportUnexpectedSIGTERM(os.Stderr)
		if err := raiseSIGTERM(); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); expectedSIGTERMs.Load() != 0; {
			if time.Now().After(deadline) {
				t.Fatal("the watch never saw the raised SIGTERM")
			}
			time.Sleep(time.Millisecond)
		}
		fmt.Println("ready")
		time.Sleep(time.Minute) // the parent's SIGTERM ends this
		t.Fatal("still running after the parent's SIGTERM")
	}
	cmd := reExecTest(t.Context(), t.Name(), "FORGECTL_SIGTERM_REPORT_HELPER=1")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if !strings.Contains(line, "ready") {
		t.Errorf("helper said %q, want ready", line)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM) // a helper that already died fails below
	waitErr := cmd.Wait()
	var ee *exec.ExitError
	if !errors.As(waitErr, &ee) {
		t.Fatalf("Wait = %v, want an ExitError\n%s", waitErr, stderr.String())
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Errorf("helper ended with %v, want death by SIGTERM", ee)
	}
	for _, want := range []string{"SIGTERM that no test in this package sent", "cli." + t.Name() + "("} {
		if n := strings.Count(stderr.String(), want); n != 1 {
			t.Errorf("stderr has %q %d times, want once:\n%s", want, n, stderr.String())
		}
	}
}

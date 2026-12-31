// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"os"
	osexec "os/exec"
	"os/signal"

	"golang.org/x/sys/unix"
)

// startRelayed starts cmd and, until stop is called, keeps this process alive
// through a signal that should end the command, so the slot stays held until
// the command is gone. The signal is passed on, except a Ctrl-C or Ctrl-\ from
// the terminal: that reaches the whole foreground group, so the command
// already has its own, and many test runners take a second one as "quit now".
//
// A signal this process was started ignoring (nohup, a background job) is left
// alone, so the command inherits it ignored too.
func startRelayed(cmd *osexec.Cmd) (stop func(), err error) {
	var sigs []os.Signal
	for _, s := range []os.Signal{unix.SIGINT, unix.SIGQUIT, unix.SIGTERM, unix.SIGHUP} {
		if !signal.Ignored(s) {
			sigs = append(sigs, s)
		}
	}
	ch := make(chan os.Signal, 8)
	if len(sigs) > 0 { // Notify with none named means every signal
		signal.Notify(ch, sigs...) // before Start: none may end this process alone
	}
	if err := cmd.Start(); err != nil {
		signal.Stop(ch)
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case s := <-ch:
				if (s == unix.SIGINT || s == unix.SIGQUIT) && inForeground() {
					continue
				}
				_ = cmd.Process.Signal(s) // already gone is fine
			}
		}
	}()
	return func() { signal.Stop(ch); close(done) }, nil
}

// inForeground reports whether this process's group is the one its terminal
// sends Ctrl-C to.
func inForeground() bool {
	fd, err := unix.Open("/dev/tty", unix.O_RDONLY|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false // no terminal
	}
	defer unix.Close(fd) //nolint:errcheck // read-only
	pgrp, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return err == nil && pgrp == unix.Getpgrp()
}

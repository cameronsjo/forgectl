// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package schedule

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

const (
	// maxRunOutput bounds what one run adds to its log.
	maxRunOutput = 10 << 20
	// rotateAt is the log size past which a run starts a new file.
	rotateAt = 1 << 20
)

// stopGrace is how long a job has between SIGTERM and SIGKILL. It is well
// inside the agent's own exit timeout, so the end is always recorded.
var stopGrace = 10 * time.Second

// execute runs the job's command with its output in the job's log.
func (r Runner) execute(ctx context.Context, job config.ScheduleJob, dryRun bool, trigger string, echo io.Writer) (Outcome, int) {
	path := r.Store.LogPath(job.Name)
	if fi, err := os.Lstat(path); err == nil && fi.Size() > rotateAt {
		_ = os.Rename(path, path+".1") // best effort: failing only means a longer log
	}
	log, err := config.OpenAppendFile(path)
	if err != nil {
		fmt.Fprintf(r.Out, "%s: not started: %v\n", job.Name, err) //nolint:errcheck // the outcome is recorded
		return OutcomeFailed, -1
	}
	defer log.Close() //nolint:errcheck // appended output; nothing to recover
	mode := "live"
	if dryRun {
		mode = "dry run"
	}
	fmt.Fprintf(log, "=== %s start (%s, %s)\n", r.Now().UTC().Format(time.RFC3339), trigger, mode) //nolint:errcheck // see below
	out := &cappedWriter{w: log, echo: echo, left: maxRunOutput}

	outcome, code, err := r.wait(ctx, job, dryRun, out)
	if err != nil {
		fmt.Fprintf(out, "forgectl: %v\n", err) //nolint:errcheck // a note beside the recorded outcome
	}
	fmt.Fprintf(log, "\n=== %s %s, exit %d\n", r.Now().UTC().Format(time.RFC3339), outcome, code) //nolint:errcheck // the state file is the record
	return outcome, code
}

func (r Runner) wait(ctx context.Context, job config.ScheduleJob, dryRun bool, out io.Writer) (Outcome, int, error) {
	argv := job.Argv(dryRun)
	argv[0] = expandHome(argv[0], r.Home)
	ctx, cancel := context.WithTimeoutCause(ctx, job.Timeout(), errTimeout)
	defer cancel()
	cmd := osexec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // G204: running the operator's declared command is the point
	cmd.Dir = r.Home
	if job.Dir != "" {
		cmd.Dir = expandHome(job.Dir, r.Home)
	}
	cmd.Stdout, cmd.Stderr = out, out // one writer, so os/exec uses one pipe and keeps the order
	ownGroup(cmd)
	cmd.WaitDelay = stopGrace
	err := cmd.Run()
	// The command is gone, but what it started may not be. A run is over only
	// when its whole group is, or runs could overlap.
	leftOver := cmd.Process != nil && endGroup(cmd.Process.Pid, stopGrace)

	var exit *osexec.ExitError
	switch {
	case err == nil, errors.Is(err, osexec.ErrWaitDelay) && ctx.Err() == nil:
		if leftOver {
			err = errors.New("the command exited and left a process running, which was ended")
		}
		return OutcomeOK, 0, err
	case errors.Is(context.Cause(ctx), errTimeout):
		return OutcomeTimeout, -1, fmt.Errorf("stopped after %s (timeout_seconds)", job.Timeout())
	case ctx.Err() != nil:
		return OutcomeInterrupted, -1, errors.New("stopped because forgectl was told to stop")
	case errors.As(err, &exit):
		if exit.ExitCode() < 0 {
			return OutcomeFailed, -1, fmt.Errorf("the command was ended by a signal: %w", termsafe.Error(err))
		}
		return OutcomeFailed, exit.ExitCode(), nil
	}
	return OutcomeFailed, -1, fmt.Errorf("the command did not start: %w", termsafe.Error(err))
}

var errTimeout = errors.New("job timed out")

// cappedWriter writes to a log until the run's share is used up, then says so
// once and drops the rest. It never fails, so a full disk or a chatty job
// does not end the job with SIGPIPE halfway through its work.
type cappedWriter struct {
	mu   sync.Mutex
	w    io.Writer
	echo io.Writer
	left int
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.echo != nil {
		_, _ = c.echo.Write(p)
	}
	if c.left > 0 {
		keep := p[:min(len(p), c.left)]
		c.left -= len(keep)
		_, _ = c.w.Write(keep)
		if c.left == 0 {
			_, _ = io.WriteString(c.w, "\nforgectl: output cut here; this run printed too much to keep\n")
		}
	}
	return len(p), nil
}

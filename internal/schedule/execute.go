// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package schedule

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	osexec "os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/redact"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

const (
	// maxRunOutput bounds what one run adds to its log.
	maxRunOutput = 10 << 20
	// rotateAt is the log size past which a run starts a new file.
	rotateAt = 1 << 20
	// maxEchoLine bounds the unfinished line echoWriter holds: no more than
	// `schedule log` reads.
	maxEchoLine = 1 << 20
	// echoMaxRunes is where a shown line is cut, as in `schedule log`.
	echoMaxRunes = 1280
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
	out := &cappedWriter{w: log, left: maxRunOutput}
	var shown *echoWriter
	if echo != nil {
		shown = newEchoWriter(echo)
		out.echo = shown
	}

	outcome, code, err := r.wait(ctx, job, dryRun, out)
	if shown != nil {
		shown.flush()
	}
	if err != nil {
		// Not through out: the job's last words must not withhold the note.
		note := "forgectl: " + err.Error()
		out.endLine()
		fmt.Fprintln(log, note) //nolint:errcheck // a note beside the recorded outcome
		if shown != nil {
			shown.print(note)
		}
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
	if len(job.Env) > 0 {
		cmd.Env = mergeJobEnv(os.Environ(), job.Env)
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

func mergeJobEnv(base []string, extra map[string]string) []string {
	out := make([]string, 0, len(base)+len(extra))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		if _, overridden := extra[k]; !overridden {
			out = append(out, entry)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		out = append(out, k+"="+extra[k])
	}
	return out
}

// cappedWriter writes to a log until the run's share is used up, then says so
// once and drops the rest. It never fails, so a full disk or a chatty job
// does not end the job with SIGPIPE halfway through its work.
type cappedWriter struct {
	mu   sync.Mutex
	w    io.Writer
	echo io.Writer
	left int
	open bool // the last line written to w has no newline yet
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
		if len(keep) > 0 {
			c.open = keep[len(keep)-1] != '\n'
		}
		if c.left == 0 {
			c.open = false
			_, _ = io.WriteString(c.w, "\nforgectl: output cut here; this run printed too much to keep\n")
		}
	}
	return len(p), nil
}

// endLine ends an unfinished last line in the log. `schedule log` withholds
// whole lines, so what follows must not share one with a credential.
func (c *cappedWriter) endLine() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open {
		c.open = false
		_, _ = io.WriteString(c.w, "\n")
	}
}

// echoWriter shows a job's output while it runs, a line at a time and as
// `schedule log` does: credential-shaped lines withheld, control sequences
// escaped, long lines cut. The log file keeps the output as it was.
type echoWriter struct {
	w       io.Writer
	show    func(line string) string
	line    []byte // the unfinished last line
	stopped bool
}

func newEchoWriter(w io.Writer) *echoWriter {
	return &echoWriter{w: w, show: redact.StdoutLines()}
}

func (e *echoWriter) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0 && !e.stopped; {
		line, next, ended := bytes.Cut(rest, []byte("\n"))
		if len(e.line)+len(line) > maxEchoLine {
			// Shown in parts, a credential could be split so that neither part
			// looks like one, and a key block's start could be missed.
			e.stopped, e.line = true, nil
			e.print("forgectl: a line too long to check for credentials; the rest of the output is only in the log")
			break
		}
		e.line = append(e.line, line...)
		if ended {
			e.flushLine()
		}
		rest = next
	}
	return len(p), nil
}

// flush shows an unfinished last line. The job must be over.
func (e *echoWriter) flush() {
	if len(e.line) > 0 {
		e.flushLine()
	}
}

func (e *echoWriter) flushLine() {
	e.print(e.show(string(e.line)))
	e.line = e.line[:0]
}

func (e *echoWriter) print(line string) {
	_, _ = fmt.Fprintln(e.w, termsafe.SafeLineMax(line, echoMaxRunes)) // a closed terminal must not end the job
}

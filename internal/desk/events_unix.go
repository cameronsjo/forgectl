//go:build unix

package desk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxEventsBytes caps what hasRunEnd reads of an events file. A batch writes
// a few lines per step, so this is far past any real run.
const maxEventsBytes = 16 << 20

// EventLog appends event lines to done/<name>.events. Safe for concurrent use.
type EventLog struct {
	mu sync.Mutex
	f  *os.File
}

// openEvents creates done/<name>.events for a run, exclusively: an events
// file that already exists belongs to another run of that name, and this
// run must never write into it. The error then wraps fs.ErrExist.
func (d *Desk) openEvents(name string) (*EventLog, error) {
	f, err := d.root.OpenFile(path.Join(DirDone, name+extEvents), os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, fileMode)
	if err != nil {
		return nil, fmt.Errorf("desk: create events for %s: %w", describe(name), err)
	}
	return &EventLog{f: f}, nil
}

// discard closes the log and removes its file, which this run created
// exclusively, unless the path now names another file.
func (e *EventLog) discard(d *Desk, name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	mine, serr := e.f.Stat()
	cerr := e.f.Close()
	p := path.Join(DirDone, name+extEvents)
	if named, err := d.root.Lstat(p); serr == nil && err == nil && os.SameFile(mine, named) {
		return errors.Join(cerr, d.root.Remove(p))
	}
	return cerr
}

// Emit appends one line. A newline inside line is replaced, so one call is
// always one event.
func (e *EventLog) Emit(line string) error {
	line = strings.NewReplacer("\n", " ", "\r", " ").Replace(line)
	e.mu.Lock()
	defer e.mu.Unlock()
	_, err := e.f.WriteString(line + "\n")
	return err
}

// Close closes the log.
func (e *EventLog) Close() error { return e.f.Close() }

// hasRunEnd reports whether done/<name>.events holds a RUN-END line, and
// whether the file exists at all.
func (d *Desk) hasRunEnd(name string) (ended, exists bool) {
	data, err := d.readRegular(path.Join(DirDone, name+extEvents), maxEventsBytes)
	if err != nil {
		return false, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, EventRunEnd+" ") {
			return true, true
		}
	}
	return false, true
}

// WatchState is how a watched run stands after a poll.
type WatchState int

const (
	// WatchWaiting: the item is pending, or claimed with no owner recorded yet.
	WatchWaiting WatchState = iota
	// WatchRunning: the owner process is alive.
	WatchRunning
	// WatchEnded: RUN-END was read, or the item is in done/ with its exit code
	// recorded (RUN-END not yet written), or a legacy done item (no events).
	WatchEnded
	// WatchLost: the owner is gone and there is no RUN-END and no recorded
	// exit; Poll emitted RUN-LOST.
	WatchLost
	// WatchSkipped: the item was skipped (operator, or changed) and will not run.
	WatchSkipped
)

func (s WatchState) String() string {
	switch s {
	case WatchWaiting:
		return "waiting"
	case WatchRunning:
		return "running"
	case WatchEnded:
		return "ended"
	case WatchLost:
		return "lost"
	case WatchSkipped:
		return "skipped"
	}
	return "unknown(" + strconv.Itoa(int(s)) + ")"
}

// Watcher follows one item's event lines.
type Watcher struct {
	d       *Desk
	name    string
	skip    int
	seen    int
	off     int64
	partial []byte
	// ended is set once RUN-END was read. A finished run never changes
	// again, and the file offset is past its RUN-END, so a later Poll must
	// not judge the owner (gone by then) and call the run lost.
	ended bool
}

// NewWatcher follows name's events, not returning the first skip lines (the
// resume point a previous watcher reported through Seen).
func (d *Desk) NewWatcher(name string, skip int) (*Watcher, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("desk: %q is not an item name (NN-name)", describe(name))
	}
	return &Watcher{d: d, name: name, skip: max(skip, 0)}, nil
}

// Seen is how many complete event lines have been read so far, including
// skipped ones; pass it as skip to resume.
func (w *Watcher) Seen() int { return w.seen }

// Poll returns the event lines that arrived since the last poll and how the
// run stands. When the run is lost, the last line returned is
// "RUN-LOST id=<name> pid=<pid>".
func (w *Watcher) Poll() ([]string, WatchState, error) {
	if w.ended {
		return nil, WatchEnded, nil
	}
	lines, ended, err := w.read()
	if err != nil || ended {
		w.ended = ended
		return lines, WatchEnded, err
	}
	state, pid, err := w.state()
	if err != nil {
		return lines, state, err
	}
	if state == WatchLost || state == WatchEnded {
		// The owner may have written RUN-END and exited between the read and
		// the state check: read once more, so that line is still emitted and
		// a run is not called lost when it just ended.
		more, ended, err := w.read()
		lines = append(lines, more...)
		if err != nil || ended {
			w.ended = ended
			return lines, WatchEnded, err
		}
		if state == WatchLost {
			lines = append(lines, fmt.Sprintf("%s id=%s pid=%d", EventRunLost, w.name, pid))
		}
	}
	return lines, state, nil
}

func (w *Watcher) read() (lines []string, ended bool, err error) {
	f, err := w.d.openRegular(path.Join(DirDone, w.name+extEvents))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("desk: open events for %s: %w", describe(w.name), err)
	}
	defer f.Close() //nolint:errcheck // read-only
	if _, err := f.Seek(w.off, io.SeekStart); err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	w.off += int64(len(data))
	data = append(w.partial, data...)
	cut := bytes.LastIndexByte(data, '\n')
	if cut < 0 {
		w.partial = data
		return nil, false, nil
	}
	w.partial = append([]byte(nil), data[cut+1:]...)
	for _, line := range strings.Split(string(data[:cut]), "\n") {
		w.seen++
		end := strings.HasPrefix(line, EventRunEnd+" ")
		if w.seen > w.skip {
			lines = append(lines, line)
		}
		// A RUN-END inside the skipped lines still ends the run: a resume
		// point past it must not read as a lost run.
		if end {
			return lines, true, nil
		}
	}
	return lines, false, nil
}

// state locates the item and judges its owner. It is only reached when no
// RUN-END has been read.
func (w *Watcher) state() (WatchState, int, error) {
	d := w.d
	if _, err := d.findKind(DirPending, w.name); err == nil {
		return WatchWaiting, 0, nil
	}
	if _, err := d.findKind(DirSkipped, w.name); err == nil {
		return WatchSkipped, 0, nil
	}
	if _, err := d.findKind(DirRunning, w.name); err == nil {
		meta, _, err := d.readMeta(DirRunning, w.name)
		if err != nil {
			return WatchWaiting, 0, err
		}
		switch {
		case d.lost(w.name, meta):
			return WatchLost, meta.PID, nil
		case meta.PID == 0:
			return WatchWaiting, 0, nil
		}
		return WatchRunning, meta.PID, nil
	}
	if d.exists(path.Join(DirDone, w.name+extLog)) {
		_, eventsExist := d.hasRunEnd(w.name)
		meta, _, _ := d.readMeta(DirDone, w.name)
		return doneVerdict(eventsExist, meta), meta.PID, nil
	}
	return WatchWaiting, 0, ErrNotFound
}

// doneVerdict is how a run whose item is in done/ and whose RUN-END has not
// been read stands. No events file is a legacy item, which ended. With one,
// the run ended when its meta records an exit code: Run.Finish writes that
// before the move to done/, and RUN-END only after, so a poll in between
// finds a finished run with no RUN-END yet. With no exit code recorded the
// run never finished, and it is lost.
func doneVerdict(eventsExist bool, meta Meta) WatchState {
	if !eventsExist || meta.ExitCode != nil {
		return WatchEnded
	}
	return WatchLost
}

// Watch polls name's events every interval, calling emit for each line, until
// the run ends, is lost or skipped, or ctx is done. It returns the final state
// and the number of lines seen (the resume point).
func (d *Desk) Watch(ctx context.Context, name string, skip int, interval time.Duration, emit func(string)) (WatchState, int, error) {
	return d.WatchNotify(ctx, name, skip, interval, emit, nil)
}

// WatchNotify is Watch that also calls onState (when non-nil) with the item's
// state on the first poll and again whenever it changes, so a caller can tell
// a pending item from a running one while the watch is still waiting.
func (d *Desk) WatchNotify(ctx context.Context, name string, skip int, interval time.Duration, emit func(string), onState func(WatchState)) (WatchState, int, error) {
	w, err := d.NewWatcher(name, skip)
	if err != nil {
		return WatchWaiting, skip, err
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	first, last := true, WatchWaiting
	for {
		lines, state, err := w.Poll()
		if onState != nil && err == nil && (first || state != last) {
			onState(state)
		}
		first, last = false, state
		for _, l := range lines {
			emit(l)
		}
		if err != nil || state == WatchEnded || state == WatchLost || state == WatchSkipped {
			return state, w.Seen(), err
		}
		select {
		case <-ctx.Done():
			return state, w.Seen(), ctx.Err()
		case <-t.C:
		}
	}
}

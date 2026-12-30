// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package slot

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/privdir"
)

const (
	// pollEvery is how often a waiting caller looks at the line again.
	pollEvery = 250 * time.Millisecond
	// lockEvery is how often a caller retries line.lock, which others hold
	// for a few file operations at a time.
	lockEvery = 5 * time.Millisecond
	// lockWait bounds the wait for line.lock itself, so a caller suspended
	// while it held the lock makes the others fail with a reason, not hang.
	lockWait = 10 * time.Second
	// overdue is how far past its deadline a caller may be. Its own process
	// takes it out of the line, so one still there was suspended: the others
	// pass it, and it must not start if it resumes.
	overdue = 5 * time.Second
)

// errLineBusy reports line.lock held for all of lockWait.
var errLineBusy = errors.New("another forgectl process has held the slot line's lock for 10s; it may be suspended")

// ticketName matches a ticket: its state, its place in the line, its pid.
var ticketName = lazyregexp.New(`^(wait|run)-([0-9]{12})-([0-9]{1,10})$`)

// ticket is one live ticket file.
type ticket struct {
	name    string
	running bool
	seq     int64
	entry   Entry
	// leaves is when a waiting caller gives up.
	leaves time.Time
}

// ticketBody is what a ticket file holds.
type ticketBody struct {
	Entry
	Leaves time.Time `json:"leaves"`
}

func ticketFile(running bool, seq int64, pid int) string {
	state := "wait"
	if running {
		state = "run"
	}
	return fmt.Sprintf("%s-%012d-%d", state, seq, pid)
}

// Held is a slot this process holds.
type Held struct {
	dir  int
	f    *os.File // the flocked ticket
	name string
}

// ID names the slot for Holds.
func (h *Held) ID() string { return h.name }

// Release gives the slot back. A second call does nothing.
func (h *Held) Release() {
	if h.f == nil {
		return
	}
	// Unlinked while still locked. Nobody can take this name in between:
	// a new ticket carries its own process's pid.
	if err := unix.Unlinkat(h.dir, h.name, 0); err != nil {
		slog.Warn("Failed to remove a slot ticket; the next caller will.", "error", err)
	}
	_ = h.f.Close() // closing the descriptor drops the flock
	_ = unix.Close(h.dir)
	h.f = nil
}

func (l *Line) spec() privdir.Spec {
	return privdir.Spec{Base: l.base, Leaf: leafName, Mode: 0o700, AncestorMode: 0o755, Create: true}
}

// Acquire joins the line and returns once this caller has a slot. The line is
// strict: a caller starts only when nobody is ahead of it and fewer than
// r.Max callers are running. It returns ErrTimeout when r.Wait runs out.
func (l *Line) Acquire(ctx context.Context, r Request) (*Held, error) {
	deadline := time.Now().Add(r.Wait)
	dir, err := privdir.Pin(l.spec())
	if err != nil {
		return nil, fmt.Errorf("open the slot directory: %w", err)
	}
	h := &Held{dir: dir}
	drop := func() {
		if h.f != nil {
			h.Release()
			return
		}
		_ = unix.Close(dir)
	}

	entry := Entry{PID: os.Getpid(), Program: r.Program, Dir: r.Dir, Since: time.Now().UTC()}
	body := ticketBody{Entry: entry, Leaves: deadline.UTC()}
	var (
		seq     int64
		st      Status
		granted bool
	)
	err = locked(ctx, dir, func() error {
		tickets, err := live(dir, true)
		if err != nil {
			return err
		}
		seq = 1
		for _, t := range tickets {
			seq = max(seq, t.seq+1)
		}
		if err := h.create(ticketFile(false, seq, entry.PID), body); err != nil {
			return err
		}
		st, granted, err = h.tryStart(tickets, seq, r.Max, entry)
		return err
	})
	if err != nil {
		drop()
		return nil, err
	}
	if !granted && r.OnWait != nil && r.Wait > 0 {
		r.OnWait(st)
	}
	for !granted {
		left := time.Until(deadline)
		if left <= 0 {
			drop()
			return nil, ErrTimeout
		}
		select {
		case <-ctx.Done():
			drop()
			return nil, ctx.Err()
		case <-time.After(min(pollEvery, left)):
		}
		err := locked(ctx, dir, func() error {
			if time.Since(deadline) > overdue {
				return ErrTimeout // suspended past its wait; one last try at the deadline is fine
			}
			tickets, err := live(dir, true)
			if err != nil {
				return err
			}
			_, granted, err = h.tryStart(tickets, seq, r.Max, entry)
			return err
		})
		if err != nil {
			drop()
			return nil, err
		}
	}
	return h, nil
}

// create makes this caller's ticket and locks it. The caller holds line.lock,
// so no one can see the ticket before it is locked and take it for a dead one.
func (h *Held) create(name string, e ticketBody) error {
	f, err := privdir.OpenFile(h.dir, name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create a slot ticket: %w", err)
	}
	h.f, h.name = f, name
	if err := flock(f, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("lock a slot ticket: %w", err)
	}
	return h.write(e)
}

func (h *Held) write(e ticketBody) error {
	// termsafe:allow-raw-json a private state file, not terminal output; readers escape what they print
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode a slot ticket: %w", err)
	}
	if err := h.f.Truncate(0); err != nil {
		return fmt.Errorf("write a slot ticket: %w", err)
	}
	if _, err := h.f.WriteAt(b, 0); err != nil {
		return fmt.Errorf("write a slot ticket: %w", err)
	}
	return nil
}

// tryStart turns this caller's waiting ticket into a running one when nobody
// is ahead of it and a slot is free. st is who runs and who is ahead. The
// caller holds line.lock.
func (h *Held) tryStart(tickets []ticket, seq int64, limit int, e Entry) (st Status, granted bool, err error) {
	for _, t := range tickets {
		switch {
		case t.running:
			st.Running = append(st.Running, t.entry)
		case t.seq < seq && time.Since(t.leaves) <= overdue:
			st.Waiting = append(st.Waiting, t.entry)
		}
	}
	if len(st.Waiting) > 0 || len(st.Running) >= limit {
		return st, false, nil
	}
	// The flock is on the open file, so it survives the rename.
	name := ticketFile(true, seq, e.PID)
	if err := unix.Renameat(h.dir, h.name, h.dir, name); err != nil {
		return st, false, fmt.Errorf("take a slot: %w", err)
	}
	h.name = name
	e.Since = time.Now().UTC()
	if err := h.write(ticketBody{Entry: e}); err != nil {
		return st, false, err
	}
	return st, true, nil
}

// Holds reports whether id (from [Held.ID]) is a slot someone still holds.
func (l *Line) Holds(ctx context.Context, id string) (bool, error) {
	if m := ticketName.FindStringSubmatch(id); m == nil || m[1] != "run" {
		return false, nil
	}
	tickets, err := l.read(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(tickets, func(t ticket) bool { return t.name == id }), nil
}

// Status reads the line. It never creates the directory or removes a ticket.
func (l *Line) Status(ctx context.Context) (Status, error) {
	tickets, err := l.read(ctx)
	if err != nil {
		return Status{}, err
	}
	var st Status
	for _, t := range tickets {
		if t.running {
			st.Running = append(st.Running, t.entry)
		} else {
			st.Waiting = append(st.Waiting, t.entry)
		}
	}
	return st, nil
}

func (l *Line) read(ctx context.Context) ([]ticket, error) {
	dir, err := privdir.OpenChecked(l.spec())
	if errors.Is(err, privdir.ErrAbsent) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the slot directory: %w", err)
	}
	defer unix.Close(dir) //nolint:errcheck // a directory descriptor; nothing to flush
	var tickets []ticket
	err = locked(ctx, dir, func() error {
		tickets, err = live(dir, false)
		return err
	})
	return tickets, err
}

// locked runs fn holding line.lock, which every look at the tickets needs:
// probing a ticket takes its lock for a moment.
func locked(ctx context.Context, dir int, fn func() error) error {
	f, err := privdir.OpenFile(dir, lineLock, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open the slot line's lock: %w", err)
	}
	defer f.Close() //nolint:errcheck // closing drops the flock; the file holds no data
	giveUp := time.Now().Add(lockWait)
	for {
		err := flock(f, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return fn()
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return fmt.Errorf("lock the slot line: %w", err)
		}
		if time.Now().After(giveUp) {
			return errLineBusy
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockEvery):
		}
	}
}

// live returns the tickets whose owner is alive, in line order. With clean
// set it removes the rest. The caller holds line.lock.
func live(dir int, clean bool) ([]ticket, error) {
	names, err := readNames(dir)
	if err != nil {
		return nil, fmt.Errorf("list the slot tickets: %w", err)
	}
	var out []ticket
	for _, name := range names {
		m := ticketName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		f, err := openTicket(dir, name)
		if err != nil {
			return nil, fmt.Errorf("open the slot ticket %s: %w", name, err)
		}
		if f == nil {
			continue
		}
		err = flock(f, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil { // nobody holds it: its owner is gone
			if clean {
				_ = unix.Unlinkat(dir, name, 0)
			}
			_ = f.Close()
			continue
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			_ = f.Close()
			return nil, fmt.Errorf("probe a slot ticket: %w", err)
		}
		seq, _ := strconv.ParseInt(m[2], 10, 64)
		pid, _ := strconv.Atoi(m[3])
		t := ticket{name: name, running: m[1] == "run", seq: seq}
		body := readTicket(f)
		t.entry, t.leaves = body.Entry, body.Leaves
		t.entry.PID = pid
		_ = f.Close()
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b ticket) int { return cmp.Compare(a.seq, b.seq) })
	return out, nil
}

// openTicket opens an existing ticket, or returns nil for a name that is gone
// (Release does not take line.lock) or is not a file Acquire made: counting
// one of those could block the line for good. Any other failure is an error,
// never a skip, because an uncounted live caller breaks the limit.
//
// It is not privdir.OpenFile, which reports a full descriptor table and a
// symlink alike as unsafe, and refuses a hardlinked file. A snapshot tool may
// hardlink a live ticket, and the lock is on the inode either way.
func openTicket(dir int, name string) (*os.File, error) {
	var st unix.Stat_t
	err := unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != os.Geteuid() {
		return nil, nil
	}
	// Read-write, because NFS takes an exclusive flock only on a writable file.
	fd, err := unix.Openat(dir, name, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// readTicket reads a live ticket. One that does not parse still counts as a
// live caller; it only has no description, and a waiting one is passed.
func readTicket(f *os.File) ticketBody {
	var e ticketBody
	b, err := io.ReadAll(io.LimitReader(f, maxTicketBytes))
	if err != nil || json.Unmarshal(b, &e) != nil {
		return ticketBody{}
	}
	return e
}

// readNames lists the pinned directory through a descriptor of its own, so
// each call reads from the start.
func readNames(dir int) ([]string, error) {
	fd, err := unix.Openat(dir, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	d := os.NewFile(uintptr(fd), leafName)
	defer d.Close() //nolint:errcheck // read-only
	return d.Readdirnames(-1)
}

// flock delegates to privdir.FlockFile / UnlockFile / TryFlockFile.
func flock(f *os.File, how int) error {
	if how == unix.LOCK_UN {
		return privdir.UnlockFile(f)
	}
	exclusive := how&unix.LOCK_EX != 0
	if how&unix.LOCK_NB != 0 {
		ok, err := privdir.TryFlockFile(f, exclusive)
		if err != nil {
			return err
		}
		if !ok {
			return unix.EWOULDBLOCK
		}
		return nil
	}
	return privdir.FlockFile(context.Background(), f, exclusive, 0, 0)
}

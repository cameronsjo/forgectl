//go:build unix

package desk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

// Claimed is an item this desk won and verified. Content is exactly the
// verified bytes, and Content is what runs: hand it to bash with
// [Claimed.AttachScript] and run [ScriptFDPath].
//
// RecordPath is running/<name>.sh, a copy of the same bytes kept as the
// record of what ran. Never execute it by name: anything that can write the
// desk can change that file, or rename another over it, after the hash
// check, and bash reads a script file while it runs.
type Claimed struct {
	Name       string
	Kind       Kind
	SHA256     string
	RecordPath string
	Content    []byte
	Headers
}

// ScriptFDPath is the script operand for bash once [AttachScript] has set up
// the command. Under it, $0 and BASH_SOURCE are "/dev/fd/3", not the item's
// path: a script that locates sibling files from $0 finds nothing, as it
// found nothing useful in running/ before.
const ScriptFDPath = "/dev/fd/3"

// scriptPrelude is the desk's own first line, sent through the pipe ahead of
// the verified bytes. bash reads the script through its own descriptor (fd
// 255, close-on-exec) and leaves the inherited fd 3 open, so every child would
// inherit the pipe; one that read it (`cmd <&3`) would silently swallow the
// rest of the script. Closing fd 3 first means no child ever holds it. It is
// not part of the item: the hash and the running/ record cover the item's own
// bytes only. The cost is that LINENO in the script reads one higher than the
// line in the item.
const scriptPrelude = "exec 3<&-\n"

// AttachScript makes data the script bash reads at [ScriptFDPath]: it puts
// the read end of a pipe, fed with the prelude and then data, in
// cmd.ExtraFiles[0], which is fd 3 in the child. It refuses a cmd that already
// carries extra files, since ScriptFDPath names fd 3 and nothing else. Call
// release after cmd.Start, started or not, to drop the parent's copy.
func AttachScript(cmd *exec.Cmd, data []byte) (release func(), err error) {
	if len(cmd.ExtraFiles) != 0 {
		return nil, errors.New("desk: AttachScript needs a command with no other extra files (the script must be fd 3)")
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("desk: script pipe: %w", err)
	}
	payload := append([]byte(scriptPrelude), data...)
	go func() {
		_, _ = w.Write(payload) // EPIPE only when the reader quit early; nothing to report
		_ = w.Close()
	}()
	cmd.ExtraFiles = []*os.File{r}
	return func() { _ = r.Close() }, nil
}

// AttachScript is [AttachScript] with the claimed item's verified bytes.
func (c *Claimed) AttachScript(cmd *exec.Cmd) (release func(), err error) {
	return AttachScript(cmd, c.Content)
}

// Claim moves a pending item to running/ and checks it is unchanged.
//
// The rename from pending/ into running/ is the claim: when two desks share a
// directory, the loser's rename finds nothing and Claim returns ErrClaimed
// without touching anything. The winner then reads the item once (O_NOFOLLOW,
// a regular file with one link), compares the full sha256 with the hash fixed
// when the item was queued and with wantSHA, the hash on screen, and writes
// those exact bytes to a fresh file that replaces the claimed one as the
// record. Run Claimed.Content (through [Claimed.AttachScript]), not the file.
// An item whose bytes changed moves to skipped/ and Claim returns ErrChanged.
// A wantSHA that is not the queued hash moves nothing and returns
// [ErrWrongSHA], which also matches ErrChanged. A claim that goes ahead
// records the value [Desk.SetRunBy] set as the meta's run_by.
//
// wantSHA must be 64 lowercase hex digits: an approval names the whole hash,
// never an empty one or a prefix. An item whose file is not the kind it was
// queued as is refused.
func (d *Desk) Claim(name, wantSHA string) (*Claimed, error) {
	if d.readOnly {
		return nil, ErrReadOnly
	}
	if !ValidSHA256(wantSHA) {
		return nil, fmt.Errorf("%w: %s: an approval names the full 64-hex-digit sha256", ErrRefused, describe(name))
	}
	kind, err := d.findKind(DirPending, name)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrClaimed
	}
	if err != nil {
		return nil, err
	}
	meta, ok, err := d.readMeta(DirPending, name)
	if err != nil {
		return nil, err
	}
	if !ok || meta.SHA256 == "" {
		return nil, fmt.Errorf("%w: %s has no recorded hash yet; scan the desk first", ErrRefused, describe(name))
	}
	if meta.Kind != "" && meta.Kind != kind {
		// findKind prefers .sh: a script with the bytes of a reviewed manifest
		// must not run as bash.
		return nil, fmt.Errorf("%w: %s was queued as a %s, but the file found is a %s", ErrRefused, describe(name), meta.Kind, kind)
	}
	if wantSHA != meta.SHA256 {
		// Nothing has moved: the item stays waiting. ErrWrongSHA wraps
		// ErrChanged, so callers that only know ErrChanged still refuse.
		return nil, fmt.Errorf("%w: %s: the hash on screen is not the hash it was queued with", ErrWrongSHA, describe(name))
	}
	// running/ may already hold an item of this name, whose record a claim
	// must not replace (forgectl#1157). Either kind counts: a same-named run
	// of the other kind shares its log and events. Nothing has been written
	// yet, so the item stays waiting. The renames below refuse an existing
	// target too, which closes the window after this check.
	if _, err := d.findKind(DirRunning, name); err == nil || d.doneTaken(name) {
		return nil, fmt.Errorf("%w: %s: %s", ErrRefused, describe(name), refusedNameTaken)
	}
	// An item that runs after others waits for each to finish with exit 0.
	// The pending bytes are read here for their AFTER line, and must be the
	// queued bytes: anything else refuses, so the gate never fails open.
	file := name + kind.Ext()
	pendingData, _, err := d.readItem(DirPending, file)
	var pr *refusal
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, ErrClaimed
	case errors.As(err, &pr):
		// Refused, and left where it is: a second link may be another desk's
		// claim in flight (the link-and-unlink rename), which must not be
		// moved out from under it. The check after the rename still guards
		// what runs, and a scan shows the item refused meanwhile.
		return nil, err
	case err != nil:
		return nil, fmt.Errorf("%w: %s: %w", ErrRefused, describe(name), err)
	}
	if sum := SHA256Hex(pendingData); sum != meta.SHA256 {
		if err := d.skipChanged(DirPending, name, kind, meta, pendingData); err != nil {
			return nil, err
		}
		d.leftPending(meta)
		return nil, fmt.Errorf("%w: %s", ErrChanged, describe(name))
	}
	if why, _ := d.unmetAfter(name, HeadersFor(kind, pendingData).After); why != "" {
		return nil, fmt.Errorf("%w: %s: %s", ErrRefused, describe(name), why)
	}

	afterClaimChecks()

	// claimed_at goes into the meta before the rename, so the moment the item
	// is in running/ its meta (once it follows) says when the claim began. A
	// running item whose meta has not followed yet is a claim in progress.
	unclaimed := meta
	claimed := d.now().UTC()
	meta.ClaimedAt = &claimed
	meta.RunBy = d.runBy
	if err := d.writeMeta(DirPending, name, meta); err != nil {
		return nil, err
	}

	if err := d.renameNoReplace(DirPending, DirRunning, file); err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, ErrClaimed
		case errors.Is(err, fs.ErrExist):
			// A run of this name reached running/ after the check above.
			return nil, errors.Join(fmt.Errorf("%w: %s: %s", ErrRefused, describe(name), refusedNameTaken), d.writeMeta(DirPending, name, unclaimed))
		}
		return nil, fmt.Errorf("desk: claim %s: %w", describe(name), err)
	}
	if err := claimMeta(d, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			// running/ holds another item's meta under this name: that item
			// is the one Release would act on, so put this one back in
			// pending/ instead, unclaimed, and leave the other alone. If the
			// move back fails the item stays in running/ beside that meta
			// and the error says so. A scan then reads the other item's
			// meta under the name, so the stranded item is shown with that
			// item's state, not as a claim of its own; it needs a hand.
			back := d.renameNoReplace(DirRunning, DirPending, file)
			if back != nil {
				d.leftPending(meta)
			}
			return nil, errors.Join(fmt.Errorf("%w: %s: %s", ErrRefused, describe(name), refusedNameTaken), back, d.writeMeta(DirPending, name, unclaimed))
		}
		// The item has left pending/ (it is released to skipped/ below), so
		// the signal raised for it is done.
		defer d.leftPending(meta)
		// The item is in running/ and nothing will own it: without its meta it
		// would read as a claim in progress for ever. Give running/ the meta
		// this claim already holds and release the item, so it ends in
		// skipped/ (launch-failed) where the operator sees it and nothing
		// runs it. The orphaned pending meta goes too.
		werr := d.writeMeta(DirRunning, name, meta)
		rerr := d.Release(name, SkipLaunchFailed)
		if rerr == nil {
			_ = d.root.Remove(metaName(DirPending, name))
		}
		return nil, errors.Join(fmt.Errorf("desk: claim %s meta: %w", describe(name), err), werr, rerr)
	}
	// The item has left pending/ whatever happens next (run, changed, or
	// refused), so the signal raised for it is done.
	defer d.leftPending(meta)

	data, err := readClaimed(d, file)
	var r *refusal
	if errors.As(err, &r) {
		meta.SkipReason = "refused: " + r.reason
		return nil, errors.Join(err, d.writeMeta(DirRunning, name, meta), d.move(name, kind, DirRunning, DirSkipped))
	}
	if err != nil {
		return nil, d.releaseFailedClaim(name, SkipLaunchFailed, fmt.Errorf("desk: claim %s: read: %w", describe(name), err))
	}
	sum := SHA256Hex(data)
	if sum != meta.SHA256 {
		if err := skipClaimedChanged(d, name, kind, meta, data); err != nil {
			// skipChanged may have written skip_reason=changed before its move
			// failed: the release keeps that reason, so the record still says
			// the bytes changed after approval.
			return nil, d.releaseFailedClaim(name, SkipChanged, err)
		}
		return nil, fmt.Errorf("%w: %s", ErrChanged, describe(name))
	}
	// Replace the claimed inode with one only this desk has written, holding
	// exactly the bytes just verified, as the record of what runs. Whoever
	// held the original open can no longer write the record through it. The
	// run itself reads Content through a pipe, so even a later write to the
	// record by name never reaches a running script.
	if err := stageClaimRecord(d, name, file, data); err != nil {
		return nil, d.releaseFailedClaim(name, SkipLaunchFailed, err)
	}
	return &Claimed{
		Name: name, Kind: kind, SHA256: sum, Content: data, Headers: HeadersFor(kind, data),
		RecordPath: d.abs(path.Join(DirRunning, file)),
	}, nil
}

// claimMeta moves a claimed item's meta into running/. Tests replace it to
// fail that step.
var claimMeta = func(d *Desk, name string) error {
	return d.renameNoReplace(DirPending, DirRunning, name+extMeta)
}

// readClaimed reads a claimed item's bytes from running/. Tests replace it
// to fail that read.
var readClaimed = func(d *Desk, file string) ([]byte, error) {
	data, _, err := d.readItem(DirRunning, file)
	return data, err
}

// skipClaimedChanged moves a claimed item whose bytes changed to skipped/.
// Tests replace it to fail that step.
var skipClaimedChanged = func(d *Desk, name string, kind Kind, meta Meta, found []byte) error {
	return d.skipChanged(DirRunning, name, kind, meta, found)
}

// stageClaimRecord replaces running/<file> with a fresh file holding data.
// Tests replace it to fail that step.
var stageClaimRecord = func(d *Desk, name, file string, data []byte) error {
	tmp, err := d.writeTemp(DirRunning, name, data)
	if err != nil {
		return fmt.Errorf("desk: stage %s: %w", describe(name), err)
	}
	if err := d.root.Rename(tmp, path.Join(DirRunning, file)); err != nil {
		_ = d.root.Remove(tmp)
		return fmt.Errorf("desk: stage %s: %w", describe(name), err)
	}
	return nil
}

// releaseFailedClaim is the end of a claim that failed after the item and
// its meta reached running/: no run will own it, so it is released to
// skipped/ at once with reason (launch-failed, or changed when the bytes
// changed), where the operator sees it and nothing runs it, instead of
// reading as a claim in progress until the grace passes.
// An item already gone from running/ (a failed move to skipped/ that got
// partway) is left alone. cause is returned, joined with any release error.
func (d *Desk) releaseFailedClaim(name, reason string, cause error) error {
	rerr := d.Release(name, reason)
	if errors.Is(rerr, ErrNotFound) {
		rerr = nil
	}
	return errors.Join(cause, rerr)
}

// afterClaimChecks runs between Claim's checks and its renames. Tests
// replace it to land a same-named run in that window.
var afterClaimChecks = func() {}

// beforeRunStart runs after BeginRun has written the owner's pid and before
// it writes RUN-START. Tests replace it to fail that step.
var beforeRunStart = func(string) error { return nil }

// Run is a started run: the item is in running/, its owner recorded in meta,
// and RUN-START written.
type Run struct {
	Name   string
	Kind   Kind
	Meta   Meta
	Events *EventLog
	d      *Desk
	lock   *ownerLock
}

// BeginRun records pid as the owner of a claimed item (the supervisor, or the
// desk itself for a TTY item run in its foreground), with its start time so a
// reused pid never reads as alive, and writes RUN-START. fields are appended
// to the RUN-START line (a batch adds steps= and jobs=).
//
// The caller becomes the owner: BeginRun takes the owner lock (see
// owner_unix.go) and the Run holds it until Finish, so nothing can skip or
// release the item while the run is live. On failure nothing is left
// claiming ownership: the lock is dropped and a pid already written to meta
// is cleared, so the item can be released.
func (d *Desk) BeginRun(name string, pid int, fields ...string) (run *Run, err error) {
	if d.readOnly {
		return nil, ErrReadOnly
	}
	lock, err := d.lockOwner(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			// The item is still here, or gone because someone moved it (and
			// removed the lock file); only in the second case is ours a
			// stray to remove.
			_, ferr := d.findKind(DirRunning, name)
			lock.release(ferr != nil)
		}
	}()
	kind, err := d.findKind(DirRunning, name)
	if err != nil {
		return nil, fmt.Errorf("desk: begin %s: %w", describe(name), err)
	}
	if d.doneTaken(name) {
		// A reused number: the run would append to, or script(1) would
		// truncate, another run's log and events.
		return nil, fmt.Errorf("%w: done/ already holds %s", ErrRefused, describe(name))
	}
	meta, _, err := d.readMeta(DirRunning, name)
	if err != nil {
		return nil, err
	}
	unowned := meta
	now := d.now().UTC()
	meta.Kind, meta.StartedAt, meta.PID, meta.PIDStart = kind, &now, pid, ownStart(pid)
	if err := d.writeMeta(DirRunning, name, meta); err != nil {
		return nil, err
	}
	// From here a failure must take the pid back out of meta.
	undo := func(cause error) error { return errors.Join(cause, d.writeMeta(DirRunning, name, unowned)) }
	if err := beforeRunStart(name); err != nil {
		return nil, undo(err)
	}
	ev, err := d.openEvents(name)
	if errors.Is(err, fs.ErrExist) {
		// Another run of this name wrote its events after the check above.
		return nil, undo(fmt.Errorf("%w: done/ already holds events for %s", ErrRefused, describe(name)))
	}
	if err != nil {
		return nil, undo(err)
	}
	line := fmt.Sprintf("%s id=%s pid=%d", EventRunStart, name, pid)
	if len(fields) > 0 {
		line += " " + strings.Join(fields, " ")
	}
	if err := ev.Emit(line); err != nil {
		_ = ev.Close()
		return nil, undo(fmt.Errorf("desk: write RUN-START for %s: %w", describe(name), err))
	}
	return &Run{Name: name, Kind: kind, Meta: meta, Events: ev, d: d, lock: lock}, nil
}

// Finish ends a run: it stamps ended_at, appends EXIT=<rc> as the log's last
// line, moves the item and its meta to done/, and writes RUN-END last, so a
// watcher that reads RUN-END finds everything else already in place. fields
// are appended to the RUN-END line (a batch adds ok= failed= skipped=).
func (r *Run) Finish(rc int, reason string, fields ...string) error {
	d := r.d
	defer r.Events.Close() //nolint:errcheck // the RUN-END write below reports its own failure
	now := d.now().UTC()
	r.Meta.EndedAt, r.Meta.ExitCode = &now, &rc
	var errs []error
	if err := d.writeMeta(DirRunning, r.Name, r.Meta); err != nil {
		errs = append(errs, err)
	}
	if err := d.appendExit(r.Name, rc); err != nil {
		errs = append(errs, err)
	}
	if err := d.move(r.Name, r.Kind, DirRunning, DirDone); err != nil {
		errs = append(errs, fmt.Errorf("desk: move %s to done/: %w", describe(r.Name), err))
	}
	line := fmt.Sprintf("%s rc=%d reason=%s", EventRunEnd, rc, reason)
	if len(fields) > 0 {
		line += " " + strings.Join(fields, " ")
	}
	if err := r.Events.Emit(line); err != nil {
		errs = append(errs, fmt.Errorf("desk: write RUN-END for %s: %w", describe(r.Name), err))
	}
	if r.lock != nil {
		r.lock.release(true)
		r.lock = nil
	}
	return errors.Join(errs...)
}

// Abandon ends a run that began but cannot go on because its name is taken
// in done/ (the log already exists): the item moves to skipped/ with reason,
// and nothing of another run's in done/ is touched, unlike Finish, which
// would append to that log and rename over that record. The events file this
// run created (exclusively, in BeginRun) is removed with its RUN-START, so
// the done/ entries left are the other run's alone; watch reports the item
// skipped.
func (r *Run) Abandon(reason string) error {
	d := r.d
	discardErr := r.Events.discard(d, r.Name)
	r.Meta.PID, r.Meta.PIDStart, r.Meta.SkipReason = 0, 0, reason
	errs := []error{discardErr, d.writeMeta(DirRunning, r.Name, r.Meta)}
	if err := d.move(r.Name, r.Kind, DirRunning, DirSkipped); err != nil {
		errs = append(errs, fmt.Errorf("desk: move %s to skipped/: %w", describe(r.Name), err))
	} else if r.lock != nil {
		r.lock.release(true)
		r.lock = nil
	}
	if r.lock != nil {
		r.lock.release(false)
		r.lock = nil
	}
	return errors.Join(errs...)
}

// appendExit appends EXIT=<rc> to done/<name>.log on a line of its own, even
// when the output before it did not end in a newline.
func (d *Desk) appendExit(name string, rc int) error {
	if d.readOnly {
		return ErrReadOnly
	}
	p := path.Join(DirDone, name+extLog)
	f, err := d.root.OpenFile(p, os.O_RDWR|os.O_CREATE|os.O_APPEND, fileMode)
	if err != nil {
		return fmt.Errorf("desk: open log for %s: %w", describe(name), err)
	}
	prefix := ""
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			prefix = "\n"
		}
	}
	_, werr := f.WriteString(prefix + "EXIT=" + strconv.Itoa(rc) + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("desk: write EXIT for %s: %w", describe(name), werr)
	}
	return nil
}

// Release moves a claimed item whose run never began (no owner recorded) to
// skipped/ with reason, so a failed launch ends somewhere the operator sees
// it and nothing runs it later. It refuses an item that has an owner: that
// run ends through Finish, or as lost.
func (d *Desk) Release(name, reason string) error {
	if d.readOnly {
		return ErrReadOnly
	}
	kind, err := d.findKind(DirRunning, name)
	if err != nil {
		return err
	}
	lock, held, err := d.tryLockOwnerSettled(name)
	if err != nil {
		return err
	}
	if held {
		return fmt.Errorf("desk: %s has an owner (its lock is held); only a run that never began can be released", describe(name))
	}
	moved := false
	defer func() { lock.release(moved) }()
	meta, _, err := d.readMeta(DirRunning, name)
	if err != nil {
		return err
	}
	if meta.PID != 0 {
		return fmt.Errorf("desk: %s has an owner (pid %d); only a run that never began can be released", describe(name), meta.PID)
	}
	meta.Kind, meta.SkipReason = kind, reason
	if err := d.writeMeta(DirRunning, name, meta); err != nil {
		return err
	}
	if err := d.move(name, kind, DirRunning, DirSkipped); err != nil {
		return fmt.Errorf("desk: release %s: %w", describe(name), err)
	}
	moved = true
	return nil
}

// Who skipped an item, recorded in meta as skipped_by.
const (
	SkippedByDashboard = "dashboard"
	SkippedByCLI       = "cli"
)

// Who claimed an item to run, recorded in meta as run_by (see
// [Desk.SetRunBy]): the dashboard's y and a, or `desk run`.
const (
	RunByDashboard = "dashboard"
	RunByCLI       = "cli"
)

// Skip moves a pending item to skipped/ with reason. A lost running item
// (owner dead, no RUN-END) may be skipped too, which is how a lost run leaves
// running/; it is always recorded as SkipLost, whatever reason says, since a
// run that began must never be re-armed. Skip takes the owner lock first and
// refuses while a live owner holds it. Skip is the dashboard's skip: it
// records skipped_by "dashboard". `desk skip` uses [Desk.SkipNoted].
func (d *Desk) Skip(name, reason string) error {
	_, err := d.skip(name, reason, "", SkippedByDashboard)
	return err
}

// SkipNoteMax caps a skip note.
const SkipNoteMax = 200

// SkipNoted is the CLI's skip: [Desk.Skip] with [SkipOperator], recording
// skipped_by "cli". A pending item is recorded as operator, which
// [Desk.Unskip] can re-arm, and a lost run as [SkipLost], which it cannot.
// note, the one-line reason, is kept in meta as skip_note. It returns the
// reason recorded.
func (d *Desk) SkipNoted(name, note string) (string, error) {
	if strings.ContainsAny(note, "\r\n") {
		return "", errors.New("desk: a skip note must be one line")
	}
	if len([]rune(note)) > SkipNoteMax {
		return "", fmt.Errorf("desk: a skip note must be at most %d characters", SkipNoteMax)
	}
	return d.skip(name, SkipOperator, note, SkippedByCLI)
}

// skip is Skip with a note and an actor; it returns the reason recorded.
func (d *Desk) skip(name, reason, note, by string) (string, error) {
	if d.readOnly {
		return "", ErrReadOnly
	}
	from := DirPending
	var moved, staleMeta bool
	var carried Meta
	kind, err := d.findKind(DirPending, name)
	if errors.Is(err, ErrNotFound) {
		if kind, err = d.findKind(DirRunning, name); err != nil {
			return "", err
		}
		lock, held, err := d.tryLockOwnerSettled(name)
		if err != nil {
			return "", err
		}
		if held {
			return "", fmt.Errorf("desk: %s is running (its owner holds the lock); only a lost run can be skipped", describe(name))
		}
		defer func() { lock.release(moved) }()
		meta, ok, err := d.readMeta(DirRunning, name)
		if errors.Is(err, ErrRefused) {
			// An unreadable hash: judge it as a run with no owner recorded.
			meta, ok, err = Meta{}, true, nil
		}
		if err != nil {
			return "", err
		}
		if !ok {
			// A claim that died between its two renames: its meta is still
			// in pending/. Carry it over and clear it from pending/.
			if meta, staleMeta, err = d.readMeta(DirPending, name); err != nil {
				return "", err
			}
		}
		if !d.lostUnlocked(name, meta) {
			return "", fmt.Errorf("desk: %s is running; only a lost run can be skipped", describe(name))
		}
		from, reason, carried = DirRunning, SkipLost, meta
	} else if err != nil {
		return "", err
	}
	meta, _, err := d.readMeta(from, name)
	if errors.Is(err, ErrRefused) {
		// An unreadable hash must not keep the item from being skipped: the
		// skipped meta starts fresh.
		meta, err = Meta{}, nil
	}
	if err != nil {
		return "", err
	}
	if staleMeta {
		meta = carried
	}
	now := d.now().UTC()
	meta.Kind, meta.SkipReason, meta.SkipNote = kind, reason, note
	meta.SkippedBy, meta.SkippedAt = by, &now
	if err := d.writeMeta(from, name, meta); err != nil {
		return "", err
	}
	if err := d.move(name, kind, from, DirSkipped); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrClaimed
		}
		return "", fmt.Errorf("desk: skip %s: %w", describe(name), err)
	}
	moved = from == DirRunning
	if from == DirPending {
		defer d.leftPending(meta)
	}
	if staleMeta {
		_ = d.root.Remove(metaName(DirPending, name)) // carried over to skipped/ above
	}
	return reason, nil
}

// SkippedMeta reports whether an item called name is in skipped/, and its
// meta (zero when it has none or it cannot be read). It reads only: `desk
// skip` asks it to tell an item that was already skipped from a name that
// never existed.
func (d *Desk) SkippedMeta(name string) (Meta, bool) {
	if _, err := d.findKind(DirSkipped, name); err != nil {
		return Meta{}, false
	}
	meta, _, err := d.readMeta(DirSkipped, name)
	if err != nil {
		return Meta{}, true
	}
	return meta, true
}

// Unskip returns an operator-skipped item to pending/. An item skipped
// because it changed, was refused, or was lost cannot be re-armed.
func (d *Desk) Unskip(name string) error {
	if d.readOnly {
		return ErrReadOnly
	}
	kind, err := d.findKind(DirSkipped, name)
	if err != nil {
		return err
	}
	meta, _, err := d.readMeta(DirSkipped, name)
	if err != nil {
		return err
	}
	if meta.SkipReason != "" && meta.SkipReason != SkipOperator {
		return fmt.Errorf("desk: %s was skipped (%s) and cannot be re-armed; queue a new item", describe(name), meta.SkipReason)
	}
	meta.SkipReason, meta.SkipNote, meta.SkippedBy, meta.SkippedAt = "", "", "", nil
	if err := d.writeMeta(DirSkipped, name, meta); err != nil {
		return err
	}
	if d.exists(path.Join(DirPending, name+kind.Ext())) {
		return fmt.Errorf("desk: %s is already pending", describe(name))
	}
	if err := d.move(name, kind, DirSkipped, DirPending); err != nil {
		return err
	}
	if d.onReturn != nil {
		d.onReturn(meta)
	}
	return nil
}

//go:build unix

package desk

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

var exitLineRe = lazyregexp.New(`^EXIT=(-?[0-9]{1,9})$`)

// Scan reads the queue. It is not read-only, by design: it fixes the hash of
// a hand-dropped pending item the first time it sees it, and moves a pending
// item whose bytes changed since then to skipped/ (skip_reason "changed").
// The exception is a desk from [OpenReadOnly]: there Scan writes nothing,
// computes a missing hash in memory, and reports a changed item as refused
// where it lies instead of moving it.
func (d *Desk) Scan() (*Snapshot, error) {
	now := d.now().UTC()
	snap := &Snapshot{Dir: d.path, Taken: now}

	pending, inRunning, runningEntries, err := d.scanPendingAndRunning(now)
	if err != nil {
		return nil, err
	}
	snap.Pending = pending
	for _, e := range runningEntries {
		name, kind, ok := kindOfFile(e.Name())
		if !ok {
			continue
		}
		inRunning[name] = true
		snap.Running = append(snap.Running, d.runningItem(name, kind))
	}

	if snap.Done, err = d.doneItems(inRunning); err != nil {
		return nil, err
	}

	if snap.Skipped, err = d.skippedItems(); err != nil {
		return nil, err
	}

	slices.SortFunc(snap.Pending, compareItemsByNumber)
	slices.SortFunc(snap.Running, compareItemsByNumber)
	slices.SortFunc(snap.Skipped, compareItemsByNumber)
	slices.SortFunc(snap.Done, func(a, b Item) int { // most recent first
		if c := b.Ended.Compare(a.Ended); c != 0 {
			return c
		}
		return -compareItemsByNumber(a, b)
	})
	return snap, nil
}

func compareItemsByNumber(a, b Item) int {
	if c := a.Number - b.Number; c != 0 {
		return c
	}
	return strings.Compare(a.Name, b.Name)
}

// ScanPending reads only pending/ (corroborated against running/ names and
// direct name lookups in done/ for any pending items), skipping full directory
// scans and file reads of historical done/ and skipped/ items. Its items and
// states match Scan().Pending.
func (d *Desk) ScanPending() ([]Item, error) {
	pending, _, _, err := d.scanPendingAndRunning(d.now().UTC())
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pending, compareItemsByNumber)
	return pending, nil
}

func (d *Desk) scanPendingAndRunning(now time.Time) (pendingItems []Item, inRunning map[string]bool, runningEntries []fs.DirEntry, err error) {
	// An item moved to skipped/ as changed has left pending/, so the hook
	// hears of it once the scan is done: a hook that scans again must not
	// run in the middle of this one.
	var changed []Meta
	defer func() {
		for _, m := range changed {
			d.leftPending(m)
		}
	}()

	// running/ is listed before pending/, so a waiting item whose name a run
	// holds is seen as such (forgectl#1157), and again after it, so an item
	// claimed between the two listings is still shown, as running.
	inRunning, err = d.runningNames()
	if err != nil {
		return nil, nil, nil, err
	}

	pending, err := d.list(DirPending)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, e := range pending {
		name, kind, ok := kindOfFile(e.Name())
		if !ok {
			continue
		}
		it, gone, err := d.sight(name, kind, now)
		if err != nil {
			return nil, nil, nil, err
		}
		if gone {
			changed = append(changed, it.Meta)
			continue
		}
		if it.State == StateWaiting {
			d.hold(&it, inRunning[name])
		}
		pendingItems = append(pendingItems, it)
	}

	afterPendingScan()
	runningEntries, err = d.list(DirRunning)
	if err != nil {
		return nil, nil, nil, err
	}
	claimedSince := map[string]bool{}
	for _, e := range runningEntries {
		name, _, ok := kindOfFile(e.Name())
		if !ok {
			continue
		}
		if !inRunning[name] {
			claimedSince[name] = true
		}
	}
	// An item claimed after it was read from pending/ is listed once, as
	// running.
	if len(claimedSince) > 0 {
		pendingItems = slices.DeleteFunc(pendingItems, func(it Item) bool { return claimedSince[it.Name] })
	}
	return pendingItems, inRunning, runningEntries, nil
}

// firstKindInDir returns the first protocol item kind present in sub under
// alphabetical filename order (.manifest before .sh, matching fs.ReadDir).
func (d *Desk) firstKindInDir(sub, name string) (Kind, bool) {
	if !ValidName(name) {
		return "", false
	}
	for _, k := range [...]Kind{KindBatch, KindScript} {
		if d.exists(path.Join(sub, name+k.Ext())) {
			return k, true
		}
	}
	return "", false
}

func (d *Desk) hasRegularDoneLog(name string) bool {
	if !ValidName(name) && !legacyName(name) {
		return false
	}
	fi, err := d.root.Lstat(path.Join(DirDone, name+extLog))
	return err == nil && fi.Mode().IsRegular()
}

// HasItem reports whether name exists in any state of the desk without
// listing directories or reading item contents.
func (d *Desk) HasItem(name string) bool {
	if _, ok := d.firstKindInDir(DirPending, name); ok {
		return true
	}
	if _, ok := d.firstKindInDir(DirRunning, name); ok {
		return true
	}
	if d.hasRegularDoneLog(name) {
		return true
	}
	_, ok := d.firstKindInDir(DirSkipped, name)
	return ok
}

// PendingMetaSHA returns the sha256 recorded in pending/<name>.meta.json on
// disk, or ("", false) when the item has no recorded pending hash (e.g. a
// hand-dropped item on a read-only desk) or the meta cannot be read.
func (d *Desk) PendingMetaSHA(name string) (string, bool) {
	meta, ok, err := d.readMeta(DirPending, name)
	if err != nil || !ok || meta.SHA256 == "" {
		return "", false
	}
	return meta.SHA256, true
}

// Item looks up one item by name in the same state precedence order as Scan
// (pending, running, done, skipped) without scanning unrelated items.
func (d *Desk) Item(name string) (Item, bool, error) {
	now := d.now().UTC()
	var changed []Meta
	defer func() {
		for _, m := range changed {
			d.leftPending(m)
		}
	}()

	_, runningBefore := d.firstKindInDir(DirRunning, name)
	if kind, ok := d.firstKindInDir(DirPending, name); ok {
		it, gone, err := d.sight(name, kind, now)
		if err != nil {
			return Item{}, false, err
		}
		if gone {
			changed = append(changed, it.Meta)
		} else {
			if it.State == StateWaiting {
				d.hold(&it, runningBefore)
			}
			afterPendingScan()
			if _, runningAfter := d.firstKindInDir(DirRunning, name); runningBefore || !runningAfter {
				return it, true, nil
			}
		}
	}
	if kind, ok := d.firstKindInDir(DirRunning, name); ok {
		return d.runningItem(name, kind), true, nil
	}
	if d.hasRegularDoneLog(name) {
		kind := KindScript
		if d.exists(path.Join(DirDone, name+extManifest)) {
			kind = KindBatch
		}
		return d.buildDoneItem(name, kind, legacyName(name), path.Join(DirDone, name+extLog)), true, nil
	}
	if kind, ok := d.firstKindInDir(DirSkipped, name); ok {
		return d.buildSkippedItem(name, kind), true, nil
	}
	return Item{}, false, nil
}

// Known reports whether the desk has an item called name that an AFTER line
// can wait on: one in pending/ or running/, or a run in done/. A name it
// does not know (a typo, a skipped item) holds an item for ever.
func (d *Desk) Known(name string) bool {
	if !ValidName(name) {
		return false
	}
	for _, sub := range [...]string{DirPending, DirRunning} {
		if _, err := d.findKind(sub, name); err == nil {
			return true
		}
	}
	// A run in done/ counts only with the exit code the desk recorded: a
	// legacy run (an EXIT= line in its log, no meta) never satisfies AFTER.
	_, ok := d.doneExit(name)
	return ok
}

// runningNames is the set of item names in running/.
func (d *Desk) runningNames() (map[string]bool, error) {
	entries, err := d.list(DirRunning)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, e := range entries {
		if name, _, ok := kindOfFile(e.Name()); ok {
			names[name] = true
		}
	}
	return names, nil
}

// refusedNameTaken is the refusal of a pending item whose name a run already
// holds, in running/ or done/: claiming it would rename over that run's
// record, or its run would be skipped as name-reused once approved. It stays
// refused while that name is in running/ or done/; the operator skips it and
// it is queued again under a new number.
const refusedNameTaken = "another item already uses this name"

// hold sets a waiting item's state when it cannot be claimed: refused when
// its name is taken by a run (in running/ or done/) or its "# AFTER:" line
// can never be met, held (it clears on its own) while an item its AFTER line
// names has not finished with exit 0. Either way it stays in pending/.
func (d *Desk) hold(it *Item, running bool) {
	if running || d.doneTaken(it.Name) {
		it.State, it.Refusal = StateRefused, refusedNameTaken
		return
	}
	why, permanent := d.unmetAfter(it.Name, it.After)
	switch {
	case why == "":
	case permanent:
		it.State, it.Refusal = StateRefused, why
	default:
		it.State, it.Hold = StateHeld, why
	}
}

// unmetAfter checks an item's AFTER names, in order, and says which one is
// not yet done with exit 0, or "" when all are. permanent is set for an AFTER
// line that can never be met (a bad name, the item itself, too many names).
func (d *Desk) unmetAfter(name string, after []string) (why string, permanent bool) {
	if len(after) > MaxAfter {
		return fmt.Sprintf("its AFTER line names more than %d items", MaxAfter), true
	}
	for _, a := range after {
		if !ValidName(a) {
			return "its AFTER line names " + strconv.Quote(describe(a)) + ", which is not an item name", true
		}
		if a == name {
			return "its AFTER line names the item itself", true
		}
	}
	for _, a := range after {
		if _, err := d.findKind(DirRunning, a); err == nil {
			return "waits on " + a + ", which is still running", false
		}
		rc, ok := d.doneExit(a)
		switch {
		case !ok:
			return "waits on " + a + ", which has not finished", false
		case rc != 0:
			return "waits on " + a + ", which finished with exit " + strconv.Itoa(rc) + ", not 0", false
		}
	}
	return "", false
}

// doneExit returns the exit code the desk recorded for the finished run
// called name: meta.exit_code in done/, written by the run's owner. ok is
// false when there is none. The log's EXIT= line is never read here: the
// script writes the log, so a run could print the line that releases the
// items after it.
func (d *Desk) doneExit(name string) (rc int, ok bool) {
	meta, found, err := d.readMeta(DirDone, name)
	if err != nil || !found || meta.ExitCode == nil {
		return 0, false
	}
	return *meta.ExitCode, true
}

// afterPendingScan runs between Scan's read of pending/ and its second
// listing of running/. Tests replace it to claim an item in that window.
var afterPendingScan = func() {}

func newItem(name string, kind Kind, state State) Item {
	n, stem := SplitName(name)
	return Item{Name: name, Number: n, Stem: stem, Kind: kind, State: state}
}

// sight reads one pending item. gone is true when the item left pending/
// during the scan: claimed by another desk, or moved to skipped/ because it
// changed.
func (d *Desk) sight(name string, kind Kind, now time.Time) (it Item, gone bool, err error) {
	it = newItem(name, kind, StateWaiting)
	data, mtime, err := d.readItem(DirPending, name+kind.Ext())
	var r *refusal
	switch {
	case errors.Is(err, ErrNotFound):
		return it, true, nil
	case errors.As(err, &r):
		it.State, it.Refusal = StateRefused, r.reason
		it.Meta, _, _ = d.readMeta(DirPending, name)
		return it, false, nil
	case err != nil:
		return it, false, err
	}
	sum := SHA256Hex(data)
	meta, ok, err := d.readMeta(DirPending, name)
	if errors.As(err, &r) {
		it.State, it.Refusal = StateRefused, r.reason
		return it, false, nil
	}
	if err != nil {
		return it, false, err
	}
	if (!ok || meta.SHA256 == "") && d.readOnly {
		// Read-only: the hash a writing verb would fix now, held in memory.
		meta = Meta{AddedAt: &mtime, SHA256: sum, Lines: lineCount(data), Kind: kind}
	} else if !ok || meta.SHA256 == "" {
		// First sighting of a hand-dropped item: its hash is fixed now. The
		// file's mtime stands in for its arrival. Nothing here ever signalled
		// it, and nothing will: stamping signalled_at keeps `desk add`'s retry
		// from pinging the operator for a file a person put there.
		signalled := now
		meta = Meta{AddedAt: &mtime, SHA256: sum, Lines: lineCount(data), Kind: kind, SignalledAt: &signalled}
		created, err := d.createMeta(DirPending, name, meta)
		if err != nil {
			return it, false, err
		}
		if !created { // another desk, or Add, recorded it first: theirs stands
			if meta, _, err = d.readMeta(DirPending, name); err != nil {
				return it, false, err
			}
		}
	}
	if meta.Kind != "" && meta.Kind != kind {
		it.State, it.Refusal, it.Meta = StateRefused, "another item already uses this name", meta
		return it, false, nil
	}
	if meta.SHA256 != sum && d.readOnly {
		// A writing verb moves it to skipped/ as changed; read-only reports
		// it refused, so it can never look runnable.
		it.State, it.Refusal, it.Meta = StateRefused, "its bytes changed since it was queued", meta
		return it, false, nil
	}
	if meta.SHA256 != sum {
		if err := d.skipChanged(DirPending, name, kind, meta, data); err != nil {
			return it, false, err
		}
		it.Meta = meta
		return it, true, nil
	}
	it.Meta, it.Content, it.Headers = meta, data, HeadersFor(kind, data)
	it.Stale = meta.AddedAt != nil && now.Sub(*meta.AddedAt) > StaleAfter
	return it, false, nil
}

// skipChanged moves an item whose bytes no longer match its hash to
// skipped/, recording the hash and line count of found, the bytes it has now.
// It cannot be re-armed; a new item is queued instead.
func (d *Desk) skipChanged(from, name string, kind Kind, meta Meta, found []byte) error {
	meta.SkipReason, meta.ChangedSHA256, meta.ChangedLines = SkipChanged, SHA256Hex(found), lineCount(found)
	if err := d.writeMeta(from, name, meta); err != nil {
		return err
	}
	if err := d.move(name, kind, from, DirSkipped); err != nil && !isNotExist(err) {
		return fmt.Errorf("desk: move changed item %s to skipped/: %w", name, err)
	}
	return nil
}

func (d *Desk) runningItem(name string, kind Kind) Item {
	it := newItem(name, kind, StateRunning)
	it.Meta, _, _ = d.readMeta(DirRunning, name)
	if data, err := d.readRegular(path.Join(DirRunning, name+kind.Ext()), maxItemBytes); err == nil {
		it.Headers = HeadersFor(kind, data)
	}
	if it.Meta.StartedAt != nil {
		it.Started = *it.Meta.StartedAt
	}
	if d.lost(name, it.Meta) {
		it.State = StateLost
	}
	return it
}

// lost reports a running item whose owner process is gone without writing
// RUN-END, or a claim that never got an owner within ClaimGrace. A held
// owner lock is a live owner, whatever the pid or the clock says.
func (d *Desk) lost(name string, meta Meta) bool {
	if d.ownerAlive(name) {
		return false
	}
	return d.lostUnlocked(name, meta)
}

// lostUnlocked is lost for a caller that already holds the owner lock (or
// has just seen it free).
func (d *Desk) lostUnlocked(name string, meta Meta) bool {
	if meta.PID == 0 {
		return d.ownerless(name, meta)
	}
	if processAlive(meta.PID, meta.PIDStart) {
		return false
	}
	ended, _ := d.hasRunEnd(name)
	return !ended
}

// ownerless reports a running item with no owner recorded whose claim is
// older than ClaimGrace. The claim time is meta's claimed_at, or for a
// claim made before that field existed, the running/ file's mtime (Claim
// writes that file last). A running item with no meta yet (no hash) is a
// claim in progress: Claim moves the item before its meta, and writes
// claimed_at into the pending meta before either move. That pending meta
// times the claim, so a claim that died between the two moves is lost after
// the grace too. With no meta anywhere the item is never lost.
func (d *Desk) ownerless(name string, meta Meta) bool {
	if meta.SHA256 == "" {
		pending, ok, err := d.readMeta(DirPending, name)
		if err != nil || !ok || pending.ClaimedAt == nil {
			return false
		}
		meta = pending
	}
	var at time.Time
	if meta.ClaimedAt != nil {
		at = *meta.ClaimedAt
	} else if kind, err := d.findKind(DirRunning, name); err == nil {
		if fi, err := d.root.Lstat(path.Join(DirRunning, name+kind.Ext())); err == nil {
			at = fi.ModTime()
		}
	}
	return !at.IsZero() && d.now().Sub(at) > ClaimGrace
}

// scanCacheKey identifies a cached done/ or skipped/ item.
type scanCacheKey struct {
	dir  string
	name string
}

// fileSig captures the presence, size, and mtime of one contributing file so a
// cached done/ or skipped/ item is invalidated whenever any of its files is
// added, removed, resized, or rewritten.
type fileSig struct {
	present bool
	size    int64
	modTime time.Time
}

func (a fileSig) equal(b fileSig) bool {
	return a.present == b.present && a.size == b.size && a.modTime.Equal(b.modTime)
}

type scanCacheEntry struct {
	kind    Kind
	legacy  bool
	logSig  fileSig
	metaSig fileSig
	bodySig fileSig
	item    Item
}

func (e scanCacheEntry) matches(kind Kind, legacy bool, logSig, metaSig, bodySig fileSig) bool {
	return e.kind == kind &&
		e.legacy == legacy &&
		e.logSig.equal(logSig) &&
		e.metaSig.equal(metaSig) &&
		e.bodySig.equal(bodySig)
}

// onScanCacheRead runs whenever doneItems or skippedItems parses an item from
// disk instead of serving it from scanCache. Tests replace it to assert that
// unchanged items are not re-read.
var onScanCacheRead = func(dir, name string) {}

// entrySig stats e via its DirEntry.Info. ok is false if stat failed (e.g. the
// file vanished mid-scan), which tells the caller to skip caching this item.
func entrySig(e fs.DirEntry, present bool) (fileSig, bool) {
	if !present {
		return fileSig{}, true
	}
	fi, err := e.Info()
	if err != nil {
		return fileSig{}, false
	}
	return fileSig{present: true, size: fi.Size(), modTime: fi.ModTime()}, true
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

func cloneIntPtr(n *int) *int {
	if n == nil {
		return nil
	}
	cp := *n
	return &cp
}

// cloneItem returns an independent copy of it so callers mutating a Snapshot
// cannot corrupt entries held in scanCache.
func cloneItem(it Item) Item {
	out := it
	out.After = slices.Clone(it.After)
	out.Content = slices.Clone(it.Content)
	out.ExitCode = cloneIntPtr(it.ExitCode)
	out.Meta.AddedAt = cloneTimePtr(it.Meta.AddedAt)
	out.Meta.SkippedAt = cloneTimePtr(it.Meta.SkippedAt)
	out.Meta.StartedAt = cloneTimePtr(it.Meta.StartedAt)
	out.Meta.EndedAt = cloneTimePtr(it.Meta.EndedAt)
	out.Meta.ClaimedAt = cloneTimePtr(it.Meta.ClaimedAt)
	out.Meta.SignalledAt = cloneTimePtr(it.Meta.SignalledAt)
	out.Meta.ExitCode = cloneIntPtr(it.Meta.ExitCode)
	out.Meta.Lines = cloneIntPtr(it.Meta.Lines)
	out.Meta.ChangedLines = cloneIntPtr(it.Meta.ChangedLines)
	return out
}

func (d *Desk) lookupScanCache(key scanCacheKey) (scanCacheEntry, bool) {
	d.scanMu.Lock()
	defer d.scanMu.Unlock()
	if d.scanCache == nil {
		return scanCacheEntry{}, false
	}
	e, ok := d.scanCache[key]
	return e, ok
}

func (d *Desk) syncScanCache(dir string, seen map[string]bool, updates map[scanCacheKey]scanCacheEntry) {
	d.scanMu.Lock()
	defer d.scanMu.Unlock()
	if d.scanCache == nil {
		if len(updates) == 0 {
			return
		}
		d.scanCache = make(map[scanCacheKey]scanCacheEntry, len(updates))
	}
	for k := range d.scanCache {
		if k.dir == dir && !seen[k.name] {
			delete(d.scanCache, k)
		}
	}
	for k, v := range updates {
		d.scanCache[k] = v
	}
}

// doneItems lists history: one item per done/<name>.log, except names still
// in running/ (a running item's log is already in done/).
func (d *Desk) doneItems(inRunning map[string]bool) ([]Item, error) {
	entries, err := d.list(DirDone)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]fs.DirEntry, len(entries))
	for _, e := range entries {
		byName[e.Name()] = e
	}
	var out []Item
	seen := make(map[string]bool)
	var updates map[scanCacheKey]scanCacheEntry
	for _, e := range entries {
		name, found := strings.CutSuffix(e.Name(), extLog)
		legacy := found && legacyName(name)
		if !found || (!ValidName(name) && !legacy) || inRunning[name] || !e.Type().IsRegular() {
			continue
		}
		seen[name] = true
		kind := KindScript
		if _, hasManifest := byName[name+extManifest]; hasManifest {
			kind = KindBatch
		}
		logSig, logOK := entrySig(e, true)
		metaEntry, hasMeta := byName[name+extMeta]
		metaSig, metaOK := entrySig(metaEntry, hasMeta)
		bodyEntry, hasBody := byName[name+kind.Ext()]
		bodySig, bodyOK := entrySig(bodyEntry, hasBody)
		cacheable := logOK && metaOK && bodyOK

		key := scanCacheKey{dir: DirDone, name: name}
		if cacheable {
			if cached, ok := d.lookupScanCache(key); ok && cached.matches(kind, legacy, logSig, metaSig, bodySig) {
				out = append(out, cloneItem(cached.item))
				continue
			}
		}

		onScanCacheRead(DirDone, name)
		it := d.buildDoneItem(name, kind, legacy, path.Join(DirDone, e.Name()))
		if cacheable {
			if updates == nil {
				updates = make(map[scanCacheKey]scanCacheEntry)
			}
			updates[key] = scanCacheEntry{
				kind:    kind,
				legacy:  legacy,
				logSig:  logSig,
				metaSig: metaSig,
				bodySig: bodySig,
				item:    cloneItem(it),
			}
		}
		out = append(out, it)
	}
	d.syncScanCache(DirDone, seen, updates)
	return out, nil
}

// skippedItems lists items in skipped/, reusing cached entries whose item file
// and sidecar meta have not changed since the previous Scan.
func (d *Desk) skippedItems() ([]Item, error) {
	entries, err := d.list(DirSkipped)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]fs.DirEntry, len(entries))
	for _, e := range entries {
		byName[e.Name()] = e
	}
	var out []Item
	seen := make(map[string]bool)
	var updates map[scanCacheKey]scanCacheEntry
	for _, e := range entries {
		name, kind, ok := kindOfFile(e.Name())
		if !ok {
			continue
		}
		seen[name] = true
		bodySig, bodyOK := entrySig(e, true)
		metaEntry, hasMeta := byName[name+extMeta]
		metaSig, metaOK := entrySig(metaEntry, hasMeta)
		cacheable := bodyOK && metaOK

		key := scanCacheKey{dir: DirSkipped, name: name}
		if cacheable {
			if cached, ok := d.lookupScanCache(key); ok && cached.matches(kind, false, fileSig{}, metaSig, bodySig) {
				out = append(out, cloneItem(cached.item))
				continue
			}
		}

		onScanCacheRead(DirSkipped, name)
		it := d.buildSkippedItem(name, kind)
		if cacheable {
			if updates == nil {
				updates = make(map[scanCacheKey]scanCacheEntry)
			}
			updates[key] = scanCacheEntry{
				kind:    kind,
				metaSig: metaSig,
				bodySig: bodySig,
				item:    cloneItem(it),
			}
		}
		out = append(out, it)
	}
	d.syncScanCache(DirSkipped, seen, updates)
	return out, nil
}

func (d *Desk) buildDoneItem(name string, kind Kind, legacy bool, logPath string) Item {
	it := newItem(name, kind, StateDone)
	it.Legacy = legacy
	it.Meta, _, _ = d.readMeta(DirDone, name)
	if data, err := d.readRegular(path.Join(DirDone, name+kind.Ext()), maxItemBytes); err == nil {
		it.Headers = HeadersFor(kind, data)
	}
	if it.Meta.ExitCode != nil {
		it.ExitCode = it.Meta.ExitCode
	} else if line, err := d.lastLine(logPath); err == nil { // legacy: no rc in meta
		if m := exitLineRe.FindStringSubmatch(line); m != nil {
			rc, _ := strconv.Atoi(m[1])
			it.ExitCode = &rc
		}
	}
	d.fillTimes(&it, logPath)
	return it
}

func (d *Desk) buildSkippedItem(name string, kind Kind) Item {
	it := newItem(name, kind, StateSkipped)
	it.Meta, _, _ = d.readMeta(DirSkipped, name)
	if data, err := d.readRegular(path.Join(DirSkipped, name+kind.Ext()), maxItemBytes); err == nil {
		it.Headers = HeadersFor(kind, data)
	}
	return it
}

// fillTimes sets Started and Ended from meta, or for a legacy item from the
// log: its birth time (created when the run started) and its mtime (last
// written when it ended).
func (d *Desk) fillTimes(it *Item, logPath string) {
	if it.Meta.StartedAt != nil {
		it.Started = *it.Meta.StartedAt
	}
	if it.Meta.EndedAt != nil {
		it.Ended = *it.Meta.EndedAt
	}
	if !it.Started.IsZero() && !it.Ended.IsZero() {
		return
	}
	f, err := d.openRegular(logPath)
	if err != nil {
		return
	}
	defer f.Close() //nolint:errcheck // read-only
	if it.Started.IsZero() {
		if born, ok := fileBirth(f); ok {
			it.Started = born
		}
	}
	if it.Ended.IsZero() {
		if fi, err := f.Stat(); err == nil {
			it.Ended = fi.ModTime().UTC()
		}
	}
}

func isNotExist(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

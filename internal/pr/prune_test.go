package pr

// Test plan for prune.go (forgectl#503)
//
// parseAsideAge (Classification: pure, name-derived age)
//   [x] The two names freeAsideName can produce, and every near-miss
//   [x] An unparseable name yields no time, so the caller lists and keeps it
// parseRetention (Classification: pure, operator-supplied window)
//   [x] <N>d and every time.ParseDuration form; zero and negative refuse
// compactLines (Classification: what compaction may drop, through both
//   streaming passes — scanRepairLog and copyKept)
//   [x] A settled pair past the cutoff drops
//   [x] An UNPAIRED intent is kept at any age — it is the dangling signal
//   [x] An unparseable line is kept — nothing may drop what it cannot read
//   [x] A zero-TS row is kept — no age could be established
//   [x] An in-window pair is kept
// Prune (Classification: destructive sweep; refuses on uncertainty)
//   [x] A young set-aside file is listed, never removed
//   [x] A live window refuses THAT item; the file stays on disk, exit 0
//   [x] An unreadable window list refuses ref-bearing items only
//   [x] The intent row precedes the unlink and carries the record's bytes
//   [x] A failed intent row removes nothing
//   [x] A byte mismatch against the pinned re-read refuses
//   [x] A same-bytes copy swapped in after the Lstat is refused on identity,
//       at the pin read and at the removal re-read (#791)
//   [x] A compaction rename failure leaves the old log intact and readable
//   [x] Compaction's own intent row survives into the new file
//   [x] An over-long line compacts and survives byte-identical, in place (#544)
//   [x] A '\r' before the newline survives compaction, parsed or not
//   [x] Nothing removable exits 0 off a TTY without --yes
//   [x] --dry-run off a TTY without --yes touches nothing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
)

func TestParseAsideAge(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   string
		wantOK  bool
		wantSec int64
	}{
		{"plain timestamp", "o-r-1-1.json" + unreadableSuffix + "1757000000", true, 1757000000},
		{"timestamp with the collision suffix", "o-r-1-1.json" + unreadableSuffix + "1757000000-a1b2c3d4e5f60718", true, 1757000000},
		{"an ordinary record", "o-r-1-1.json", false, 0},
		{"the prefix does not end in .json", "o-r-1-1" + unreadableSuffix + "123", false, 0},
		{"no timestamp at all", "o-r-1-1.json" + unreadableSuffix, false, 0},
		{"a non-numeric timestamp", "o-r-1-1.json" + unreadableSuffix + "abc", false, 0},
		{"an overflowing timestamp", "o-r-1-1.json" + unreadableSuffix + "99999999999999999999", false, 0},
		{"a short collision suffix", "o-r-1-1.json" + unreadableSuffix + "1757000000-a1b2", false, 0},
		{"a non-hex collision suffix", "o-r-1-1.json" + unreadableSuffix + "1757000000-zzzzzzzzzzzzzzzz", false, 0},
		{"a negative timestamp", "o-r-1-1.json" + unreadableSuffix + "-1757000000", false, 0},
		{"the log itself", repairLogName, false, 0},
		// An epoch-era stamp is a clock that lied, not a 56-year-old file: a
		// host that set the record aside before NTP synced names a brand-new
		// record at 1970, and believing that age would unlink it on the first
		// sweep. Undated, therefore listed and kept.
		{"the epoch itself", "o-r-1-1.json" + unreadableSuffix + "0", false, 0},
		{"one second after the epoch", "o-r-1-1.json" + unreadableSuffix + "1", false, 0},
		{"one second below the floor", "o-r-1-1.json" + unreadableSuffix + strconv.FormatInt(asideStampFloor-1, 10), false, 0},
		{"the floor itself", "o-r-1-1.json" + unreadableSuffix + strconv.FormatInt(asideStampFloor, 10), true, asideStampFloor},
		{"one second above the floor", "o-r-1-1.json" + unreadableSuffix + strconv.FormatInt(asideStampFloor+1, 10), true, asideStampFloor + 1},
		// A future stamp is readable and believed; the age comes out negative,
		// so the sweep keeps it as young rather than removing it.
		{"a future stamp", "o-r-1-1.json" + unreadableSuffix + "4102444800", true, 4102444800},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseAsideAge(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("parseAsideAge(%q) ok = %v, want %v", tc.input, ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if got.Unix() != tc.wantSec {
				t.Errorf("parseAsideAge(%q) = %d, want %d", tc.input, got.Unix(), tc.wantSec)
			}
		})
	}
}

func TestParseRetention(t *testing.T) {
	for _, tc := range []struct {
		input   string
		want    time.Duration
		wantErr bool
	}{
		{"30d", 30 * 24 * time.Hour, false},
		{"720h", 720 * time.Hour, false},
		{"1h30m", 90 * time.Minute, false},
		{"1h", time.Hour, false},
		{"0", 0, true},
		{"0d", 0, true},
		{"-1d", 0, true},
		{"-1h", 0, true},
		{"d", 0, true},
		{"", 0, true},
		{"30days", 0, true},
		{"1.5d", 0, true},
		// Under the floor. Refusing only zero was a floor in name alone: each
		// of these says "remove everything" just as completely, and each is
		// what a unit typo produces.
		{"1ns", 0, true},
		{"1ms", 0, true},
		{"59m", 0, true},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got, err := parseRetention(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseRetention(%q) = %v, want an error", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRetention(%q): %v", tc.input, err)
			}
			if got != tc.want {
				t.Errorf("parseRetention(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

// rowLine renders one audit line the way the log holds it.
func rowLine(t *testing.T, id, outcome string, ts time.Time) []byte {
	t.Helper()
	data, err := marshalRepairRow(RepairRow{
		TS: ts, ID: id, Mode: RepairModePrune, Outcome: outcome, RecordPath: "/tmp/x.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	return bytes.TrimSuffix(data, []byte("\n"))
}

// compactLines runs lines through both streaming passes and splits the
// copy back into lines, so the classification cases below exercise exactly
// the code a compaction runs.
func compactLines(t *testing.T, lines [][]byte, cutoff time.Time) ([][]byte, int) {
	t.Helper()
	var data []byte
	for _, line := range lines {
		data = append(append(data, line...), '\n')
	}
	out, kept, dropped := streamCompact(t, data, cutoff)
	keep := [][]byte{}
	if len(out) > 0 {
		keep = bytes.Split(bytes.TrimSuffix(out, []byte("\n")), []byte("\n"))
	}
	if len(keep) != kept {
		t.Fatalf("pass one planned %d kept, the copy holds %d", kept, len(keep))
	}
	return keep, dropped
}

func TestCompactionKeepsAndDrops(t *testing.T) {
	now := fixedTime()
	cutoff := now.Add(-24 * time.Hour)
	old := now.Add(-48 * time.Hour)
	recent := now.Add(-time.Hour)

	t.Run("a settled pair past the cutoff drops", func(t *testing.T) {
		lines := [][]byte{
			rowLine(t, "aaa", repairOutcomeIntent, old),
			rowLine(t, "aaa", repairOutcomeApplied, old),
		}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 2 || len(keep) != 0 {
			t.Fatalf("dropped = %d, kept = %d, want the whole settled pair dropped", dropped, len(keep))
		}
	})

	t.Run("a failed completion settles the pair too", func(t *testing.T) {
		lines := [][]byte{
			rowLine(t, "bbb", repairOutcomeIntent, old),
			rowLine(t, "bbb", repairOutcomeFailed, old),
		}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 2 || len(keep) != 0 {
			t.Fatalf("dropped = %d, kept = %d, want a failed pair dropped too", dropped, len(keep))
		}
	})

	t.Run("an unpaired intent is kept at any age", func(t *testing.T) {
		lines := [][]byte{rowLine(t, "ccc", repairOutcomeIntent, old)}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 0 || len(keep) != 1 {
			t.Fatalf("dropped = %d, kept = %d — a dangling intent is the only pointer left to a clean room",
				dropped, len(keep))
		}
	})

	t.Run("an unparseable line is kept", func(t *testing.T) {
		lines := [][]byte{[]byte("{not json"), rowLine(t, "ddd", repairOutcomeIntent, old), rowLine(t, "ddd", repairOutcomeApplied, old)}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 2 {
			t.Fatalf("dropped = %d, want only the settled pair", dropped)
		}
		if len(keep) != 1 || !bytes.Equal(keep[0], []byte("{not json")) {
			t.Fatalf("keep = %q, want the unreadable line preserved verbatim", keep)
		}
	})

	t.Run("a zero-TS row is kept", func(t *testing.T) {
		lines := [][]byte{
			rowLine(t, "eee", repairOutcomeIntent, time.Time{}),
			rowLine(t, "eee", repairOutcomeApplied, time.Time{}),
		}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 0 || len(keep) != 2 {
			t.Fatalf("dropped = %d, kept = %d — no age could be established, so nothing may drop", dropped, len(keep))
		}
	})

	t.Run("an in-window pair is kept", func(t *testing.T) {
		lines := [][]byte{
			rowLine(t, "fff", repairOutcomeIntent, recent),
			rowLine(t, "fff", repairOutcomeApplied, recent),
		}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 0 || len(keep) != 2 {
			t.Fatalf("dropped = %d, kept = %d, want an in-window pair kept", dropped, len(keep))
		}
	})

	t.Run("a pair straddling the cutoff is kept whole", func(t *testing.T) {
		lines := [][]byte{
			rowLine(t, "ggg", repairOutcomeIntent, old),
			rowLine(t, "ggg", repairOutcomeApplied, recent),
		}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 0 || len(keep) != 2 {
			t.Fatalf("dropped = %d, kept = %d, want the whole pair kept", dropped, len(keep))
		}
	})

	t.Run("a row with no id is kept", func(t *testing.T) {
		lines := [][]byte{rowLine(t, "", repairOutcomeApplied, old)}
		keep, dropped := compactLines(t, lines, cutoff)
		if dropped != 0 || len(keep) != 1 {
			t.Fatalf("dropped = %d, kept = %d — an id-less row can be paired with nothing", dropped, len(keep))
		}
	})
}

// --- Prune, end to end -------------------------------------------------------

// pruneClient is repairClient with a removal confirmer wired, so the gate is
// drivable without a TTY where a test wants it.
func pruneClient(t *testing.T, fake *exec.FakeRunner, opts ...Option) *Client {
	t.Helper()
	base := []Option{
		WithSessionsDir(t.TempDir()), WithFindingsDir(t.TempDir()),
		withRunnerHost(), WithLockWait(2 * time.Second),
		WithTTYCheck(func() bool { return false }),
	}
	return New(fake, append(base, opts...)...)
}

// seedAside writes a set-aside file whose NAME carries the given age, which is
// the only timestamp prune reads: a rename preserves mtime, so mtime dates the
// record's last write rather than the moment it was set aside.
func seedAside(t *testing.T, c *Client, base string, age time.Duration, body []byte) string {
	t.Helper()
	stamp := time.Now().UTC().Add(-age).Unix()
	name := fmt.Sprintf("%s%s%d", base, unreadableSuffix, stamp)
	path := filepath.Join(c.SessionsDir(), name)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func defaultPruneOpts() PruneOpts {
	return PruneOpts{OlderThan: 30 * 24 * time.Hour, LogRetention: 90 * 24 * time.Hour, Yes: true}
}

func TestPrune_AYoungSetAsideIsListedNeverRemoved(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	path := seedAside(t, c, "o-r-1-1.json", time.Hour, []byte("{not json"))

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(report.Items) != 1 {
		t.Fatalf("items = %+v, want the young file listed", report.Items)
	}
	if report.Items[0].Outcome != pruneOutcomeKept {
		t.Errorf("outcome = %q, want %q", report.Items[0].Outcome, pruneOutcomeKept)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("a young set-aside file was removed: %v", serr)
	}
}

func TestPrune_AnUnparseableNameIsListedNeverRemoved(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	path := filepath.Join(c.SessionsDir(), "o-r-1-1.json"+unreadableSuffix+"whenever")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeKept {
		t.Fatalf("items = %+v, want the file listed and kept", report.Items)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("a file whose age could not be read was removed: %v", serr)
	}
}

func TestPrune_RemovesAnOldSetAsideAndWritesTheIntentFirst(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	raw := []byte("{not json")
	path := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, raw)

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeRemoved {
		t.Fatalf("items = %+v, want one removal", report.Items)
	}
	if _, serr := os.Stat(path); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("the file survived a removal: %v", serr)
	}
	rows, err := c.readRepairLog()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 2 {
		t.Fatalf("audit rows = %d, want at least the intent and its completion", len(rows))
	}
	if rows[0].Outcome != repairOutcomeIntent {
		t.Errorf("first row outcome = %q, want the intent to precede the unlink", rows[0].Outcome)
	}
	if rows[0].Mode != RepairModePrune {
		t.Errorf("mode = %q, want %q", rows[0].Mode, RepairModePrune)
	}
	if rows[0].Record != string(raw) {
		t.Errorf("intent row record = %q, want the file's own bytes %q — this is an unlink, and the row is the only trace",
			rows[0].Record, raw)
	}
	if rows[0].RecordBytes != len(raw) {
		t.Errorf("record bytes = %d, want %d", rows[0].RecordBytes, len(raw))
	}
	if rows[1].Outcome != repairOutcomeApplied {
		t.Errorf("second row outcome = %q, want the completion", rows[1].Outcome)
	}
}

// TestPrune_AnAppendFaultBetweenIntentAndUnlinkLeavesADanglingIntent seeds the
// fault BETWEEN the intent and the completion, which is the crash shape the
// intent row exists for: the file is gone and one dangling intent carrying its
// bytes is the whole trace.
func TestPrune_AnAppendFaultBetweenIntentAndUnlinkLeavesADanglingIntent(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	raw := []byte("{not json")
	seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, raw)

	// The first append is the intent; fail the SECOND, which is the completion.
	appends := 0
	original := appendRepairRow
	appendRepairRow = func(f repairLogFile, data []byte) error {
		appends++
		if appends == 2 {
			return errors.New("injected append fault")
		}
		return original(f, data)
	}
	t.Cleanup(func() { appendRepairRow = original })

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeRemoved {
		t.Fatalf("items = %+v, want the removal to have happened", report.Items)
	}
	rows, err := c.readRepairLog()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want exactly the dangling intent: %+v", len(rows), rows)
	}
	if rows[0].Outcome != repairOutcomeIntent {
		t.Errorf("row outcome = %q, want the intent", rows[0].Outcome)
	}
	if rows[0].Record != string(raw) {
		t.Errorf("dangling intent record = %q, want the removed file's bytes", rows[0].Record)
	}
}

// TestPrune_AFailedIntentRowRemovesNothing: the row is the recovery pointer, so
// a removal with no row is the one shape that can lose the bytes outright.
func TestPrune_AFailedIntentRowRemovesNothing(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	path := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, []byte("{not json"))

	original := appendRepairRow
	appendRepairRow = func(repairLogFile, []byte) error { return errors.New("injected append fault") }
	t.Cleanup(func() { appendRepairRow = original })

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune returned %v; a per-item refusal must not fail the sweep", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeRefused {
		t.Fatalf("items = %+v, want the item refused", report.Items)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("the file was removed without a trail: %v", serr)
	}
}

func TestPrune_ALiveWindowRefusesThatItemOnly(t *testing.T) {
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	c := pruneClient(t, &exec.FakeRunner{})
	hostOf(c).put(mustWindowName(t, ref), StateLive)
	hostOf(c).rows[0].ID = testHcID(1, false)
	future := []byte(`{"workspace":"/tmp/forgectl-workflow-x","ref":"o/r#1","agent":"claude",` +
		`"createdAt":"2026-09-12T00:00:00Z","version":3,"phase":"active","revision":4,` +
		`"terminalHost":"hc","windowId":"` + testHcID(1, false) + `"}` + "\n")
	live := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, future)
	refless := seedAside(t, c, "o-r-2-1.json", 60*24*time.Hour, []byte("{not json"))

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v — a refused item is not a failed sweep", err)
	}
	byPath := map[string]PruneItem{}
	for _, it := range report.Items {
		byPath[it.Path] = it
	}
	if got := byPath[live].Outcome; got != pruneOutcomeRefused {
		t.Errorf("outcome for the live-window file = %q, want %q", got, pruneOutcomeRefused)
	}
	if _, serr := os.Stat(live); serr != nil {
		t.Errorf("a refused item was removed: %v", serr)
	}
	if got := byPath[refless].Outcome; got != pruneOutcomeRemoved {
		t.Errorf("outcome for the ref-less file = %q, want %q — one live window refuses one item",
			got, pruneOutcomeRemoved)
	}
}

func TestPrune_AnUnreadableWindowListRefusesOnlyRefBearingItems(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	hostOf(c).listErr = errors.New("the host is gone")
	future := []byte(`{"workspace":"/tmp/forgectl-workflow-x","ref":"o/r#1","agent":"claude",` +
		`"createdAt":"2026-09-12T00:00:00Z","version":3,"phase":"active","revision":4,` +
		`"terminalHost":"hc","windowId":"` + testHcID(1, false) + `"}` + "\n")
	withRef := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, future)
	refless := seedAside(t, c, "o-r-2-1.json", 60*24*time.Hour, []byte("{not json"))

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	byPath := map[string]PruneItem{}
	for _, it := range report.Items {
		byPath[it.Path] = it
	}
	if got := byPath[withRef].Outcome; got != pruneOutcomeRefused {
		t.Errorf("outcome for the ref-bearing file = %q, want %q — an unreadable list is not an absent window",
			got, pruneOutcomeRefused)
	}
	if got := byPath[withRef].Reason; !strings.Contains(got, "could not say") {
		t.Errorf("reason for the ref-bearing file = %q, want the generic unreadable-list text", got)
	}
	if _, serr := os.Stat(withRef); serr != nil {
		t.Errorf("a refused item was removed: %v", serr)
	}
	if got := byPath[refless].Outcome; got != pruneOutcomeRemoved {
		t.Errorf("outcome for the ref-less file = %q, want %q — an unreadable list says nothing about a file "+
			"that names no window", got, pruneOutcomeRemoved)
	}
}

// TestPrune_AByteMismatchAgainstThePinnedRereadRefuses: the removal re-reads
// the file through the pinned directory handle and compares it against the
// bytes the intent row carries. A file that changed under the sweep is no
// longer the thing that was authorized.
func TestPrune_AByteMismatchAgainstThePinnedRereadRefuses(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	path := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, []byte("{not json"))

	original := readAsideBytes
	readAsideBytes = func(root *os.Root, name string) ([]byte, fs.FileInfo, error) {
		_, info, err := original(root, name)
		return []byte("{different"), info, err
	}
	t.Cleanup(func() { readAsideBytes = original })

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeFailed {
		t.Fatalf("items = %+v, want the removal to have failed", report.Items)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("a file that changed under the sweep was removed anyway: %v", serr)
	}
}

// swapAsideForCopy installs beforeAsideRead so that its nth call replaces the
// set-aside file with a same-bytes copy: a new inode, the same name and bytes.
// Call 1 is pinAsideCandidate's read, call 2 removeAsideFile's re-read.
func swapAsideForCopy(t *testing.T, c *Client, nth int) {
	t.Helper()
	calls := 0
	original := beforeAsideRead
	t.Cleanup(func() { beforeAsideRead = original })
	beforeAsideRead = func(name string) {
		calls++
		if calls != nth {
			return
		}
		path := filepath.Join(c.SessionsDir(), name)
		data, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			t.Error(err)
			return
		}
		// Written beside the original and renamed over it, so the copy's inode
		// is allocated while the original's is still in use and cannot reuse
		// its number.
		copyPath := path + ".copy"
		if err := os.WriteFile(copyPath, data, 0o600); err != nil { //nolint:gosec // G703: a name beside the test's own seeded set-aside file
			t.Error(err)
		}
		if err := os.Rename(copyPath, path); err != nil {
			t.Error(err)
		}
	}
}

// A same-bytes copy swapped in between a set-aside file's Lstat and its read
// is refused before its bytes, which match, could approve it (#791). At the
// pin the refusal is the item's (refused); at the removal it lands after the
// intent row (failed). Either way the copy stays on disk.
//
// Mutations that turn it red: drop the os.SameFile(readInfo, info) check in
// pinAsideCandidate (the pin case pins the copy, and the removal's own Lstat
// then refuses it as failed, not refused); or drop the os.SameFile(readInfo,
// cand.info) check in removeAsideFile (the removal case removes the copy).
func TestPrune_ASameBytesCopySwappedInAfterTheLstatIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		nth  int
		want string
	}{
		{"at the pin read", 1, pruneOutcomeRefused},
		{"at the removal re-read", 2, pruneOutcomeFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pruneClient(t, &exec.FakeRunner{})
			path := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, []byte("{not json"))
			swapAsideForCopy(t, c, tc.nth)

			report, err := c.Prune(context.Background(), defaultPruneOpts())
			if err != nil {
				t.Fatalf("Prune: %v", err)
			}
			if len(report.Items) != 1 || report.Items[0].Outcome != tc.want {
				t.Fatalf("items = %+v, want one %q item", report.Items, tc.want)
			}
			if !strings.Contains(report.Items[0].Error, "changed identity") {
				t.Errorf("error = %q, want the identity refusal", report.Items[0].Error)
			}
			if _, serr := os.Stat(path); serr != nil {
				t.Errorf("the swapped-in copy was removed: %v", serr)
			}
		})
	}
}

// seedSettledPair writes one settled pair straight into the log, aged past any
// retention window a test will use.
func seedSettledPair(t *testing.T, c *Client, id string, age time.Duration) {
	t.Helper()
	ts := time.Now().UTC().Add(-age)
	for _, outcome := range []string{repairOutcomeIntent, repairOutcomeApplied} {
		if err := c.appendRepairRowLocked(RepairRow{
			TS: ts, ID: id, Mode: RepairModeRollback, Outcome: outcome, RecordPath: "/tmp/x.json",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrune_CompactionDropsSettledPairsAndKeepsItsOwnIntent(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	seedSettledPair(t, c, "old00000000000a", 200*24*time.Hour)
	seedSettledPair(t, c, "new00000000000b", time.Hour)

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if report.Log.Dropped != 2 {
		t.Errorf("dropped = %d, want the one settled pair past the window", report.Log.Dropped)
	}
	rows, err := c.readRepairLog()
	if err != nil {
		t.Fatal(err)
	}
	var sawOld, sawNew, sawCompaction bool
	for _, r := range rows {
		switch {
		case r.ID == "old00000000000a":
			sawOld = true
		case r.ID == "new00000000000b":
			sawNew = true
		case r.Mode == RepairModePrune:
			sawCompaction = true
		}
	}
	if sawOld {
		t.Error("the settled pair past the window survived compaction")
	}
	if !sawNew {
		t.Error("an in-window pair was dropped")
	}
	if !sawCompaction {
		t.Error("compaction's own intent row did not survive into the new file — nothing records that it happened")
	}
}

// TestPrune_ACompactionRenameFailureLeavesTheOldLogIntact is the sharp edge:
// the log is the only pointer to a possibly-orphaned clean room, so a failed
// rewrite must lose nothing.
func TestPrune_ACompactionRenameFailureLeavesTheOldLogIntact(t *testing.T) {
	fs := newFaultFS(t, "Rename")
	c := pruneClient(t, &exec.FakeRunner{}, WithRecordFS(fs))
	seedSettledPair(t, c, "old00000000000a", 200*24*time.Hour)

	before, err := os.ReadFile(c.repairLogPath()) //nolint:gosec // the test's own t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v — a failed compaction is reported, not fatal", err)
	}
	if report.Log.Outcome != pruneOutcomeFailed {
		t.Errorf("log outcome = %q, want %q", report.Log.Outcome, pruneOutcomeFailed)
	}
	after, err := os.ReadFile(c.repairLogPath()) //nolint:gosec // the test's own t.TempDir
	if err != nil {
		t.Fatalf("the log is unreadable after a failed compaction: %v", err)
	}
	if !bytes.HasPrefix(after, before) {
		t.Fatalf("the old log content did not survive:\nbefore %q\nafter  %q", before, after)
	}
	rows, err := c.readRepairLog()
	if err != nil {
		t.Fatalf("the log no longer reads back: %v", err)
	}
	found := false
	for _, r := range rows {
		if r.ID == "old00000000000a" {
			found = true
		}
	}
	if !found {
		t.Error("the rows the failed compaction would have dropped are gone anyway")
	}
	entries, err := os.ReadDir(c.SessionsDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("a temp log was left behind: %s", e.Name())
		}
	}
}

// appendRawLogLine writes line plus a newline straight onto the audit log,
// bypassing appendRepairRowLocked's 8 KiB cap: an over-long line only ever
// comes from a hand edit or a foreign writer, so the test plays that writer.
func appendRawLogLine(t *testing.T, c *Client, line []byte) {
	t.Helper()
	f, err := os.OpenFile(c.repairLogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the test's own t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(bytes.Clone(line), '\n')); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestPrune_CompactionCarriesAnOverLongLineThroughByteIdentical is
// forgectl#544: one line over maxRepairLogLineBytes used to fail the whole
// read, so --prune refused on every run from then on and the log grew without
// limit. The line must neither block compaction nor be dropped by it — and
// that holds even when the line happens to decode as a settled, expired row,
// because no reader ever shows it, so no reader could have settled it.
func TestPrune_CompactionCarriesAnOverLongLineThroughByteIdentical(t *testing.T) {
	junk := func(*testing.T) []byte { return bytes.Repeat([]byte("x"), 9000) }
	settledIntent := func(t *testing.T) []byte {
		t.Helper()
		row := RepairRow{
			TS: time.Now().UTC().Add(-200 * 24 * time.Hour), ID: "big0000000000c",
			Mode: RepairModeRollback, Outcome: repairOutcomeIntent, RecordPath: "/tmp/x.json",
			Detail: "d",
		}
		base, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		row.Detail = strings.Repeat("d", 1+9000-len(base))
		line, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if len(line) != 9000 {
			t.Fatalf("fixture line is %d bytes, want 9000", len(line))
		}
		return line
	}

	for _, tc := range []struct {
		name string
		line func(*testing.T) []byte
	}{
		{"an unparseable line", junk},
		{"a line that decodes as a settled expired intent", settledIntent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pruneClient(t, &exec.FakeRunner{})
			big := tc.line(t)
			seedSettledPair(t, c, "old00000000000a", 200*24*time.Hour)
			appendRawLogLine(t, c, big)
			seedSettledPair(t, c, "new00000000000b", time.Hour)
			// The expired completion the over-long intent would pair with:
			// were the big line parsed, the two would drop together.
			if err := c.appendRepairRowLocked(RepairRow{
				TS: time.Now().UTC().Add(-200 * 24 * time.Hour), ID: "big0000000000c",
				Mode: RepairModeRollback, Outcome: repairOutcomeApplied, RecordPath: "/tmp/x.json",
			}); err != nil {
				t.Fatal(err)
			}

			report, err := c.Prune(context.Background(), defaultPruneOpts())
			if err != nil {
				t.Fatalf("Prune: %v", err)
			}
			if report.Log.Outcome != pruneOutcomeCompacted {
				t.Fatalf("log outcome = %q (error %q), want %q", report.Log.Outcome, report.Log.Error, pruneOutcomeCompacted)
			}
			if report.Log.Dropped != 2 {
				t.Errorf("dropped = %d, want only the settled pair past the window", report.Log.Dropped)
			}
			after, err := os.ReadFile(c.repairLogPath()) //nolint:gosec // the test's own t.TempDir
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(bytes.TrimSuffix(after, []byte("\n")), []byte("\n"))
			at := -1
			for i, l := range lines {
				if bytes.Equal(l, big) {
					at = i
				}
			}
			if at != 0 {
				t.Fatalf("the over-long line is at index %d of the compacted log, want 0 (first, byte-identical) — log:\n%.300q",
					at, after)
			}
			if bytes.Contains(after, []byte("old00000000000a")) {
				t.Error("the settled pair past the window survived compaction")
			}
			if !bytes.Contains(lines[1], []byte("new00000000000b")) {
				t.Errorf("the row after the over-long line moved: line 1 = %.200q", lines[1])
			}
		})
	}
}

// TestPrune_CompactionKeepsACarriageReturnBeforeTheNewline pins the byte-level
// half of "preserved byte for byte": a '\r' before a line's '\n' is content the
// rewriter must carry through, on a line it cannot parse and on a row it keeps.
// bufio.Scanner's line splitter strips it, which is how the pre-#544 reader
// rewrote a CRLF line as LF.
func TestPrune_CompactionKeepsACarriageReturnBeforeTheNewline(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	unparseable := []byte("{not json\r")
	kept, err := json.Marshal(RepairRow{
		TS: time.Now().UTC().Add(-time.Hour), ID: "crlf000000000d",
		Mode: RepairModeRollback, Outcome: repairOutcomeIntent, RecordPath: "/tmp/x.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	kept = append(kept, '\r')

	seedSettledPair(t, c, "old00000000000a", 200*24*time.Hour)
	appendRawLogLine(t, c, unparseable)
	appendRawLogLine(t, c, kept)

	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if report.Log.Outcome != pruneOutcomeCompacted || report.Log.Dropped != 2 {
		t.Fatalf("log outcome = %q, dropped = %d (error %q), want %q dropping the settled pair",
			report.Log.Outcome, report.Log.Dropped, report.Log.Error, pruneOutcomeCompacted)
	}
	after, err := os.ReadFile(c.repairLogPath()) //nolint:gosec // the test's own t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	want := append(append(bytes.Clone(unparseable), '\n'), append(bytes.Clone(kept), '\n')...)
	if !bytes.HasPrefix(after, want) {
		t.Fatalf("the CRLF lines did not survive compaction byte-identical and in order:\nwant prefix %q\ngot         %q",
			want, after)
	}
}

func TestPrune_NothingRemovableExitsZeroOffATTYWithoutYes(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	opts := defaultPruneOpts()
	opts.Yes = false

	report, err := c.Prune(context.Background(), opts)
	if err != nil {
		t.Fatalf("Prune: %v — a no-op prune must not refuse off a TTY", err)
	}
	if len(report.Items) != 0 {
		t.Errorf("items = %+v, want none", report.Items)
	}
	if report.Log.Outcome != pruneOutcomeUnchanged {
		t.Errorf("log outcome = %q, want %q", report.Log.Outcome, pruneOutcomeUnchanged)
	}
}

func TestPrune_DryRunOffATTYWithoutYesTouchesNothing(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	path := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, []byte("{not json"))
	seedSettledPair(t, c, "old00000000000a", 200*24*time.Hour)
	before, err := os.ReadFile(c.repairLogPath()) //nolint:gosec // the test's own t.TempDir
	if err != nil {
		t.Fatal(err)
	}

	opts := defaultPruneOpts()
	opts.Yes = false
	opts.DryRun = true
	report, err := c.Prune(context.Background(), opts)
	if err != nil {
		t.Fatalf("Prune --dry-run: %v — there is nothing to confirm", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeWouldRemove {
		t.Fatalf("items = %+v, want one would-remove", report.Items)
	}
	if report.Log.Outcome != pruneOutcomeWouldCompact {
		t.Errorf("log outcome = %q, want %q", report.Log.Outcome, pruneOutcomeWouldCompact)
	}
	if report.Log.Dropped != 2 {
		t.Errorf("would drop %d rows, want 2", report.Log.Dropped)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("--dry-run removed the file: %v", serr)
	}
	after, err := os.ReadFile(c.repairLogPath()) //nolint:gosec // the test's own t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("--dry-run wrote to the log:\nbefore %q\nafter  %q", before, after)
	}
}

func TestPrune_OffATTYWithoutYesRefusesRealWork(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	path := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, []byte("{not json"))

	opts := defaultPruneOpts()
	opts.Yes = false
	if _, err := c.Prune(context.Background(), opts); err == nil {
		t.Fatal("expected a refusal: this unlinks files and there is no terminal to confirm on")
	} else if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("refusal %q does not name --yes", err)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("a refusal removed the file: %v", serr)
	}
}

func TestPrune_TheInteractiveGateHonorsADecline(t *testing.T) {
	var prompted string
	c := pruneClient(t, &exec.FakeRunner{},
		WithTTYCheck(func() bool { return true }),
		WithRemovalConfirmer(func(prompt string) (bool, error) { prompted = prompt; return false, nil }),
	)
	path := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, []byte("{not json"))

	opts := defaultPruneOpts()
	opts.Yes = false
	report, err := c.Prune(context.Background(), opts)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if !strings.Contains(prompted, "1") {
		t.Errorf("prompt %q does not say how much is being removed", prompted)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeDeclined {
		t.Fatalf("items = %+v, want the decline honored", report.Items)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("a declined prune removed the file: %v", serr)
	}
}

// TestPrune_LeavesOrdinaryRecordsAlone is the blast-radius assertion: the sweep
// names set-aside files only, so a live .json record and the lock are untouched.
func TestPrune_LeavesOrdinaryRecordsAlone(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	rec := seedPhaseRecord(t, c, Ref{Owner: "o", Repo: "r", Number: 1}, PhasePreparing, "")
	seedAside(t, c, "o-r-2-1.json", 60*24*time.Hour, []byte("{not json"))

	if _, err := c.Prune(context.Background(), defaultPruneOpts()); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if _, serr := os.Stat(rec); serr != nil {
		t.Errorf("prune touched an ordinary session record: %v", serr)
	}
}

// TestPruneReport_JSONShape holds the contract the CLI encodes.
func TestPruneReport_JSONShape(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Items []map[string]json.RawMessage `json:"items"`
		Log   map[string]json.RawMessage   `json:"log"`
	}
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("report did not round-trip: %v\n%s", err, data)
	}
	if back.Items == nil {
		t.Errorf("items encoded as null, want []: %s", data)
	}
	if back.Log == nil {
		t.Errorf("log encoded as null, want an object: %s", data)
	}
}

// TestPrune_AnEpochEraStampIsListedNeverRemoved is the sweep-level half of the
// floor: a host that set a record aside before its clock synced names it at
// 1970, which reads as decades old and is past every window. The floor routes
// it into the same branch an unreadable name takes.
func TestPrune_AnEpochEraStampIsListedNeverRemoved(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	path := filepath.Join(c.SessionsDir(), "o-r-1-1.json"+unreadableSuffix+"0")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeKept {
		t.Fatalf("items = %+v, want the file listed and kept", report.Items)
	}
	if !strings.Contains(report.Items[0].Reason, "predates") ||
		!strings.Contains(report.Items[0].Reason, "not trusted") {
		t.Errorf("reason = %q, want it to say the clock was not trusted", report.Items[0].Reason)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("a record whose clock lied was unlinked: %v", serr)
	}
}

// TestPrune_AFutureStampIsKeptAsYoung: a stamp ahead of the clock yields a
// negative age, which is inside every window. Kept, not removed.
func TestPrune_AFutureStampIsKeptAsYoung(t *testing.T) {
	c := pruneClient(t, &exec.FakeRunner{})
	stamp := time.Now().UTC().Add(365 * 24 * time.Hour).Unix()
	path := filepath.Join(c.SessionsDir(), "o-r-1-1.json"+unreadableSuffix+strconv.FormatInt(stamp, 10))
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := c.Prune(context.Background(), defaultPruneOpts())
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(report.Items) != 1 || report.Items[0].Outcome != pruneOutcomeKept {
		t.Fatalf("items = %+v, want the file kept", report.Items)
	}
	if _, serr := os.Stat(path); serr != nil {
		t.Errorf("a future-stamped record was unlinked: %v", serr)
	}
}

// TestPrune_TheReasonDistinguishesAnUnreadableNameFromAnUntrustedClock: both
// are kept, but they call for different actions — a hand edit versus an
// unsynced host — so the row must not say the same thing about each.
func TestPrune_TheReasonDistinguishesAnUnreadableNameFromAnUntrustedClock(t *testing.T) {
	unreadable := undatedReason("o-r-1-1.json" + unreadableSuffix + "whenever")
	untrusted := undatedReason("o-r-1-1.json" + unreadableSuffix + "0")
	if unreadable == untrusted {
		t.Fatalf("both causes render the same reason %q", unreadable)
	}
	if !strings.Contains(unreadable, "no readable set-aside timestamp") {
		t.Errorf("unreadable reason = %q", unreadable)
	}
	if !strings.Contains(untrusted, "predates") {
		t.Errorf("untrusted-clock reason = %q", untrusted)
	}
}

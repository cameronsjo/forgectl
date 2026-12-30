//go:build unix

package desk

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestScanCachesDoneAndSkipped(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close() //nolint:errcheck // test cleanup

	// Seed a done script item with meta + log + script, a legacy done log, and a skipped item.
	started := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	ended := started.Add(5 * time.Second)
	rc0 := 0
	if err := d.writeMeta(DirDone, "01-alpha", Meta{
		Kind:      KindScript,
		StartedAt: &started,
		EndedAt:   &ended,
		ExitCode:  &rc0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirDone, "01-alpha.sh"), []byte("#!/bin/bash\n# WHAT: alpha task\n# WHY: test\n# AFTER: 00-prep\necho hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirDone, "01-alpha.log"), []byte("hi\nEXIT=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirDone, "legacy-old.log"), []byte("old\nEXIT=7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.writeMeta(DirSkipped, "02-beta", Meta{
		Kind:       KindScript,
		SkipReason: SkipOperator,
		SkipNote:   "not needed",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirSkipped, "02-beta.sh"), []byte("#!/bin/bash\n# WHAT: beta task\n# WHY: test\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	reads := map[scanCacheKey]int{}
	prevHook := onScanCacheRead
	onScanCacheRead = func(sub, name string) {
		mu.Lock()
		reads[scanCacheKey{dir: sub, name: name}]++
		mu.Unlock()
	}
	t.Cleanup(func() { onScanCacheRead = prevHook })

	resetReads := func() {
		mu.Lock()
		reads = map[scanCacheKey]int{}
		mu.Unlock()
	}

	// First scan: populates cache for all 3 items.
	snap1, err := d.Scan()
	if err != nil {
		t.Fatalf("Scan 1: %v", err)
	}
	if len(snap1.Done) != 2 || len(snap1.Skipped) != 1 {
		t.Fatalf("Scan 1 counts: done=%d skipped=%d, want 2 and 1", len(snap1.Done), len(snap1.Skipped))
	}
	if len(reads) != 3 {
		t.Fatalf("Scan 1 reads = %v, want 3 items read", reads)
	}

	// Second scan: nothing changed -> zero disk reads for done/ and skipped/, identical snapshots.
	resetReads()
	snap2, err := d.Scan()
	if err != nil {
		t.Fatalf("Scan 2: %v", err)
	}
	if len(reads) != 0 {
		t.Fatalf("Scan 2 re-read unchanged items: %v", reads)
	}
	if !reflect.DeepEqual(snap1.Done, snap2.Done) {
		t.Fatalf("Scan 2 Done mismatch:\ngot:  %+v\nwant: %+v", snap2.Done, snap1.Done)
	}
	if !reflect.DeepEqual(snap1.Skipped, snap2.Skipped) {
		t.Fatalf("Scan 2 Skipped mismatch:\ngot:  %+v\nwant: %+v", snap2.Skipped, snap1.Skipped)
	}

	// Mutating a returned Snapshot must not corrupt cached entries.
	for i := range snap2.Done {
		if snap2.Done[i].Name == "01-alpha" {
			snap2.Done[i].After[0] = "mutated"
			*snap2.Done[i].ExitCode = 99
		}
	}
	resetReads()
	snap3, err := d.Scan()
	if err != nil {
		t.Fatalf("Scan 3: %v", err)
	}
	if len(reads) != 0 {
		t.Fatalf("Scan 3 re-read unchanged items: %v", reads)
	}
	if !reflect.DeepEqual(snap1.Done, snap3.Done) {
		t.Fatalf("cache was corrupted by caller mutation:\ngot:  %+v\nwant: %+v", snap3.Done, snap1.Done)
	}

	// Adding a new done item reads only the new item.
	if err := os.WriteFile(filepath.Join(dir, DirDone, "03-gamma.log"), []byte("gamma\nEXIT=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resetReads()
	snap4, err := d.Scan()
	if err != nil {
		t.Fatalf("Scan 4: %v", err)
	}
	if len(snap4.Done) != 3 {
		t.Fatalf("Scan 4 done = %d, want 3", len(snap4.Done))
	}
	wantReads := map[scanCacheKey]int{{dir: DirDone, name: "03-gamma"}: 1}
	if !reflect.DeepEqual(reads, wantReads) {
		t.Fatalf("Scan 4 reads = %v, want %v", reads, wantReads)
	}

	// Modifying an existing skipped item's meta invalidates only that item.
	if err := d.writeMeta(DirSkipped, "02-beta", Meta{
		Kind:       KindScript,
		SkipReason: SkipOperator,
		SkipNote:   "updated note",
	}); err != nil {
		t.Fatal(err)
	}
	resetReads()
	snap5, err := d.Scan()
	if err != nil {
		t.Fatalf("Scan 5: %v", err)
	}
	wantReads = map[scanCacheKey]int{{dir: DirSkipped, name: "02-beta"}: 1}
	if !reflect.DeepEqual(reads, wantReads) {
		t.Fatalf("Scan 5 reads = %v, want %v", reads, wantReads)
	}
	if snap5.Skipped[0].Meta.SkipNote != "updated note" {
		t.Fatalf("Scan 5 SkipNote = %q, want %q", snap5.Skipped[0].Meta.SkipNote, "updated note")
	}

	// Removing items evicts them from scanCache.
	if err := os.Remove(filepath.Join(dir, DirDone, "03-gamma.log")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, DirSkipped, "02-beta.sh")); err != nil {
		t.Fatal(err)
	}
	resetReads()
	snap6, err := d.Scan()
	if err != nil {
		t.Fatalf("Scan 6: %v", err)
	}
	if len(snap6.Done) != 2 || len(snap6.Skipped) != 0 {
		t.Fatalf("Scan 6 counts: done=%d skipped=%d, want 2 and 0", len(snap6.Done), len(snap6.Skipped))
	}
	if len(reads) != 0 {
		t.Fatalf("Scan 6 re-read surviving items: %v", reads)
	}
	d.scanMu.Lock()
	_, gammaCached := d.scanCache[scanCacheKey{dir: DirDone, name: "03-gamma"}]
	_, betaCached := d.scanCache[scanCacheKey{dir: DirSkipped, name: "02-beta"}]
	cacheLen := len(d.scanCache)
	d.scanMu.Unlock()
	if gammaCached || betaCached || cacheLen != 2 {
		t.Fatalf("eviction failed: gamma=%v beta=%v len=%d, want false, false, 2", gammaCached, betaCached, cacheLen)
	}
}

func TestScanCacheConcurrent(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close() //nolint:errcheck // test cleanup

	for i := range 10 {
		name := fmt.Sprintf("%02d-job", i+1)
		if err := os.WriteFile(filepath.Join(dir, DirDone, name+".log"), []byte("ok\nEXIT=0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, DirDone, name+".sh"), []byte("#!/bin/bash\n# WHAT: job\n# WHY: test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10 {
				snap, err := d.Scan()
				if err != nil {
					t.Errorf("Scan: %v", err)
					return
				}
				if len(snap.Done) != 10 {
					t.Errorf("Done = %d, want 10", len(snap.Done))
					return
				}
			}
		})
	}
	wg.Wait()
}

func BenchmarkDeskScanCached(b *testing.B) {
	dir := b.TempDir()
	d, err := Open(dir)
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer d.Close() //nolint:errcheck // benchmark cleanup

	now := time.Now().UTC()
	rc := 0
	for i := range 50 {
		name := fmt.Sprintf("%02d-done", i+1)
		_ = d.writeMeta(DirDone, name, Meta{Kind: KindScript, StartedAt: &now, EndedAt: &now, ExitCode: &rc})
		_ = os.WriteFile(filepath.Join(dir, DirDone, name+".sh"), []byte("#!/bin/bash\n# WHAT: done task\n# WHY: bench\n"), 0o600)
		_ = os.WriteFile(filepath.Join(dir, DirDone, name+".log"), []byte("done\nEXIT=0\n"), 0o600)
	}
	for i := range 20 {
		name := fmt.Sprintf("%02d-skip", i+1)
		_ = d.writeMeta(DirSkipped, name, Meta{Kind: KindScript, SkipReason: SkipOperator})
		_ = os.WriteFile(filepath.Join(dir, DirSkipped, name+".sh"), []byte("#!/bin/bash\n# WHAT: skipped task\n# WHY: bench\n"), 0o600)
	}

	// Warm the cache.
	if _, err := d.Scan(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		if _, err := d.Scan(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestScanPendingSkipsHistoryAndMatchesScan(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close() //nolint:errcheck // test cleanup

	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return now }

	rc0, rc2 := 0, 2
	// Seed done/ and skipped/ history plus dependencies for pending items.
	for i := range 20 {
		name := fmt.Sprintf("%02d-hist", i+20)
		if err := d.writeMeta(DirDone, name, Meta{Kind: KindScript, StartedAt: &now, EndedAt: &now, ExitCode: &rc0}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, DirDone, name+".sh"), []byte("#!/bin/bash\n# WHAT: done\n# WHY: test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, DirDone, name+".log"), []byte("ok\nEXIT=0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.writeMeta(DirDone, "01-ok", Meta{Kind: KindScript, StartedAt: &now, EndedAt: &now, ExitCode: &rc0}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirDone, "01-ok.log"), []byte("EXIT=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.writeMeta(DirDone, "02-fail", Meta{Kind: KindScript, StartedAt: &now, EndedAt: &now, ExitCode: &rc2}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirDone, "02-fail.log"), []byte("EXIT=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirDone, "03-taken.log"), []byte("EXIT=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.writeMeta(DirSkipped, "04-skip", Meta{Kind: KindScript, SkipReason: SkipOperator, SkipNote: "skip"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DirSkipped, "04-skip.sh"), []byte("#!/bin/bash\n# WHAT: skip\n# WHY: test\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	writePending := func(name, body string) {
		t.Helper()
		raw := []byte(body)
		if err := os.WriteFile(filepath.Join(dir, DirPending, name+".sh"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.writeMeta(DirPending, name, Meta{Kind: KindScript, AddedAt: &now, SHA256: SHA256Hex(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	writePending("03-taken", "#!/bin/bash\n# WHAT: name collision\n# WHY: test\necho taken\n")
	writePending("10-wait", "#!/bin/bash\n# WHAT: ready after 01-ok\n# WHY: test\n# AFTER: 01-ok\necho wait\n")
	writePending("11-held", "#!/bin/bash\n# WHAT: held on failed 02-fail\n# WHY: test\n# AFTER: 02-fail\necho held\n")

	var historyReads int
	prevHook := onScanCacheRead
	onScanCacheRead = func(_, _ string) { historyReads++ }
	t.Cleanup(func() { onScanCacheRead = prevHook })

	pending, err := d.ScanPending()
	if err != nil {
		t.Fatalf("ScanPending: %v", err)
	}
	if historyReads != 0 {
		t.Fatalf("ScanPending read %d history items, want 0", historyReads)
	}

	snap, err := d.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if historyReads == 0 {
		t.Fatal("expected full Scan to populate cold history cache")
	}
	if !reflect.DeepEqual(pending, snap.Pending) {
		t.Fatalf("ScanPending != Scan.Pending:\ngot:  %+v\nwant: %+v", pending, snap.Pending)
	}

	// Verify single-item lookups on a cold desk also avoid history scans and match Scan.
	ro, err := OpenReadOnly(dir)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close() //nolint:errcheck // test cleanup
	ro.now = func() time.Time { return now }

	historyReads = 0
	findInSnap := func(name string) (Item, bool) {
		for _, group := range [][]Item{snap.Pending, snap.Running, snap.Done, snap.Skipped} {
			for _, it := range group {
				if it.Name == name {
					return it, true
				}
			}
		}
		return Item{}, false
	}
	for _, name := range []string{"03-taken", "10-wait", "11-held", "01-ok", "02-fail", "04-skip", "99-missing"} {
		want, wantOK := findInSnap(name)
		if gotHas := ro.HasItem(name); gotHas != wantOK {
			t.Fatalf("HasItem(%q) = %v, want %v", name, gotHas, wantOK)
		}
		got, gotOK, err := ro.Item(name)
		if err != nil {
			t.Fatalf("Item(%q): %v", name, err)
		}
		if gotOK != wantOK {
			t.Fatalf("Item(%q) ok = %v, want %v", name, gotOK, wantOK)
		}
		if wantOK && !reflect.DeepEqual(got, want) {
			t.Fatalf("Item(%q) mismatch:\ngot:  %+v\nwant: %+v", name, got, want)
		}
	}
	if historyReads != 0 {
		t.Fatalf("single-item lookups triggered %d history scan reads, want 0", historyReads)
	}
}

func TestOpenSkipsFileSweepOnAlreadyPrivateHistory(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	_ = d.Close()

	doneFile := filepath.Join(dir, DirDone, "01-old.log")
	skipFile := filepath.Join(dir, DirSkipped, "02-old.sh")
	pendFile := filepath.Join(dir, DirPending, "03-hand.sh")
	runFile := filepath.Join(dir, DirRunning, "04-run.sh")
	for _, p := range []string{doneFile, skipFile, pendFile, runFile} {
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o644); err != nil { //nolint:gosec // G302: intentional wide mode under test
			t.Fatal(err)
		}
	}

	// All 4 dirs are already 0700: Open skips per-file sweeps on done/ and skipped/,
	// while still tightening files dropped into pending/ and running/.
	d2, err := Open(dir)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	_ = d2.Close()

	checkMode := func(path string, want os.FileMode) {
		t.Helper()
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Fatalf("%s mode = %04o, want %04o", path, got, want)
		}
	}
	checkMode(doneFile, 0o644)
	checkMode(skipFile, 0o644)
	checkMode(pendFile, 0o600)
	checkMode(runFile, 0o600)

	// If a legacy done/ directory itself has wider permissions, Open tightens both
	// the directory and its files.
	if err := os.Chmod(filepath.Join(dir, DirDone), 0o755); err != nil { //nolint:gosec // G302: legacy mode migration test
		t.Fatal(err)
	}
	d3, err := Open(dir)
	if err != nil {
		t.Fatalf("Open 3: %v", err)
	}
	_ = d3.Close()
	checkMode(filepath.Join(dir, DirDone), 0o700)
	checkMode(doneFile, 0o600)
}

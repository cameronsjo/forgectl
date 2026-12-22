//go:build unix

package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListLedgers(t *testing.T) {
	state := t.TempDir()
	if ids, bad, err := listLedgersAt(state); err != nil || len(ids) != 0 || len(bad) != 0 {
		t.Fatalf("no directory: %v %v %v", ids, bad, err)
	}
	for _, id := range []LedgerID{{"/repo/one", "s1"}, {"/repo/two", "s2"}} {
		l, err := openAt(state, id.Repo, id.Session)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Begin(Row{Name: "w", Branch: "worker/w"}); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(state, "forgectl", "surface")
	// A queue file left by an older build is not a ledger, and stays as it is.
	leftover := []byte(`{"version":1,"rows":[]}`)
	if err := os.WriteFile(filepath.Join(dir, "queue.json"), leftover, 0o600); err != nil {
		t.Fatal(err)
	}
	// A file named like a ledger but holding another key's repo.
	src := filepath.Join(dir, ledgerKey("/repo/one", "s1")+".json")
	//nolint:gosec // G304: a file this test wrote under its own temp dir
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	misnamed := strings.Repeat("0", 32) + ".json"
	//nolint:gosec // G703: writing a file this test owns under its own temp dir
	if err := os.WriteFile(filepath.Join(dir, misnamed), data, 0o600); err != nil {
		t.Fatal(err)
	}
	ids, bad, err := listLedgersAt(state)
	if err != nil {
		t.Fatal(err)
	}
	got := map[LedgerID]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if len(ids) != 2 || !got[LedgerID{"/repo/one", "s1"}] || !got[LedgerID{"/repo/two", "s2"}] {
		t.Fatalf("ids %v", ids)
	}
	if len(bad) != 1 || bad[0] != misnamed {
		t.Fatalf("bad %v, want the misnamed file", bad)
	}
	//nolint:gosec // G304: a file this test wrote under its own temp dir
	if got, err := os.ReadFile(filepath.Join(dir, "queue.json")); err != nil || string(got) != string(leftover) {
		t.Fatalf("queue.json %q, %v; want it untouched", got, err)
	}
}

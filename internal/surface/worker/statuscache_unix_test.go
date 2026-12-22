//go:build unix

package worker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Entries lists only files named for a full lowercase commit id, and Remove
// deletes one only while it is as listed.
func TestStatusCache(t *testing.T) {
	c := StatusCache{stateBase: t.TempDir()}
	const head = "3afe70e8bff88488d3aebd691ffb943829bf676c"
	if got, err := c.Entries(); err != nil || got != nil {
		t.Fatalf("no directory: %+v, %v", got, err)
	}
	dir := filepath.Join(c.stateBase, "forgectl", "surface")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"status-cache-" + head + ".json", "status-cache-3AFE70E8BFF88488D3AEBD691FFB943829BF676C.json", "status-cache-x.json", "queue.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := c.Entries()
	if err != nil || len(entries) != 1 || entries[0].Head != head {
		t.Fatalf("entries %+v, %v; want the one well-named file", entries, err)
	}
	stale := entries[0]
	stale.ModTime = stale.ModTime.Add(-time.Hour)
	if err := c.Remove(stale); !errors.Is(err, ErrStatusCacheChanged) {
		t.Fatalf("remove an entry rewritten since: %v, want ErrStatusCacheChanged", err)
	}
	if err := c.Remove(StatusCacheEntry{Head: "../x"}); !errors.Is(err, ErrBadCacheKey) {
		t.Fatalf("remove a bad key: %v, want ErrBadCacheKey", err)
	}
	if err := c.Remove(entries[0]); err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(entries[0]); err != nil {
		t.Fatalf("remove a missing entry: %v, want nil", err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 3 {
		t.Fatalf("left %v, %v; want the other three files", left, err)
	}
}

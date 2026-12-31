package pr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// storeSnapshot records every entry in dir: name, size, mode, and mtime.
func storeSnapshot(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}
	var rows []string
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, e.Name()+"|"+info.Mode().String()+"|"+info.ModTime().Format(time.RFC3339Nano)+"|"+strconv.FormatInt(info.Size(), 10))
	}
	sort.Strings(rows)
	return strings.Join(rows, "\n")
}

// TestPeekRunning_WritesNothing pins the hub's read: counting a store that
// holds records creates, modifies, and locks nothing — the lifecycle lock
// file included (forgectl#730).
func TestPeekRunning_WritesNothing(t *testing.T) {
	c := testClient(t, ghViewRunner())
	// One record holds a slot; the queued one an older build left does not.
	if _, err := c.Reserve(context.Background(), Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 41}, 4, PrepareOpts{Agent: "claude"}); err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	seedPhaseRecord(t, c, Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 42}, PhaseQueued, "")
	// Setup took the lock; remove its file so the peek is shown not to make it.
	if err := os.Remove(filepath.Join(c.SessionsDir(), lifecycleLockName)); err != nil {
		t.Fatalf("remove setup lock: %v", err)
	}
	before := storeSnapshot(t, c.SessionsDir())

	running, err := c.PeekRunning()
	if err != nil || running != 1 {
		t.Fatalf("PeekRunning = (%d, %v), want (1, nil)", running, err)
	}
	if after := storeSnapshot(t, c.SessionsDir()); after != before {
		t.Errorf("PeekRunning changed the store:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if _, err := os.Lstat(filepath.Join(c.SessionsDir(), lifecycleLockName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("PeekRunning created the lifecycle lock file (lstat err = %v)", err)
	}
}

// TestPeekRunning_UnavailableRatherThanShort pins the refusals: an absent
// store is not created, and one unreadable record makes the count
// unavailable instead of short.
func TestPeekRunning_UnavailableRatherThanShort(t *testing.T) {
	absent := New(ghViewRunner(), WithSessionsDir(filepath.Join(t.TempDir(), "pr-sessions")))
	if _, err := absent.PeekRunning(); !errors.Is(err, ErrPeekUnavailable) {
		t.Errorf("absent store: err = %v, want ErrPeekUnavailable", err)
	}
	if _, err := os.Lstat(absent.SessionsDir()); !errors.Is(err, os.ErrNotExist) {
		t.Error("PeekRunning created an absent sessions dir")
	}

	c := testClient(t, ghViewRunner())
	seedPhaseRecord(t, c, Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 7}, PhaseQueued, "")
	if err := os.WriteFile(filepath.Join(c.SessionsDir(), "torn.json"), []byte(`{"version":2,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PeekRunning(); !errors.Is(err, ErrPeekUnavailable) {
		t.Errorf("torn record: err = %v, want ErrPeekUnavailable", err)
	}
}

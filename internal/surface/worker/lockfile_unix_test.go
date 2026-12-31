//go:build unix

package worker

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLedgerLockRefusesASymlink: a symlink planted at the ledger's lock file
// is refused, not followed, through openLockFile's retry, and its target is
// left untouched.
func TestLedgerLockRefusesASymlink(t *testing.T) {
	l, dir := testLedger(t)
	if err := l.Begin(Row{Name: "w1", Branch: "worker/w1"}); err != nil { // creates the directory and the lock
		t.Fatal(err)
	}
	locks, err := filepath.Glob(filepath.Join(dir, "*.lock"))
	if err != nil || len(locks) != 1 || strings.Contains(filepath.Base(locks[0]), "repo") {
		t.Fatalf("lock files %q, %v; want one", locks, err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(locks[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, locks[0]); err != nil {
		t.Fatal(err)
	}
	if err := l.Begin(Row{Name: "w2", Branch: "worker/w2"}); !errors.Is(err, ErrLedgerUnreadable) {
		t.Errorf("the lock as a symlink: err %v, want ErrLedgerUnreadable", err)
	}
	//nolint:gosec // G304: the test's own temp file
	if got, _ := os.ReadFile(target); string(got) != "x" {
		t.Errorf("the symlink target changed: %q", got)
	}
}

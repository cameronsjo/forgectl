//go:build unix

package privdir_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// TestConcurrentFlockAPFSCreateRace stresses concurrent creation and exclusive
// flocking of brand-new lock file names on APFS, where simultaneous
// openat(O_CREAT) calls on a fresh name spuriously fail with ENOENT ~20% of the
// time unless retried, and verifies strict mutual exclusion across all contenders.
func TestConcurrentFlockAPFSCreateRace(t *testing.T) {
	dir, path := pinnedDir(t)
	const (
		workers = 12
		rounds  = 60
	)

	for round := range rounds {
		lockName := fmt.Sprintf("race-%03d.lock", round)
		pathTarget := filepath.Join(path, fmt.Sprintf("path-%03d.dat", round))
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, workers*2)

		var activeAt, totalAt atomic.Int32
		var activePath, totalPath atomic.Int32

		for range workers {
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				unlock, err := privdir.LockAt(context.Background(), dir, lockName, true, 5*time.Second, 2*time.Millisecond)
				if err != nil {
					errs <- fmt.Errorf("round %d LockAt: %w", round, err)
					return
				}
				if cur := activeAt.Add(1); cur != 1 {
					errs <- fmt.Errorf("round %d LockAt overlap: %d holders", round, cur)
				}
				runtime.Gosched()
				totalAt.Add(1)
				activeAt.Add(-1)
				unlock()
			}()
			go func() {
				defer wg.Done()
				<-start
				err := privdir.WithFileLock(pathTarget, func() error {
					if cur := activePath.Add(1); cur != 1 {
						return fmt.Errorf("round %d WithFileLock overlap: %d holders", round, cur)
					}
					prev := 0
					if raw, rerr := os.ReadFile(filepath.Clean(pathTarget)); rerr == nil && len(raw) > 0 {
						prev, _ = strconv.Atoi(string(raw))
					}
					runtime.Gosched()
					werr := os.WriteFile(pathTarget, []byte(strconv.Itoa(prev+1)), 0o600)
					totalPath.Add(1)
					activePath.Add(-1)
					return werr
				})
				if err != nil {
					errs <- fmt.Errorf("round %d WithFileLock: %w", round, err)
				}
			}()
		}

		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Clean(pathTarget))
		if err != nil {
			t.Fatalf("round %d read target: %v", round, err)
		}
		if got, _ := strconv.Atoi(string(raw)); totalAt.Load() != workers || totalPath.Load() != workers || got != workers {
			t.Fatalf("round %d: totals (%d, %d, file=%d), want %d", round, totalAt.Load(), totalPath.Load(), got, workers)
		}
	}
}

func TestOpenLockRefusesSymlinkAndFIFO(t *testing.T) {
	dir, path := pinnedDir(t)
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(path, "sym.lock")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := privdir.OpenLockAt(dir, "sym.lock", 0o600); !errors.Is(err, privdir.ErrSymlink) {
		t.Errorf("OpenLockAt(symlink) = %v, want ErrSymlink", err)
	}
	if err := privdir.WithFileLock(filepath.Join(path, "sym"), func() error { return nil }); !errors.Is(err, privdir.ErrSymlink) {
		t.Errorf("WithFileLock(symlink) = %v, want ErrSymlink", err)
	}

	fifo := filepath.Join(path, "fifo.lock")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := privdir.OpenLockAt(dir, "fifo.lock", 0o600)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, privdir.ErrNotRegular) {
			t.Errorf("OpenLockAt(fifo) = %v, want ErrNotRegular", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenLockAt blocked on a FIFO")
	}
}

func TestOpenRegularDefenses(t *testing.T) {
	base := t.TempDir()
	good := filepath.Join(base, "secret.env")
	if err := os.WriteFile(good, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := privdir.RegularOpts{
		RequireOwnUID:     true,
		RequireSingleLink: true,
		ForbidPermMask:    0o077,
	}
	f, err := privdir.OpenRegular(good, opts)
	if err != nil {
		t.Fatalf("OpenRegular(good): %v", err)
	}
	_ = f.Close()

	// Hardlink must be refused when RequireSingleLink is set.
	hard := filepath.Join(base, "hard.env")
	if err := os.Link(good, hard); err != nil {
		t.Fatal(err)
	}
	if _, err := privdir.OpenRegular(hard, opts); !errors.Is(err, privdir.ErrHardlinked) {
		t.Errorf("OpenRegular(hardlink) = %v, want ErrHardlinked", err)
	}
	_ = os.Remove(hard)

	// Broad permissions report PermError wrapping ErrPermTooBroad.
	//nolint:gosec // G302: deliberate broad permission fixture
	if err := os.Chmod(good, 0o640); err != nil {
		t.Fatal(err)
	}
	_, err = privdir.OpenRegular(good, opts)
	var pe *privdir.PermError
	if !errors.Is(err, privdir.ErrPermTooBroad) || !errors.As(err, &pe) || pe.Mode != 0o640 {
		t.Errorf("OpenRegular(0640) = %v (pe=%+v), want PermError{0640}", err, pe)
	}

	// Symlink refused by default, admitted only when FollowSymlinks is set.
	if err := os.Chmod(good, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link.env")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if _, err := privdir.OpenRegular(link, privdir.RegularOpts{}); !errors.Is(err, privdir.ErrSymlink) {
		t.Errorf("OpenRegular(symlink) = %v, want ErrSymlink", err)
	}
	f, err = privdir.OpenRegular(link, privdir.RegularOpts{FollowSymlinks: true})
	if err != nil {
		t.Fatalf("OpenRegular(FollowSymlinks): %v", err)
	}
	_ = f.Close()
}

func TestRenameNoReplaceAndAtomicWrites(t *testing.T) {
	dir, path := pinnedDir(t)
	if err := privdir.WriteAtomicAt(dir, "a.json", []byte("one"), privdir.AtomicOpts{Perm: 0o600}); err != nil {
		t.Fatalf("WriteAtomicAt a: %v", err)
	}
	if err := privdir.WriteAtomicAt(dir, "b.json", []byte("two"), privdir.AtomicOpts{Perm: 0o600}); err != nil {
		t.Fatalf("WriteAtomicAt b: %v", err)
	}
	if err := privdir.RenameNoReplace(dir, "a.json", dir, "b.json", true); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("RenameNoReplace over existing target = %v, want fs.ErrExist", err)
	}
	got, err := os.ReadFile(filepath.Clean(filepath.Join(path, "b.json")))
	if err != nil || string(got) != "two" {
		t.Fatalf("existing target modified: %q, %v", got, err)
	}
	if err := privdir.RenameNoReplace(dir, "a.json", dir, "c.json", true); err != nil {
		t.Fatalf("RenameNoReplace to unused target: %v", err)
	}

	// WriteFileAtomic replaces a hardlink rather than writing through it.
	orig := filepath.Join(path, "orig.txt")
	alias := filepath.Join(path, "alias.txt")
	if err := os.WriteFile(orig, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(orig, alias); err != nil {
		t.Fatal(err)
	}
	if err := privdir.WriteFileAtomic(orig, []byte("after"), privdir.AtomicOpts{Perm: 0o600}); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	aliasBytes, err := os.ReadFile(filepath.Clean(alias))
	if err != nil || string(aliasBytes) != "before" {
		t.Errorf("hardlink target was written through: %q, %v", aliasBytes, err)
	}

	// WriteAtomicInRoot works across subdirectories and does not write through hardlinks.
	root, err := privdir.OpenDirRoot(path)
	if err != nil {
		t.Fatalf("OpenDirRoot: %v", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll("sub", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := privdir.WriteAtomicInRoot(root, "sub/SKILL.md", []byte("# Skill\n"), privdir.AtomicOpts{Perm: 0o644}); err != nil {
		t.Fatalf("WriteAtomicInRoot: %v", err)
	}
	skillBytes, err := os.ReadFile(filepath.Clean(filepath.Join(path, "sub", "SKILL.md")))
	if err != nil || string(skillBytes) != "# Skill\n" {
		t.Errorf("WriteAtomicInRoot readback = %q, %v", skillBytes, err)
	}
}

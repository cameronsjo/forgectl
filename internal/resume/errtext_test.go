package resume

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/termsafe/termsafetest"
)

// These tests pin #871 item 2: the errors this package builds around a
// filesystem cause are terminal-safe where they are created, not only where a
// CLI sink renders them, and the render-time termsafe.Error the CLI applies on
// top of them (#867, #870) changes nothing. Each also checks that errors.Is
// and errors.As still reach the filesystem cause through the wrap.

func assertSourceSafe(t *testing.T, err error, cause error) {
	t.Helper()
	if err == nil {
		t.Fatal("want an error, got nil")
	}
	text := err.Error()
	termsafetest.AssertInert(t, "source error", text)
	if again := termsafe.Error(err).Error(); again != text {
		t.Errorf("a render-time termsafe.Error changed the text (double escape):\n first: %s\nsecond: %s", text, again)
	}
	wrapped := fmt.Errorf("resume store operation failed: %v", err)
	if again := termsafe.Error(wrapped).Error(); again != "resume store operation failed: "+text {
		t.Errorf("a %%v wrap then termsafe.Error changed the text:\n got: %s\nwant: resume store operation failed: %s", again, text)
	}
	if cause != nil && !errors.Is(err, cause) {
		t.Errorf("errors.Is(err, %v) = false; the wrap lost the cause: %v", cause, err)
	}
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	if cause != nil && !errors.As(err, &pathErr) && !errors.As(err, &linkErr) {
		t.Errorf("errors.As(err, *fs.PathError or *os.LinkError) = false; the wrap lost the cause: %v", err)
	}
}

func TestUnmark_RemoveErrorIsTerminalSafeAtTheSource(t *testing.T) {
	dir := filepath.Join(t.TempDir(), termsafetest.Hostile("store"))
	id := "abc123"
	if err := os.MkdirAll(filepath.Join(ParkedPath(dir, id), "keep"), 0o700); err != nil {
		t.Skipf("cannot create the hostile fixture directory: %v", err)
	}
	err := Unmark(dir, id)
	if err == nil || !strings.HasPrefix(err.Error(), "take abc123 off the parked list: ") {
		t.Fatalf("want the remove failure, got %v", err)
	}
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("errors.As(err, *fs.PathError) = false: %v", err)
	}
	assertSourceSafe(t, err, pathErr.Err)
}

func TestDefaultPaths_ErrorIsWrappedAtTheSource(t *testing.T) {
	switch runtime.GOOS {
	case "windows", "plan9":
		t.Skip("os.UserHomeDir reads a different variable here")
	}
	for _, tc := range []struct {
		name, home, xdg string
	}{
		{name: "home dir", home: "", xdg: ""},
		{name: "store dir", home: t.TempDir(), xdg: "relative/config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.xdg != "" && runtime.GOOS == "darwin" {
				t.Skip("os.UserConfigDir ignores $XDG_CONFIG_HOME here")
			}
			t.Setenv("HOME", tc.home)
			t.Setenv("XDG_CONFIG_HOME", tc.xdg)
			_, err := DefaultPaths()
			if err == nil {
				t.Fatal("want an error")
			}
			if errors.Unwrap(err) == nil {
				t.Errorf("DefaultPaths returned the raw cause, not a termsafe.Error wrap: %T %v", err, err)
			}
			assertSourceSafe(t, err, nil)
		})
	}
}

func hostileDir(t *testing.T, label string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), termsafetest.Hostile(label))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Skipf("cannot create the hostile fixture directory: %v", err)
	}
	return dir
}

func TestMarkParked_TempFileErrorsAreTerminalSafeAtTheSource(t *testing.T) {
	injected := func(op, path string) error {
		return &fs.PathError{Op: op, Path: path, Err: fs.ErrInvalid}
	}
	for _, tc := range []struct {
		name  string
		setup func()
	}{
		{name: "write", setup: func() {
			saveWrite = func(f *os.File, _ []byte) (int, error) { return 0, injected("write", f.Name()) }
		}},
		{name: "sync", setup: func() {
			saveSync = func(f *os.File) error { return injected("sync", f.Name()) }
		}},
		{name: "close", setup: func() {
			saveClose = func(f *os.File) error {
				_ = f.Close()
				return injected("close", f.Name())
			}
		}},
		{name: "chmod", setup: func() {
			saveChmod = func(name string, _ os.FileMode) error { return injected("chmod", name) }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, s, c, m := saveWrite, saveSync, saveClose, saveChmod
			t.Cleanup(func() { saveWrite, saveSync, saveClose, saveChmod = w, s, c, m })
			tc.setup()
			err := MarkParked(hostileDir(t, "store"), ParkedMark{ID: "abc123", ParkedAt: time.Now()})
			assertSourceSafe(t, err, fs.ErrInvalid)
		})
	}
}

func TestMarkParked_RenameErrorIsTerminalSafeAtTheSource(t *testing.T) {
	dir := hostileDir(t, "store")
	if err := os.MkdirAll(filepath.Join(ParkedPath(dir, "abc123"), "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := MarkParked(dir, ParkedMark{ID: "abc123", ParkedAt: time.Now()})
	var linkErr *os.LinkError
	if !errors.As(err, &linkErr) {
		t.Fatalf("want the rename's *os.LinkError, got %T %v", err, err)
	}
	assertSourceSafe(t, err, linkErr.Err)
}

func TestScan_HistoryOpenErrorIsTerminalSafeAtTheSource(t *testing.T) {
	home := hostileDir(t, "claude")
	history := filepath.Join(home, "history.jsonl")
	if err := os.Symlink(history, history); err != nil {
		t.Skipf("cannot create the fixture symlink: %v", err)
	}
	_, err := Scan(Paths{ClaudeHome: home, StoreDir: filepath.Join(t.TempDir(), "store")}, Opts{})
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("want the history open's *fs.PathError, got %T %v", err, err)
	}
	assertSourceSafe(t, err, pathErr.Err)
}

func TestProjectIndex_ReadErrorIsTerminalSafeAtTheSource(t *testing.T) {
	home := hostileDir(t, "claude")
	if err := os.WriteFile(filepath.Join(home, "projects"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := Paths{ClaudeHome: home}
	for _, idx := range []*projectIndex{nil, {}} {
		_, err := idx.list(p)
		var pathErr *fs.PathError
		if !errors.As(err, &pathErr) {
			t.Fatalf("want the ReadDir *fs.PathError, got %T %v", err, err)
		}
		assertSourceSafe(t, err, pathErr.Err)
		if idx != nil {
			if _, again := idx.list(p); again == nil || again.Error() != err.Error() {
				t.Errorf("the cached error differs: %v vs %v", again, err)
			}
		}
	}
}

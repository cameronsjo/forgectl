//go:build unix

package resume

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
)

// TestReadModes_SkipsAFIFO: a FIFO at the transcript's path has no writer, so
// opening it for reading would block forever. ReadModes must return zero
// without opening it.
//
// Mutation that turns it red: open the path without the regular-file check.
func TestReadModes_SkipsAFIFO(t *testing.T) {
	root := t.TempDir()
	p := Paths{ClaudeHome: filepath.Join(root, ".claude"), StoreDir: filepath.Join(root, "store")}
	cwd := filepath.Join(root, "repo")
	d := filepath.Join(p.projectsDir(), claudeproject.Slug(cwd))
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(d, testSID+".jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan Modes, 1)
	go func() { done <- ReadModes(p, testSID, cwd) }()
	select {
	case got := <-done:
		if got != (Modes{}) {
			t.Errorf("ReadModes = %+v for a FIFO, want zero", got)
		}
	case <-time.After(5 * time.Second):
		// Unblock the stuck open so the goroutine ends with the test.
		if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil { // #nosec G304 -- the test's own FIFO under t.TempDir
			_ = f.Close()
		}
		t.Fatal("ReadModes blocked on a FIFO at the transcript path")
	}
}

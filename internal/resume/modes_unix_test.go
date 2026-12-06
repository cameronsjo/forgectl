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

// mkfifo makes a FIFO at path, skipping the test where that is refused.
func mkfifo(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
}

// returnsWithin runs fn and fails the test if it is still blocked after a
// few seconds, then opens fifo for writing so a stuck read ends with the
// test.
func returnsWithin(t *testing.T, fifo string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil { // #nosec G304 -- the test's own FIFO under t.TempDir
			_ = f.Close()
		}
		t.Fatal("blocked on a FIFO")
	}
}

// TestReadModes_SkipsAFIFO: a FIFO at the transcript's path has no writer, so
// a blocking open would hang. ReadModes must return zero.
//
// Mutation that turns it red: open the path with a plain os.Open.
func TestReadModes_SkipsAFIFO(t *testing.T) {
	root := t.TempDir()
	p := Paths{ClaudeHome: filepath.Join(root, ".claude"), StoreDir: filepath.Join(root, "store")}
	cwd := filepath.Join(root, "repo")
	fifo := filepath.Join(p.projectsDir(), claudeproject.Slug(cwd), testSID+".jsonl")
	mkfifo(t, fifo)
	var got Modes
	returnsWithin(t, fifo, func() { got = ReadModes(p, testSID, cwd) })
	if got != (Modes{}) {
		t.Errorf("ReadModes = %+v for a FIFO, want zero", got)
	}
}

// TestScan_SkipsAFIFOTranscript: the session scan a resume runs first opens
// the same transcript (readTranscript). A FIFO there must not hang it, and
// the session is still listed.
//
// Mutation that turns it red: readTranscript with a plain os.Open.
func TestScan_SkipsAFIFOTranscript(t *testing.T) {
	f := newFixture(t)
	cwd := "/repo/fifo"
	f.history(testSID, cwd, "hello", time.Now().Add(-time.Hour))
	fifo := filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), testSID+".jsonl")
	mkfifo(t, fifo)
	var got []Session
	var err error
	returnsWithin(t, fifo, func() { got, err = Scan(f.Paths, Opts{}) })
	if err != nil || len(got) != 1 || got[0].ID != testSID {
		t.Fatalf("Scan = %v, %v; want the one session listed", got, err)
	}
}

// TestScan_RefusesAFIFOHistory: a FIFO at history.jsonl makes Scan fail at
// once rather than hang.
func TestScan_RefusesAFIFOHistory(t *testing.T) {
	f := newFixture(t)
	fifo := f.Paths.historyPath()
	mkfifo(t, fifo)
	var err error
	returnsWithin(t, fifo, func() { _, err = Scan(f.Paths, Opts{}) })
	if err == nil {
		t.Fatal("Scan succeeded on a FIFO history.jsonl, want an error")
	}
}

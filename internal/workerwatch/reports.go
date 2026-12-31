package workerwatch

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

// CompleteMarker is the last line a finished chief-of-staff report carries.
const CompleteMarker = "REPORT-COMPLETE"

const (
	// reportTailBytes is how much of a report's end is read to find its
	// last line.
	reportTailBytes = 4 << 10
	// maxReportFiles caps how many report files one brief dir lists.
	maxReportFiles = 50
	// maxBriefDirEntries caps how many entries one scan reads from a brief
	// dir, so a worker cannot make every collect list a huge directory.
	maxBriefDirEntries = 4096
)

// reportNameRe matches the report files a brief owes: report.md, or
// report-<topic>.md for a fix round (the chief-of-staff convention).
var reportNameRe = lazyregexp.New(`^report(?:-[A-Za-z0-9._-]{1,64})?\.md$`)

// ReportFile is one report file in a brief dir.
type ReportFile struct {
	Name     string    `json:"name"`
	Complete bool      `json:"complete"`
	Modified time.Time `json:"modified"`
}

// Reports is what a worker's brief dir holds.
type Reports struct {
	// Files is newest first.
	Files []ReportFile `json:"files"`
	// Error says why the dir could not be read; Files is then empty.
	Error string `json:"error,omitempty"`
}

// Newest is the most recently modified report, if any.
func (r Reports) Newest() (ReportFile, bool) {
	if len(r.Files) == 0 {
		return ReportFile{}, false
	}
	return r.Files[0], true
}

// CompleteCount is how many reports end in CompleteMarker.
func (r Reports) CompleteCount() int {
	n := 0
	for _, f := range r.Files {
		if f.Complete {
			n++
		}
	}
	return n
}

// ScanReports lists the report files in dir. Only regular files are read: a
// symlink named report.md is skipped, so the watch reads nothing outside the
// brief dir.
func ScanReports(fsys fs.FS) Reports {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return Reports{Error: readDirReason(err)}
	}
	type candidate struct {
		name string
		size int64
		mod  time.Time
	}
	var cands []candidate
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, "report") || !strings.HasSuffix(name, ".md") || !reportNameRe.MatchString(name) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		cands = append(cands, candidate{name, info.Size(), info.ModTime().UTC()})
	}
	// Sort and cut before opening anything, so the cap bounds the reads too.
	slices.SortStableFunc(cands, func(a, b candidate) int {
		if c := b.mod.Compare(a.mod); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})
	if len(cands) > maxReportFiles {
		cands = cands[:maxReportFiles]
	}
	files := make([]ReportFile, 0, len(cands))
	for _, c := range cands {
		files = append(files, ReportFile{Name: c.name, Complete: endsComplete(fsys, c.name, c.size), Modified: c.mod})
	}
	return Reports{Files: files}
}

// ScanReportDir is ScanReports over a directory on disk.
func ScanReportDir(dir string) Reports {
	if dir == "" {
		return Reports{}
	}
	// The dir is opened once, refusing a symlink a worker could have swapped
	// in, and the listing and every report are read relative to that open.
	d, err := openBriefDir(dir)
	if errors.Is(err, errBriefDirSymlink) {
		return Reports{Error: errBriefDirSymlink.Error()}
	}
	if err != nil {
		return Reports{Error: readDirReason(err)}
	}
	defer d.Close() //nolint:errcheck // read-only descriptor
	return ScanReports(briefDirFS{dir: d})
}

// briefDirFS is an open brief dir as an fs.FS whose Open never follows a
// symlink, never blocks, and refuses anything but a regular file.
type briefDirFS struct{ dir *os.File }

func (b briefDirFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "/") {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	f, err := openReportAt(b.dir, name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close() // refused before any read; the close error adds nothing
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return f, nil
}

func (b briefDirFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "." {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	entries, err := b.dir.ReadDir(maxBriefDirEntries)
	if err != nil && !errors.Is(err, io.EOF) { // EOF: an empty dir
		return nil, err
	}
	out := make([]fs.DirEntry, len(entries))
	for i, e := range entries {
		out[i] = dirEntryAt{DirEntry: e, dir: b.dir}
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	return out, nil
}

// dirEntryAt is a brief-dir entry whose Info stats the name relative to the
// open dir (statAt), not by path: os.File.ReadDir's own Info re-resolves
// the dir's path, which a worker can have swapped for a symlink.
type dirEntryAt struct {
	fs.DirEntry
	dir *os.File
}

func (d dirEntryAt) Info() (fs.FileInfo, error) { return statAt(d.dir, d.Name()) }

// statInfo is the fs.FileInfo statAt builds from a stat of one name.
type statInfo struct {
	name string
	size int64
	mode fs.FileMode
	mod  time.Time
}

func (s statInfo) Name() string       { return s.name }
func (s statInfo) Size() int64        { return s.size }
func (s statInfo) Mode() fs.FileMode  { return s.mode }
func (s statInfo) ModTime() time.Time { return s.mod }
func (s statInfo) IsDir() bool        { return s.mode.IsDir() }
func (s statInfo) Sys() any           { return nil }

func readDirReason(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "the brief dir does not exist"
	case errors.Is(err, fs.ErrPermission):
		return "the brief dir is not readable"
	}
	return "the brief dir could not be read"
}

// endsComplete reports whether the file's last non-blank line is exactly
// CompleteMarker. It reads only the last reportTailBytes.
func endsComplete(fsys fs.FS, name string, _ int64) (complete bool) {
	f, err := fsys.Open(name)
	if err != nil {
		return false
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			complete = false
		}
	}()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false // swapped for something else since the directory read
	}
	curSize := info.Size()
	if curSize <= 0 {
		return false
	}
	if ra, ok := f.(io.ReaderAt); ok {
		offset := max(int64(0), curSize-reportTailBytes)
		buf := make([]byte, curSize-offset)
		n, rerr := ra.ReadAt(buf, offset)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return false
		}
		return LastLineComplete(buf[:n])
	}
	if curSize > reportTailBytes {
		if s, ok := f.(io.Seeker); ok {
			if _, err := s.Seek(curSize-reportTailBytes, io.SeekStart); err != nil {
				return false
			}
		}
	}
	tail, err := io.ReadAll(io.LimitReader(f, reportTailBytes*2))
	if err != nil {
		return false
	}
	return LastLineComplete(tail)
}

// LastLineComplete reports whether text's last non-blank line is exactly
// CompleteMarker (surrounding spaces and a CR allowed).
func LastLineComplete(text []byte) bool {
	text = bytes.TrimRight(text, " \t\r\n")
	if i := bytes.LastIndexByte(text, '\n'); i >= 0 {
		text = text[i+1:]
	}
	return string(bytes.TrimSpace(text)) == CompleteMarker
}

// String is a one-line summary: "none", "2 (1 complete) · newest report.md".
func (r Reports) String() string {
	if r.Error != "" {
		return r.Error
	}
	n, ok := r.Newest()
	if !ok {
		return "none"
	}
	mark := ""
	if n.Complete {
		mark = " " + CompleteMarker
	}
	return fmt.Sprintf("%d (%d complete) · newest %s%s", len(r.Files), r.CompleteCount(), n.Name, mark)
}

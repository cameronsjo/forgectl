package audit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// This file (with its per-platform dirOpenFlags siblings) is the audit
// package's entire filesystem surface, and the only place
// TestAuditSource_NoUnconfinedFilesystemCalls allows a stat, listing or open.
// Everything below the root goes through one *os.Root, so no listing or stat
// resolves outside it, even under a racing symlink swap.

// fsOps is the scanner's whole filesystem surface. ScanInjection binds it to
// an *os.Root; a test binds a failing or counting double to prove no
// metadata arrives any other way.
type fsOps struct {
	// names lists a directory's entry names, sorted, with no per-entry
	// stat: the limit smallest names, plus every name keep reports true for
	// (keep may be nil). The directory is read in batches and never held
	// whole, so memory is bounded by the limit and not by the directory's
	// size (#994); the result is exactly the sorted prefix a whole read
	// would give, so a capped walk visits the same entries.
	names func(dir string, limit int, keep func(string) bool) ([]string, error)
	// lstat describes an entry without following a final symlink.
	lstat func(name string) (fs.FileInfo, error)
	// stat follows a symlink, but only within the root; a target outside it
	// is an error.
	stat func(name string) (fs.FileInfo, error)
	// sniff reports whether the first sniffBytes of a regular file hold
	// privateKeyMarker, reading on to certChainSniffBytes when those hold
	// only certificate blocks. It is the package's only content read: the bytes are
	// cleared before it returns and never leave it, so a caller learns one
	// boolean and nothing of what the file says.
	sniff func(name string) (bool, error)
}

// sniffBytes caps the one content read the package makes, except for a
// file whose first sniffBytes hold only certificate blocks: that read goes
// on up to certChainSniffBytes, past a certificate chain to the key a
// combined PEM puts after it.
const (
	sniffBytes          = 4096
	certChainSniffBytes = 1 << 20
)

// privateKeyMarker ends every PEM private-key BEGIN line: "-----BEGIN
// PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----", "-----BEGIN
// OPENSSH PRIVATE KEY-----", "-----BEGIN ENCRYPTED PRIVATE KEY-----".
var privateKeyMarker = []byte("PRIVATE KEY-----")

// errNotRegular refuses a sniff of anything the open did not find to be a
// regular file: a FIFO or device swapped in after the Lstat.
var errNotRegular = errors.New("not a regular file")

// currentEUID is the effective uid foreign-owner compares against, or -1
// where the platform has none.
func currentEUID() int { return os.Geteuid() }

// openRootOps opens the scan root and returns its fsOps plus the closer the
// caller defers. The root path itself is the caller's and is followed as the
// OS follows any path; nothing below it escapes the Root.
func openRootOps(abs string) (fsOps, func(), error) {
	r, err := os.OpenRoot(abs)
	if err != nil {
		return fsOps{}, nil, fmt.Errorf("open audit root %s: %w", termsafe.QuotePath(abs), termsafe.Error(err))
	}
	return rootOps(r), func() { _ = r.Close() }, nil
}

func rootOps(r *os.Root) fsOps {
	return fsOps{
		names: func(dir string, limit int, keep func(string) bool) ([]string, error) {
			// dirOpenFlags carries O_DIRECTORY|O_NONBLOCK where the platform has
			// them: a directory swapped for a FIFO between the parent's lstat
			// and this open fails fast instead of blocking for a writer.
			f, err := r.OpenFile(dir, dirOpenFlags, 0)
			if err != nil {
				return nil, err
			}
			defer func() { _ = f.Close() }()
			return readNames(f, limit, keep)
		},
		lstat: r.Lstat,
		stat:  r.Stat,
		sniff: func(name string) (bool, error) { return sniffRoot(r, name) },
	}
}

// dirReadBatch is how many names one Readdirnames call asks for.
const dirReadBatch = 256

// readNames reads the directory f in batches of dirReadBatch and returns,
// sorted, the limit smallest names plus every name keep reports true for.
// It holds at most about twice limit names (plus one batch, plus the kept
// names): once that many are pending, it sorts them and drops all but the
// limit smallest, which no later name can push back in.
func readNames(f *os.File, limit int, keep func(string) bool) ([]string, error) {
	var smallest, kept []string
	trim := func() {
		sort.Strings(smallest)
		if len(smallest) > limit {
			clear(smallest[limit:])
			smallest = smallest[:limit]
		}
	}
	for {
		batch, err := f.Readdirnames(dirReadBatch)
		for _, name := range batch {
			if keep != nil && keep(name) {
				kept = append(kept, name)
				continue
			}
			smallest = append(smallest, name)
		}
		if len(smallest)-limit > limit {
			trim()
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	trim()
	out := append(smallest, kept...)
	sort.Strings(out)
	return out, nil
}

// sniffRoot is fsOps.sniff over r. The open carries O_NONBLOCK where the
// platform has it, so a FIFO swapped in after the Lstat cannot block it, and
// the fstat after the open refuses anything that is not a regular file. The
// root confines the open: a symlink swapped in resolves only inside the
// root, and the fstat then judges what was actually opened.
func sniffRoot(r *os.Root, name string) (bool, error) {
	f, err := r.OpenFile(name, fileOpenFlags, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errNotRegular
	}
	// The first window decides. A window of certificate blocks alone, in a
	// file longer than it, is a combined PEM whose key may follow the chain
	// (#1711): the read goes on, window by window, up to
	// certChainSniffBytes. Each window keeps the last bytes of the one
	// before, so a marker split across two reads is still seen.
	buf := make([]byte, sniffBytes)
	defer clear(buf)
	keep, total := 0, 0
	for {
		want := min(len(buf)-keep, certChainSniffBytes-total)
		n, err := io.ReadFull(f, buf[keep:keep+want])
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return false, err
		}
		window := buf[:keep+n]
		if bytes.Contains(window, privateKeyMarker) {
			return true, nil
		}
		total += n
		if n < want || total >= certChainSniffBytes || (total == n && !onlyCertificates(window)) {
			return false, nil
		}
		keep = len(privateKeyMarker) - 1
		copy(buf, window[len(window)-keep:])
	}
}

// pemBegin opens every PEM block's BEGIN line.
var pemBegin = []byte("-----BEGIN ")

// onlyCertificates reports whether every PEM block that begins in window is
// a certificate, and at least one does. A BEGIN line the window cuts off
// before its label ends counts as a certificate, so the read goes on and
// sees the rest of it.
func onlyCertificates(window []byte) bool {
	found := false
	for rest := window; ; {
		i := bytes.Index(rest, pemBegin)
		if i < 0 {
			return found
		}
		rest = rest[i+len(pemBegin):]
		end := bytes.Index(rest, []byte("-----"))
		if end >= 0 && !bytes.HasSuffix(rest[:end], []byte("CERTIFICATE")) {
			return false
		}
		found = true
	}
}

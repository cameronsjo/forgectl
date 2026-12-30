//go:build !unix

package privdir

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// OpenExclusive creates path exclusively for writing off Unix.
func OpenExclusive(path string, perm fs.FileMode) (*os.File, error) {
	if perm == 0 {
		perm = 0o600
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm.Perm()) //nolint:gosec // caller-validated exclusive temp path
}

// CreateTempAt is unavailable off Unix.
func CreateTempAt(int, string, fs.FileMode, func([]byte) (int, error)) (*os.File, string, error) {
	return nil, "", ErrUnsupported
}

// WriteAtomicAt is unavailable off Unix.
func WriteAtomicAt(int, string, []byte, AtomicOpts) error { return ErrUnsupported }

// WriteFileAtomic atomically replaces path with data off Unix via os.CreateTemp
// and os.Rename.
func WriteFileAtomic(path string, data []byte, opts AtomicOpts) error {
	_, err := WriteFileAtomicStat(path, data, opts)
	return err
}

// WriteFileAtomicStat atomically replaces path with data off Unix and returns
// the written temporary file's FileInfo.
func WriteFileAtomicStat(target string, data []byte, opts AtomicOpts) (fs.FileInfo, error) {
	perm := opts.Perm
	if perm == 0 {
		perm = 0o600
	}
	dir := filepath.Dir(target)
	if opts.CreateDirPerm != 0 {
		if err := os.MkdirAll(dir, opts.CreateDirPerm); err != nil {
			return nil, err
		}
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return nil, err
	}
	tmpPath := f.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := f.Chmod(perm.Perm()); err != nil {
		_ = f.Close()
		cleanup()
		return nil, err
	}
	for rem := data; len(rem) > 0; {
		n, werr := f.Write(rem)
		if werr != nil {
			_ = f.Close()
			cleanup()
			return nil, werr
		}
		if n == 0 {
			_ = f.Close()
			cleanup()
			return nil, io.ErrShortWrite
		}
		rem = rem[n:]
	}
	if !opts.NoSync {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			cleanup()
			return nil, err
		}
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		cleanup()
		return nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return nil, err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		cleanup()
		return nil, err
	}
	return info, nil
}

// WriteAtomicInRoot atomically replaces relPath inside root off Unix.
func WriteAtomicInRoot(root *os.Root, relPath string, data []byte, opts AtomicOpts) error {
	perm := opts.Perm
	if perm == 0 {
		perm = 0o600
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Errorf("generate random temp suffix: %w", err)
	}
	tmp := relPath + ".forgectl-tmp-" + hex.EncodeToString(rnd[:])
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm.Perm())
	if err != nil {
		return err
	}
	cleanup := func() { _ = root.Remove(tmp) }
	_, werr := f.Write(data)
	var serr error
	if !opts.NoSync {
		serr = f.Sync()
	}
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		cleanup()
		return err
	}
	if err := root.Rename(tmp, relPath); err != nil {
		cleanup()
		return err
	}
	return nil
}

// StageTempFile creates, fsyncs, and closes a temporary file in dir holding data.
func StageTempFile(dir, pattern string, data []byte, perm fs.FileMode) (string, error) {
	if perm == 0 {
		perm = 0o600
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	if err := f.Chmod(perm.Perm()); err != nil {
		_ = f.Close()
		cleanup()
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return "", err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", err
	}
	return name, nil
}

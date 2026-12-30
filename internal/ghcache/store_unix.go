//go:build unix

package ghcache

import (
	"errors"
	"io"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// store is one entry in the pinned cache directory: name.json, and name.lock,
// the flock that says a process is refetching it.
type store struct {
	dir  int
	name string
}

func openStore(base, name string) (*store, error) {
	dir, err := privdir.Pin(privdir.Spec{Base: base, Leaf: "gh", Mode: 0o700, AncestorMode: 0o755, Create: true})
	if err != nil {
		return nil, err
	}
	return &store{dir: dir, name: name}, nil
}

func (s *store) close() { _ = unix.Close(s.dir) }

// tryLock takes the entry's lock without waiting. The kernel drops it if this
// process dies, and gh never inherits it (the descriptor is close-on-exec).
// ok is false when another process holds it; an error means there is no lock to
// be had, so waiting for it would never end.
func (s *store) tryLock() (unlock func(), ok bool, err error) {
	f, err := privdir.OpenFile(s.dir, s.name+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	ok, err = privdir.TryFlockFile(f, true)
	if err != nil || !ok {
		_ = f.Close()
		return nil, false, err
	}
	return func() { _ = f.Close() }, true, nil
}

// read is the entry's bytes; none when it does not exist.
func (s *store) read() ([]byte, error) {
	f, err := privdir.OpenFile(s.dir, s.name+".json", os.O_RDONLY, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	b, err := io.ReadAll(io.LimitReader(f, maxEntryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxEntryBytes {
		return nil, errors.New("entry is too large")
	}
	return b, nil
}

// write replaces the entry in one rename, so a reader sees the old bytes or
// the new ones. The file is not synced: an entry lost to a crash is only a
// cache miss.
func (s *store) write(b []byte) error {
	return privdir.WriteAtomicAt(s.dir, s.name+".json", b, privdir.AtomicOpts{
		Perm:      0o600,
		NoSync:    true,
		NoDirSync: true,
	})
}

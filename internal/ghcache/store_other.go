//go:build !unix

package ghcache

import "github.com/cameronsjo/forgectl/internal/privdir"

// store is unavailable off Unix, where privdir cannot check a directory: every
// read goes to gh.
type store struct{}

func openStore(string, string) (*store, error) { return nil, privdir.ErrUnsupported }

func (*store) close()                         {}
func (*store) tryLock() (func(), bool, error) { return nil, false, privdir.ErrUnsupported }
func (*store) read() ([]byte, error)          { return nil, privdir.ErrUnsupported }
func (*store) write([]byte) error             { return privdir.ErrUnsupported }

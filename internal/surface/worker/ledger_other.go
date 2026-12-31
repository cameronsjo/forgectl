//go:build !unix

package worker

import (
	"context"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// The ledger's safety rests on openat and O_NOFOLLOW, which this platform
// does not offer, so it refuses rather than writing without them.
type unsupportedStore struct{}

func newFileStore(string, string) store { return unsupportedStore{} }

func (unsupportedStore) read() ([]byte, error) { return nil, privdir.ErrUnsupported }

func (unsupportedStore) update(func([]byte) ([]byte, error)) error { return privdir.ErrUnsupported }

func (unsupportedStore) lockNamed(context.Context, string) (func(), error) {
	return nil, privdir.ErrUnsupported
}

func recordMarkerAt(string, string) error { return privdir.ErrUnsupported }

func markerExistsAt(string, string) (bool, error) { return false, privdir.ErrUnsupported }

func listLedgersAt(string) ([]LedgerID, []string, error) { return nil, nil, privdir.ErrUnsupported }

func confineDir(string) (string, error) { return "", privdir.ErrUnsupported }

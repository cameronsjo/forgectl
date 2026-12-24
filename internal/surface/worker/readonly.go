package worker

import (
	"errors"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/privdir"
)

// A read-only worker's tools are limited by its launch flags, which a resume
// does not carry. So its session id is recorded in a file of its own beside
// the ledgers, and `forgectl resume` and `resume restart` refuse a recorded
// id. It is not kept in the ledger row, because close removes the row while
// the transcript stays resumable. Nothing removes the record.

// ErrBadSessionID reports a session id NewSessionID could not have made.
var ErrBadSessionID = errors.New("worker: not a session id forgectl gives a worker")

// readOnlySessionName is the record file for session id, or ErrBadSessionID.
func readOnlySessionName(id string) (string, error) {
	if len(id) != 36 {
		return "", ErrBadSessionID
	}
	for i, r := range id {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return "", ErrBadSessionID
			}
		default:
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
				return "", ErrBadSessionID
			}
		}
	}
	return "readonly-session-" + id, nil
}

// RecordReadOnlySession records id as a read-only worker's session. The launch
// calls it before the worker starts.
func RecordReadOnlySession(id string) error {
	name, err := readOnlySessionName(id)
	if err != nil {
		return err
	}
	base, err := config.LaunchUsageBase()
	if err != nil {
		return err
	}
	return recordMarkerAt(base, name)
}

// IsReadOnlySession reports whether id is a recorded read-only worker's
// session. An error means it cannot tell, and the caller must not resume.
func IsReadOnlySession(id string) (bool, error) {
	name, err := readOnlySessionName(id)
	if err != nil {
		return false, nil //nolint:nilerr // RecordReadOnlySession accepts no such id, so none is recorded
	}
	base, err := config.LaunchUsageBase()
	if err != nil {
		return false, err
	}
	found, err := markerExistsAt(base, name)
	if errors.Is(err, privdir.ErrUnsupported) {
		// No worker can be launched on this platform either.
		return false, nil
	}
	return found, err
}

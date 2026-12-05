//go:build unix

package desk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
)

// The readers below serve the dashboard: they read through the pinned root,
// never by re-resolving the desk's name, and never change anything. What they
// return is raw script or log text; render it through termsafe.

// BatchStatus reads a batch's done/<name>.d/status.tsv. A batch that has not
// started yet has none: that is ErrNotFound.
func (d *Desk) BatchStatus(name string) ([]StepStatus, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("desk: %q is not an item name (NN-name)", describe(name))
	}
	data, err := d.readCapped(path.Join(DirDone, name+extBatchDir, "status.tsv"), maxMetaBytes)
	if err != nil {
		return nil, err
	}
	return ParseStatusTSV(data), nil
}

// ReadSummary reads a finished batch's done/<name>.d/summary.json. A batch
// that has not finished has none: that is ErrNotFound.
func (d *Desk) ReadSummary(name string) (*Summary, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("desk: %q is not an item name (NN-name)", describe(name))
	}
	data, err := d.readCapped(path.Join(DirDone, name+extBatchDir, "summary.json"), maxMetaBytes)
	if err != nil {
		return nil, err
	}
	var s Summary
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("desk: read summary for %s: %w", describe(name), err)
	}
	// Step ids are printed by `desk status`; one that is not a manifest step
	// id is not something the runner wrote.
	for _, st := range s.Steps {
		if !stepIDRe.MatchString(st.ID) {
			return nil, fmt.Errorf("%w: the summary for %s names a step %q that is not a step id", ErrRefused, describe(name), describe(st.ID))
		}
	}
	return &s, nil
}

// Record returns the bytes of an item that is no longer pending: running/ is
// looked at first, then done/, then skipped/. For a running item this is the
// record of what runs, which is a copy: see [Claimed].
func (d *Desk) Record(name string) ([]byte, Kind, error) {
	for _, sub := range [...]string{DirRunning, DirDone, DirSkipped} {
		kind, err := d.findKind(sub, name)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		data, err := d.readCapped(path.Join(sub, name+kind.Ext()), maxItemBytes)
		return data, kind, err
	}
	return nil, "", ErrNotFound
}

// PendingBytes returns the bytes of the pending item name, read the way a
// claim reads them: through the pinned root, the final component opened
// O_NOFOLLOW, a regular file with one link, at most 1 MiB. A symlink, a hard
// link or an oversized file is ErrRefused; no pending item is ErrNotFound.
// Nothing is moved and no meta is written, so it serves a read-only desk.
func (d *Desk) PendingBytes(name string) ([]byte, error) {
	data, _, err := d.pendingBytes(name)
	return data, err
}

func (d *Desk) pendingBytes(name string) ([]byte, Kind, error) {
	kind, err := d.findKind(DirPending, name)
	if err != nil {
		return nil, "", err
	}
	data, _, err := d.readItem(DirPending, name+kind.Ext())
	return data, kind, err
}

// PendingInfo is what a caller checks before claiming one item by name: see
// [Desk.PendingItem].
type PendingInfo struct {
	// InPending is false when the item exists only in running/, done/ or
	// skipped/; the other fields are then zero.
	InPending bool
	Kind      Kind
	// Meta is the item's pending meta; HasMeta is false for a hand-dropped
	// item no desk has hashed yet, which cannot be claimed.
	Meta    Meta
	HasMeta bool
	// SHA256 is the hash of the bytes read now, which Meta.SHA256 may not
	// match. Headers come from the same bytes.
	SHA256 string
	Headers
}

// PendingItem reads one item read-only, for a check before [Desk.Claim]:
// whether it is in pending/, its kind, its meta (with the hash recorded at
// queue time, or none), and its header lines from the bytes read through
// [Desk.PendingBytes]. It returns ErrNotFound when no protocol directory
// holds the item, and PendingBytes' refusal when the pending file cannot be
// read. Nothing is moved and no meta is written. Claim re-reads and re-checks
// everything, so a change after this read is caught there.
func (d *Desk) PendingItem(name string) (PendingInfo, error) {
	data, kind, err := d.pendingBytes(name)
	if errors.Is(err, ErrNotFound) {
		for _, sub := range [...]string{DirRunning, DirDone, DirSkipped} {
			if _, ferr := d.findKind(sub, name); ferr == nil {
				return PendingInfo{}, nil
			}
		}
		return PendingInfo{}, ErrNotFound
	}
	if err != nil {
		return PendingInfo{}, err
	}
	meta, ok, err := d.readMeta(DirPending, name)
	if err != nil {
		return PendingInfo{}, err
	}
	return PendingInfo{
		InPending: true, Kind: kind, Meta: meta, HasMeta: ok,
		SHA256: SHA256Hex(data), Headers: HeadersFor(kind, data),
	}, nil
}

// LogTail returns at most the last maxBytes of done/<name>.log, and whether
// anything before them was left out.
func (d *Desk) LogTail(name string, maxBytes int64) (data []byte, cut bool, err error) {
	if !ValidName(name) {
		return nil, false, fmt.Errorf("desk: %q is not an item name (NN-name)", describe(name))
	}
	f, err := d.openRegular(path.Join(DirDone, name+extLog))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close() //nolint:errcheck // read-only
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	off := max(fi.Size()-maxBytes, 0)
	data, err = io.ReadAll(io.NewSectionReader(f, off, fi.Size()-off))
	return data, off > 0, err
}

// readCapped is readRegular with a missing file reported as ErrNotFound.
func (d *Desk) readCapped(p string, limit int64) ([]byte, error) {
	data, err := d.readRegular(p, limit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return data, err
}

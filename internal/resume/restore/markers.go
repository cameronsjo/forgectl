// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Markers are the in-flight markers: one empty file per session a restore
// has started, named <kind>-<uuid>, whose mtime is when. Plan treats a
// session with a marker under InFlightWindow old as live, so two restores a
// few seconds apart never start one session twice.
type Markers struct{ Dir string }

func markerName(kind, session string) (string, bool) {
	if !hcadapter.ValidAgentKind(kind) || !hcadapter.ValidHarnessSession(session) {
		return "", false
	}
	return Key(kind, session), true
}

// Load returns the markers younger than InFlightWindow and removes older
// ones. A missing directory is no markers.
func (m Markers) Load(now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		kind, session, ok := strings.Cut(e.Name(), "-")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		name, ok := markerName(kind, session)
		if !ok {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(fi.ModTime()) >= InFlightWindow {
			_ = os.Remove(filepath.Join(m.Dir, name)) // expired; a failed remove only repeats next run
			continue
		}
		out[name] = fi.ModTime()
	}
	return out
}

// Set writes the marker for a session, dated now.
func (m Markers) Set(kind, session string, now time.Time) error {
	name, ok := markerName(kind, session)
	if !ok {
		return errors.New("in-flight marker: invalid session")
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", termsafe.QuotePath(m.Dir), termsafe.Error(err))
	}
	p := filepath.Join(m.Dir, name)
	f, err := openTruncNoFollow(p)
	if err != nil {
		return fmt.Errorf("write the in-flight marker: %w", termsafe.Error(err))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write the in-flight marker: %w", termsafe.Error(err))
	}
	return os.Chtimes(p, now, now)
}

// Clear removes a session's marker once its relaunch is confirmed.
func (m Markers) Clear(kind, session string) {
	if name, ok := markerName(kind, session); ok {
		_ = os.Remove(filepath.Join(m.Dir, name)) // an orphan expires after InFlightWindow
	}
}

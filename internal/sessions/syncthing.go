package sessions

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// The Syncthing-blobs-only guard, enforced on the steady-state path: Syncthing
// carries only document blobs (the vault, the runbook markdown corpus) —
// NEVER the append-only JSONL ledgers. Three machines appending to a synced
// JSONL produce silent .sync-conflict-* divergence, corrupting the WAL the
// whole ETL rests on. Every `sessions sync` run re-checks before touching the
// concordance, so a misconfigured share fails the sync loudly instead of slowly
// poisoning the ledger.
//
// Failure posture (resiliency rule): the CONDITION fails closed — a folder
// covering a JSONL root aborts the sync. The guard's own faults fail open —
// a missing or unparseable config yields a warning, never a blocked sync.

// syncthingConfig is the slice of Syncthing's config.xml the guard reads:
// top-level <folder> elements only. The <defaults> template folder is a
// different XML path, so it is structurally excluded here — no special-casing.
type syncthingConfig struct {
	Folders []struct {
		Path string `xml:"path,attr"`
	} `xml:"folder"`
}

// DefaultSyncthingConfigPath returns the platform's Syncthing config.xml
// location, or "" when none exists (nothing syncs on this machine).
func DefaultSyncthingConfigPath(home string) string {
	candidates := []string{
		filepath.Join(home, ".config", "syncthing", "config.xml"),
	}
	if runtime.GOOS == "darwin" {
		candidates = []string{
			filepath.Join(home, "Library", "Application Support", "Syncthing", "config.xml"),
			filepath.Join(home, ".config", "syncthing", "config.xml"),
		}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// cadenceStateHome is Cadence's state folder: $CADENCE_STATE_HOME, else cadence/
// under $XDG_STATE_HOME, else ~/.local/state/cadence. A relative value is ignored.
func cadenceStateHome(home string) string {
	if dir := os.Getenv("CADENCE_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "cadence")
	}
	return filepath.Join(home, ".local", "state", "cadence")
}

// covers reports whether folder is at, above or below root.
func covers(folder, root string) bool {
	return within(folder, root) || within(root, folder)
}

func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// CheckSyncthingFolders parses the config and reports every configured folder
// that covers a ledger or journal root — at, above, or below it (an ancestor
// share syncs the files just as surely). metricsDir is the run's own ledger
// folder, or "" for the defaults alone.
func CheckSyncthingFolders(configPath, home, metricsDir string) (violations []string, err error) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read syncthing config %s: %w", termsafe.QuotePath(configPath), termsafe.Error(err))
	}
	var cfg syncthingConfig
	if err := xml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse syncthing config %s: %w", termsafe.QuotePath(configPath), termsafe.Error(err))
	}
	state := cadenceStateHome(home)
	forbidden := []string{
		filepath.Join(home, ".claude", "metrics"),
		filepath.Join(home, ".claude", "cadence", "metrics"),
		filepath.Join(home, ".claude", "cadence", "sessions"),
		filepath.Join(state, "metrics"),
		filepath.Join(state, "sessions"),
	}
	if filepath.IsAbs(metricsDir) && !slices.Contains(forbidden, filepath.Clean(metricsDir)) {
		forbidden = append(forbidden, filepath.Clean(metricsDir))
	}
	for _, f := range cfg.Folders {
		folder := f.Path
		if strings.HasPrefix(folder, "~") {
			folder = filepath.Join(home, strings.TrimPrefix(folder, "~"))
		}
		folder = filepath.Clean(folder)
		for _, root := range forbidden {
			if covers(folder, root) {
				violations = append(violations,
					fmt.Sprintf("syncthing folder %q covers ledger or journal folder %q", f.Path, root))
			}
		}
	}
	return violations, nil
}

package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/tomlerr"
)

type configAction uint8

const (
	configUnchanged configAction = iota
	configWritten
	configConfirmed
)

type backupState uint8

const (
	backupNotAllocated backupState = iota
	backupPartialOwned
	backupPartialIdentityLost
	backupCompleteNotDurable
	backupDurableUnverified
	backupDurableVerified
	backupDrifted
)

type retirementState uint8

const (
	retirementNotStarted retirementState = iota
	retirementSourceRetained
	retirementSourceMissingUnproved
	retirementRemoved
	retirementDurabilityUnknown
)

type MigrationResult struct {
	Effective  config.LaunchConfig
	Commit     commitState
	Action     configAction
	Backup     backupState
	Retirement retirementState
	BackupPath string
	// ConfigBackupPath names the copy of config.toml taken before a merge
	// rewrote its [launch] tables, which drops the operator's comments
	// there (#1696). Empty when config.toml was not rewritten that way.
	ConfigBackupPath string
	Notice           string
	Err              error
	// EffectiveFrom names the legacy file when Effective was read from it
	// rather than from config.toml — a declined or failed migration hands
	// back the legacy profile, and without this the caller cannot tell it
	// from a real [launch] section and credits config.toml for it (#418).
	EffectiveFrom string
	// DroppedBinaryKeys names the legacy binary-path keys the migration left
	// out of config.toml because nothing judged who could write the legacy
	// file; the operator sets them in [launch.defaults] by hand.
	DroppedBinaryKeys []string
	// DroppedUnknownKeys names the [launch] keys forgectl does not read that
	// the merge rewrite removed from config.toml. They survive only in
	// ConfigBackupPath, so the unknown-key warning must point there (#1743).
	DroppedUnknownKeys []string
	// PeerMerged records that the legacy source went away under this process, as
	// when a peer merges it first. PeerUnknownKeys is then what config.toml
	// still holds of the [launch] keys forgectl does not read.
	PeerMerged      bool
	PeerUnknownKeys []string
}

// notePeerRewrite handles a legacy source that vanished before this process
// could prove who took it. If a peer merged it, config.toml may have lost the
// unknown keys this process read at startup, so look again before a warning
// sends the operator there. An unreadable config.toml changes nothing.
func (r *MigrationResult) notePeerRewrite(configPath string, readFile func(string) ([]byte, error)) {
	if r.PeerMerged || !errors.Is(r.Err, config.ErrLegacySourceMissing) {
		return
	}
	if _, current, err := readLockedConfig(configPath, readFile); err == nil {
		r.PeerMerged, r.PeerUnknownKeys = true, current.LaunchUnknownKeys()
	}
}

// keysNotIn returns the keys of had that has lacks.
func keysNotIn(had, has []string) []string {
	var out []string
	for _, k := range had {
		if !slices.Contains(has, k) {
			out = append(out, k)
		}
	}
	return out
}

// unknownKeysDroppedBy returns the unknown [launch] keys in before that the
// rendered config.toml no longer holds.
func unknownKeysDroppedBy(before config.Config, rendered []byte) []string {
	had := before.LaunchUnknownKeys()
	if len(had) == 0 {
		return nil
	}
	after, err := config.DecodeStrict(rendered)
	if err != nil {
		return nil
	}
	return keysNotIn(had, after.LaunchUnknownKeys())
}

// launchUnknownKeysWarning is the unknown-key warning for a launch surface
// that may have just migrated. It is cfg's own warning, which says to fix the
// spelling in config.toml, unless a merge rewrote [launch] and removed the
// keys from that file: then it names where the operator's lines still are
// (#1743).
func launchUnknownKeysWarning(cfg config.Config, result MigrationResult) string {
	if len(result.DroppedUnknownKeys) > 0 {
		return removedUnknownKeysWarning(result.DroppedUnknownKeys,
			"merging claunch.conf removed them from config.toml, and the previous text is in "+termsafe.QuotePath(result.ConfigBackupPath))
	}
	if result.PeerMerged {
		if gone := keysNotIn(cfg.LaunchUnknownKeys(), result.PeerUnknownKeys); len(gone) > 0 {
			return removedUnknownKeysWarning(gone,
				"another forgectl process has since rewritten config.toml without them, and the previous text is in the newest config.toml.bak file beside it")
		}
	}
	return cfg.LaunchUnknownKeysWarning()
}

func removedUnknownKeysWarning(keys []string, where string) string {
	return "[launch]: unknown key(s) " + tomlerr.KeyStrings(keys) +
		" are ignored, so the built-in value applies in their place; " + where +
		"; set the correctly spelled key in config.toml"
}

// binaryKeysNotUsed drops, from the legacy binary keys a migration left out,
// the ones config.toml already sets: the merge would never have used the
// legacy value there, so telling the operator to set them again misleads.
func binaryKeysNotUsed(keys []string, own config.LaunchDefaults) []string {
	ownValue := map[string]string{
		"binary_path":       own.BinaryPath,
		"codex_binary_path": own.CodexBinaryPath,
		"pi_binary_path":    own.PiBinaryPath,
		"agy_binary_path":   own.AgyBinaryPath,
	}
	var out []string
	for _, k := range keys {
		if ownValue[k] == "" {
			out = append(out, k)
		}
	}
	return out
}

// droppedBinaryNotice is the sentence a migration appends when it left legacy
// binary paths out: verb is "migrated" or "imported".
func droppedBinaryNotice(keys []string, verb string) string {
	were, them := "were", "them"
	if len(keys) == 1 {
		were, them = "was", "it"
	}
	return fmt.Sprintf("%s from claunch.conf %s not %s because nothing judged who could write that file: set %s in [launch.defaults] in config.toml",
		strings.Join(keys, ", "), were, verb, them)
}

type migrationTxnOps struct {
	parent           configParentOps
	atomic           atomicWriteOps
	ensureParent     func(string, configParentOps) ([]string, error)
	withLock         func(string, func() error) error
	readFile         func(string) ([]byte, error)
	writeConfig      func(string, []byte, atomicWriteOps) (commitState, error)
	confirmConfig    func(string, []byte, atomicWriteOps) error
	sourceRevalidate func(*config.LegacySnapshot) error
	allocateBackup   func(*config.LegacySnapshot) (*config.BackupAllocation, error)
	backupWrite      func(*config.BackupAllocation, []byte) error
	backupMode       func(*config.BackupAllocation, os.FileMode) error
	backupSyncFile   func(*config.BackupAllocation) error
	backupClose      func(*config.BackupAllocation) error
	backupSyncParent func(*config.BackupAllocation) error
	backupValidate   func(*config.BackupAllocation, []byte) error
	backupRevalidate func(*config.BackupAllocation, []byte) error
	backupCleanup    func(*config.BackupAllocation) error
	sourceUnlink     func(*config.LegacySnapshot) error
	sourceSyncParent func(*config.LegacySnapshot) error
	configBackup     func(string, []byte) (string, error)
}

func nativeMigrationTxnOps() migrationTxnOps {
	return migrationTxnOps{
		parent:        nativeConfigParentOps(),
		atomic:        nativeAtomicWriteOps(),
		ensureParent:  ensureConfigParentDurable,
		withLock:      config.WithFileLock,
		readFile:      config.ReadPath,
		writeConfig:   writeConfigAtomicWithOps,
		confirmConfig: confirmConfigDurableWithOps,
		sourceRevalidate: func(source *config.LegacySnapshot) error {
			return source.Revalidate()
		},
		allocateBackup: func(source *config.LegacySnapshot) (*config.BackupAllocation, error) {
			return source.AllocateBackup()
		},
		backupWrite: func(backup *config.BackupAllocation, data []byte) error { return backup.Write(data) },
		backupMode: func(backup *config.BackupAllocation, mode os.FileMode) error {
			return backup.SetPrivateMode(mode)
		},
		backupSyncFile:   func(backup *config.BackupAllocation) error { return backup.SyncFile() },
		backupClose:      func(backup *config.BackupAllocation) error { return backup.CloseWriter() },
		backupSyncParent: func(backup *config.BackupAllocation) error { return backup.SyncParent() },
		backupValidate: func(backup *config.BackupAllocation, expected []byte) error {
			return backup.Validate(expected)
		},
		backupRevalidate: func(backup *config.BackupAllocation, expected []byte) error {
			return backup.Revalidate(expected)
		},
		backupCleanup:    func(backup *config.BackupAllocation) error { return backup.CleanupPartial() },
		sourceUnlink:     func(source *config.LegacySnapshot) error { return source.UnlinkNamedSource() },
		sourceSyncParent: func(source *config.LegacySnapshot) error { return source.SyncParent() },
		configBackup:     writeConfigBackup,
	}
}

// writeConfigBackup keeps data, config.toml's bytes before a merge rewrites
// its [launch] tables, as config.toml.bak beside it, or under a random
// suffix when that name is taken, so an older backup is never overwritten
// (the claunch.conf.bak rule). O_EXCL refuses a symlink at the name. The
// file is synced; its directory entry becomes durable with the config
// rename that follows, which syncs the same directory.
func writeConfigBackup(path string, data []byte) (string, error) {
	slog.Debug("Preparing to back up config before the launch merge rewrite.", "path", termsafe.QuotePath(path))
	stable := path + ".bak"
	name := stable
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the config path forgectl itself resolved
	for attempt := 0; errors.Is(err, fs.ErrExist) && attempt < 100; attempt++ {
		var random [8]byte
		if _, randErr := rand.Read(random[:]); randErr != nil {
			return "", fmt.Errorf("generate config backup suffix: %w", randErr)
		}
		name = stable + "." + hex.EncodeToString(random[:])
		f, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: as above
	}
	if err != nil {
		slog.Error("Failed to allocate config backup.", "error", err)
		return "", fmt.Errorf("allocate config backup: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		slog.Error("Failed to write config backup.", "error", err)
		return "", fmt.Errorf("write config backup: %w", err)
	}
	slog.Info("Successfully backed up config before the launch merge rewrite.", "backup", termsafe.QuotePath(name))
	return name, nil
}

func rejectTOMLPathControls(path string) error {
	if !utf8.ValidString(path) {
		return config.ErrLegacyPathControl
	}
	for _, r := range path {
		if unicode.IsControl(r) {
			return config.ErrLegacyPathControl
		}
	}
	return nil
}

func renderImportedLaunch(existing []byte, launchConfig config.LaunchConfig, legacyPath string) ([]byte, error) {
	if err := rejectTOMLPathControls(legacyPath); err != nil {
		return nil, err
	}
	var encoded bytes.Buffer
	if err := toml.NewEncoder(&encoded).Encode(struct {
		Launch config.LaunchConfig `toml:"launch"`
	}{Launch: launchConfig}); err != nil {
		return nil, fmt.Errorf("encode imported launch config: %w", err)
	}
	header := fmt.Sprintf("\n# ── launch: imported from %s (forgectl launch migrate) ──\n", legacyPath)
	return append(bytes.Clone(existing), []byte(header+encoded.String())...), nil
}

func renderReplacedLaunch(existing []byte, merged config.LaunchConfig, legacyPath string) ([]byte, error) {
	if err := rejectTOMLPathControls(legacyPath); err != nil {
		return nil, err
	}
	lines := strings.Split(string(existing), "\n")
	dropped := make([]bool, len(lines))
	commentOrBlank := make([]bool, len(lines))
	var scanner tomlLineScanner
	inLaunch := false
	for i, line := range lines {
		mid := scanner.inTripleBasic || scanner.inTripleLiteral || scanner.bracketDepth > 0
		trimmed := strings.TrimSpace(line)
		commentOrBlank[i] = !mid && (trimmed == "" || strings.HasPrefix(trimmed, "#"))
		table, ok := scanner.scanLine(line)
		if !ok {
			return nil, fmt.Errorf("rewrite config: line %d has ambiguous TOML; refusing to guess", i+1)
		}
		if table != "" {
			inLaunch = isLaunchTable(table)
		}
		dropped[i] = inLaunch
	}
	if scanner.pending() {
		return nil, fmt.Errorf("rewrite config: file ends inside an unterminated multi-line value")
	}
	for i := len(dropped) - 2; i >= 0; i-- {
		if commentOrBlank[i] {
			dropped[i] = dropped[i+1]
		}
	}
	var kept []string
	firstLaunch := -1
	for i, line := range lines {
		if dropped[i] {
			if firstLaunch < 0 {
				firstLaunch = len(kept)
			}
			continue
		}
		kept = append(kept, line)
	}
	var encoded bytes.Buffer
	if err := toml.NewEncoder(&encoded).Encode(struct {
		Launch config.LaunchConfig `toml:"launch"`
	}{Launch: merged}); err != nil {
		return nil, err
	}
	block := append([]string{fmt.Sprintf("# ── launch: merged with %s (forgectl launch migrate) ──", legacyPath)},
		strings.Split(strings.TrimRight(encoded.String(), "\n"), "\n")...)
	var out []string
	if firstLaunch < 0 {
		out = append(kept, "")
		out = append(out, block...)
	} else {
		out = append(out, kept[:firstLaunch]...)
		out = append(out, block...)
		out = append(out, kept[firstLaunch:]...)
	}
	return []byte(strings.Join(out, "\n")), nil
}

func refusalResult(boundary *config.LegacyMigrationBoundary, cfg config.Config, cause error) MigrationResult {
	result := MigrationResult{
		Effective:  cfg.Launch,
		Action:     configUnchanged,
		Backup:     backupNotAllocated,
		Retirement: retirementSourceRetained,
		Err:        cause,
	}
	if !cfg.HasLaunchSection() {
		if boundary != nil && boundary.Source != nil {
			result.Effective = boundary.Source.Launch
			result.EffectiveFrom = boundary.LegacyPath
		} else if fallback, err := boundary.LoadReadOnlyLegacy(); err == nil {
			// LoadReadOnlyLegacy is nil-receiver safe and returns
			// ErrNoLegacyLaunch for a nil boundary, so reaching here proves
			// boundary is non-nil — no guard needed.
			result.Effective = fallback
			result.EffectiveFrom = boundary.LegacyPath
		}
	}
	result.Notice = "automatic legacy migration skipped; source retained"
	return result
}

// unsupportedFieldsCause is the single predicate behind forgectl#417's gate,
// shared by the automatic and the explicit surface so the two can never drift
// apart on what counts as unrepresentable. It returns nil when the source was
// decoded in full.
func unsupportedFieldsCause(boundary *config.LegacyMigrationBoundary) error {
	if boundary == nil || boundary.Source == nil || len(boundary.Source.UndecodedKeys) == 0 {
		return nil
	}
	return config.UnsupportedFieldsError(boundary.Source.UndecodedKeys)
}

// unsupportedFieldsRefusal is forgectl#417's gate. A legacy source carrying
// keys LaunchConfig has no field for was only partly decoded, so rendering
// [launch] from that decode would drop the remainder — and the migration
// transaction then backs up and unlinks the one file that still held it.
// Refusing is a result, not a failure: the source stays on disk, config.toml
// is untouched, and the caller keeps reading the legacy file leniently.
func unsupportedFieldsRefusal(boundary *config.LegacyMigrationBoundary, cfg config.Config) (MigrationResult, bool) {
	cause := unsupportedFieldsCause(boundary)
	if cause == nil {
		return MigrationResult{}, false
	}
	result := refusalResult(boundary, cfg, cause)
	result.Notice = fmt.Sprintf(
		"%s left in place: forgectl cannot represent %s, so migrating it would silently drop those settings — resolve them by hand, or set %s=1 to stop this notice",
		termsafe.QuotePath(boundary.LegacyPath), summarizeKeys(boundary.Source.UndecodedKeys), skipLegacyMigrateEnv)
	return result, true
}

// summarizeKeys renders an undecoded-key list for a one-line notice that
// prints on every launch until the operator settles the file. A foreign schema
// can contribute dozens of keys — and a nested table contributes its own name
// as well as each child — so the list is capped rather than allowed to grow
// into a wall of text on every invocation (#418 review).
func summarizeKeys(keys []string) string {
	const maxNamed = 5
	if len(keys) <= maxNamed {
		return safeText(strings.Join(keys, ", "))
	}
	return fmt.Sprintf("%s (+%d more)",
		safeText(strings.Join(keys[:maxNamed], ", ")), len(keys)-maxNamed)
}

func authoritativePeerWinner(raw []byte, locked config.Config, source config.LaunchConfig) bool {
	if !locked.HasLaunchSection() && !hasLaunchSection(raw) {
		return false
	}
	_, added := config.MergeLegacyIntoLaunch(locked, source)
	return added == 0
}

// peerWinnerResult is the waiter's result when authoritativePeerWinner holds:
// the legacy source is gone and config.toml already sets every key it would
// have migrated, though not necessarily to the legacy value. That is all it
// proves — not who removed the file, where a backup went, or that the values
// match — so the notice claims no more. A peer running this code
// left the legacy binary paths out of config.toml, so this launch takes them
// from the captured source, marked legacy and refused, the same as the launch
// that migrated: without them it would quietly resolve that binary from PATH.
// The notice names the keys, as the peer's did.
func peerWinnerResult(boundary *config.LegacyMigrationBoundary, locked config.Config) MigrationResult {
	effective, _ := config.MergeLegacyIntoLaunch(locked, boundary.Source.Launch)
	result := MigrationResult{Effective: effective, Action: configUnchanged, Backup: backupNotAllocated, Retirement: retirementRemoved,
		PeerMerged: true, PeerUnknownKeys: locked.LaunchUnknownKeys()}
	_, legacyBinaryKeys := boundary.Source.Launch.WithoutLegacyBinaryPaths()
	if dropped := binaryKeysNotUsed(legacyBinaryKeys, locked.Launch.Defaults); len(dropped) > 0 {
		result.DroppedBinaryKeys = dropped
		result.Notice = "claunch.conf is gone and config.toml already sets every key it held; " + droppedBinaryNotice(dropped, "migrated")
	}
	return result
}

func unprovedMissingSourceResult(boundary *config.LegacyMigrationBoundary, locked config.Config, cause error) MigrationResult {
	result := refusalResult(boundary, locked, cause)
	result.Retirement = retirementSourceMissingUnproved
	// The effective profile is the captured snapshot, but the file it came
	// from has just been proven gone — very possibly because a peer migrated
	// it. Labelling it as the source would name a path the operator cannot
	// open, which is the mirror of the defect EffectiveFrom exists to fix
	// (#418 review).
	result.EffectiveFrom = ""
	result.Notice = "legacy source disappeared without authoritative peer-migration proof; captured fallback remains effective"
	return result
}

func readLockedConfig(path string, readFile func(string) ([]byte, error)) ([]byte, config.Config, error) {
	raw, err := readFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, config.Config{}, nil
		}
		return nil, config.Config{}, err
	}
	cfg, err := config.DecodeStrict(raw)
	if err == nil {
		err = config.CheckHarnessFile(path, cfg.Launch)
	}
	if err == nil {
		err = config.CheckScheduleFile(path, cfg.Schedule)
	}
	return raw, cfg, err
}

func backupFailure(result MigrationResult, backup *config.BackupAllocation, state backupState, err error, ops migrationTxnOps, cleanup bool) MigrationResult {
	result.Err = err
	result.Retirement = retirementSourceRetained
	result.Backup = state
	if backup != nil {
		result.BackupPath = backup.Path
		if cleanup {
			if cleanupErr := ops.backupCleanup(backup); cleanupErr != nil {
				result.Backup = backupPartialIdentityLost
				result.Err = errors.Join(err, cleanupErr)
			} else {
				result.Backup = backupNotAllocated
			}
		}
	}
	result.Notice = "config committed; legacy source retained because backup did not complete"
	return result
}

func migrateLocked(boundary *config.LegacyMigrationBoundary, ops migrationTxnOps) MigrationResult {
	raw, locked, err := readLockedConfig(boundary.ConfigPath, ops.readFile)
	if err != nil {
		return refusalResult(boundary, locked, err)
	}
	if err := ops.sourceRevalidate(boundary.Source); err != nil {
		if errors.Is(err, config.ErrLegacySourceMissing) {
			// A peer running this code wrote its config without the legacy binary
			// paths, so the proof compares against the source the same way.
			peerSource, _ := boundary.Source.Launch.WithoutLegacyBinaryPaths()
			if authoritativePeerWinner(raw, locked, peerSource) {
				return peerWinnerResult(boundary, locked)
			}
			return unprovedMissingSourceResult(boundary, locked, err)
		}
		return refusalResult(boundary, locked, err)
	}

	// Defense in depth, not a live branch: migrateLegacyAutomatically is the
	// only caller today and gates on the same predicate before it, and
	// UndecodedKeys is immutable between the two checks — so this arm cannot
	// fire as the code stands. It is here for a future second caller of
	// migrateLocked, which would otherwise reach the render/backup/unlink
	// ladder ungated (#418 review).
	if refusal, refused := unsupportedFieldsRefusal(boundary, locked); refused {
		return refusal
	}

	shadow := locked.HasLaunchSection() || hasLaunchSection(raw)
	// A binary path from the legacy file was never judged for who could write
	// it, and the config.toml this writes would be trusted at the next load.
	// Render without those keys; they stay in the backup, and the notice names
	// them. effective is what this launch runs with, legacy marks included.
	legacySource, legacyBinaryKeys := boundary.Source.Launch.WithoutLegacyBinaryPaths()
	droppedBinaryKeys := binaryKeysNotUsed(legacyBinaryKeys, locked.Launch.Defaults)
	effective := boundary.Source.Launch
	intended := legacySource
	added := 0
	var rendered []byte
	if shadow {
		effective, _ = config.MergeLegacyIntoLaunch(locked, boundary.Source.Launch)
		intended, added = config.MergeLegacyIntoLaunch(locked, legacySource)
		if added == 0 {
			rendered = bytes.Clone(raw)
		} else {
			rendered, err = renderReplacedLaunch(raw, intended, boundary.LegacyPath)
		}
	} else {
		if intended.IsZero() {
			return MigrationResult{Effective: effective, Action: configUnchanged, Backup: backupNotAllocated, Retirement: retirementSourceRetained}
		}
		rendered, err = renderImportedLaunch(raw, intended, boundary.LegacyPath)
	}
	if err != nil {
		return refusalResult(boundary, locked, err)
	}

	result := MigrationResult{Effective: effective, Backup: backupNotAllocated, Retirement: retirementSourceRetained}
	if bytes.Equal(raw, rendered) {
		result.Action = configConfirmed
		if err := ops.confirmConfig(boundary.ConfigPath, raw, ops.atomic); err != nil {
			result.Err = err
			result.Notice = "legacy source retained because current config durability could not be confirmed"
			return result
		}
		result.Commit = commitDurable
	} else {
		result.Action = configWritten
		if shadow {
			// The replace render drops comments inside [launch] tables, so
			// keep the operator's text before it lands (#1696). No backup,
			// no rewrite.
			result.ConfigBackupPath, err = ops.configBackup(boundary.ConfigPath, raw)
			if err != nil {
				result.Err = err
				result.Effective = locked.Launch
				result.Notice = "config.toml left unchanged and legacy source retained because config.toml could not be backed up before the merge"
				return result
			}
		}
		result.Commit, err = ops.writeConfig(boundary.ConfigPath, rendered, ops.atomic)
		if shadow && result.Commit != commitNone {
			result.DroppedUnknownKeys = unknownKeysDroppedBy(locked, rendered)
		}
		if err != nil {
			result.Err = err
			if result.Commit == commitNone {
				if shadow {
					result.Effective = locked.Launch
				} else {
					result.Effective = boundary.Source.Launch
					result.EffectiveFrom = boundary.LegacyPath
				}
			}
			result.Notice = "legacy source retained because config commit did not become durable"
			return result
		}
	}

	backup, err := ops.allocateBackup(boundary.Source)
	if err != nil {
		return backupFailure(result, nil, backupNotAllocated, err, ops, false)
	}
	defer backup.Close() //nolint:errcheck
	result.Backup = backupPartialOwned
	result.BackupPath = backup.Path
	if err := ops.backupWrite(backup, boundary.Source.Data); err != nil {
		return backupFailure(result, backup, backupPartialOwned, err, ops, true)
	}
	if err := ops.backupMode(backup, boundary.Source.Mode); err != nil {
		return backupFailure(result, backup, backupPartialOwned, err, ops, true)
	}
	if err := ops.backupSyncFile(backup); err != nil {
		return backupFailure(result, backup, backupPartialOwned, err, ops, true)
	}
	if err := ops.backupClose(backup); err != nil {
		return backupFailure(result, backup, backupPartialOwned, err, ops, true)
	}
	result.Backup = backupCompleteNotDurable
	if err := ops.backupSyncParent(backup); err != nil {
		return backupFailure(result, backup, backupCompleteNotDurable, err, ops, false)
	}
	result.Backup = backupDurableUnverified
	if err := ops.backupValidate(backup, boundary.Source.Data); err != nil {
		return backupFailure(result, backup, backupDrifted, err, ops, false)
	}
	result.Backup = backupDurableVerified

	// Keep both validation descriptors open and repeat both pathname/content
	// checks immediately before unlinkat. The residual check-to-unlink window
	// is an explicit platform limitation in the migration contract.
	for range 2 {
		if err := ops.sourceRevalidate(boundary.Source); err != nil {
			result.Err = err
			result.Notice = "config and backup committed; legacy source retained after source drift"
			return result
		}
		if err := ops.backupRevalidate(backup, boundary.Source.Data); err != nil {
			result.Backup = backupDrifted
			result.Err = err
			result.Notice = "config committed; legacy source retained after backup drift"
			return result
		}
	}
	if err := ops.sourceUnlink(boundary.Source); err != nil {
		result.Err = err
		result.Notice = "config and backup committed; legacy source could not be retired"
		return result
	}
	result.Retirement = retirementRemoved
	if err := ops.sourceSyncParent(boundary.Source); err != nil {
		result.Retirement = retirementDurabilityUnknown
		result.Err = err
		result.Notice = "config and backup committed; legacy source removal durability is unknown"
		return result
	}
	switch {
	case !shadow:
		result.Notice = fmt.Sprintf(
			"migrated %d profile(s) from claunch.conf into config.toml's [launch] section (old file kept as %s)",
			len(boundary.Source.Launch.Projects), filepath.Base(result.BackupPath))
	case added == 0:
		result.Notice = fmt.Sprintf(
			"claunch.conf was fully superseded by config.toml's [launch] section, so nothing was merged (old file kept as %s)",
			filepath.Base(result.BackupPath))
	default:
		result.Notice = fmt.Sprintf(
			"merged %d addition(s) from claunch.conf into config.toml's [launch] section (old file kept as %s; previous config.toml kept as %s)",
			added, filepath.Base(result.BackupPath), filepath.Base(result.ConfigBackupPath))
	}
	if len(droppedBinaryKeys) > 0 {
		result.DroppedBinaryKeys = droppedBinaryKeys
		result.Notice += "; " + droppedBinaryNotice(droppedBinaryKeys, "migrated")
	}
	return result
}

func migrateLegacyAutomatically(boundary *config.LegacyMigrationBoundary, startup config.Config, ops migrationTxnOps) MigrationResult {
	if boundary == nil || boundary.Status == config.BoundaryNoSource {
		return MigrationResult{Effective: startup.Launch, Action: configUnchanged, Backup: backupNotAllocated, Retirement: retirementNotStarted}
	}
	if boundary.Status == config.BoundaryRefused {
		return refusalResult(boundary, startup, boundary.Refusal)
	}
	// #417's gate runs before ensureParent, which mkdirs the config parent:
	// a refusal must leave nothing behind, not even an empty directory the
	// operator never asked for. migrateLocked re-checks it immediately before
	// the render/backup/unlink ladder, so the guarantee does not depend on
	// this call alone.
	if refusal, refused := unsupportedFieldsRefusal(boundary, startup); refused {
		return refusal
	}
	if err := config.ValidatePath(boundary.ConfigPath); err != nil {
		return refusalResult(boundary, startup, err)
	}
	if err := ops.sourceRevalidate(boundary.Source); err != nil {
		return refusalResult(boundary, startup, err)
	}
	if _, err := ops.ensureParent(boundary.ConfigPath, ops.parent); err != nil {
		return refusalResult(boundary, startup, err)
	}
	if err := ops.sourceRevalidate(boundary.Source); err != nil {
		return refusalResult(boundary, startup, err)
	}
	var result MigrationResult
	err := ops.withLock(boundary.ConfigPath, func() error {
		result = migrateLocked(boundary, ops)
		return nil
	})
	if err != nil {
		return refusalResult(boundary, startup, err)
	}
	return result
}

func migrateLegacyExplicit(boundary *config.LegacyMigrationBoundary, ops migrationTxnOps) MigrationResult {
	result := MigrationResult{Action: configUnchanged, Backup: backupNotAllocated, Retirement: retirementSourceRetained}
	if boundary == nil || boundary.Status == config.BoundaryNoSource {
		result.Err = config.ErrNoLegacyLaunch
		return result
	}
	if boundary.Status == config.BoundaryRefused {
		result.Err = boundary.Refusal
		return result
	}
	if cause := unsupportedFieldsCause(boundary); cause != nil {
		result.Err = cause
		return result
	}
	if boundary.Source.Launch.IsZero() {
		result.Err = fmt.Errorf("legacy claunch.conf has no [defaults] or [[project]] to import")
		return result
	}
	if err := config.ValidatePath(boundary.ConfigPath); err != nil {
		result.Err = err
		return result
	}
	if err := ops.sourceRevalidate(boundary.Source); err != nil {
		result.Err = err
		return result
	}
	if _, err := ops.ensureParent(boundary.ConfigPath, ops.parent); err != nil {
		result.Err = err
		return result
	}
	if err := ops.sourceRevalidate(boundary.Source); err != nil {
		result.Err = err
		return result
	}
	var importable config.LaunchConfig
	var droppedBinaryKeys []string
	err := ops.withLock(boundary.ConfigPath, func() error {
		raw, locked, readErr := readLockedConfig(boundary.ConfigPath, ops.readFile)
		if readErr != nil {
			return readErr
		}
		// The parsed check as well as the line scan, as migrateLocked gates its
		// shadow branch: hasLaunchSection sees only table headers, so a dotted
		// launch.* key or an inline launch = {...} table passes it, and
		// renderImportedLaunch would then append a second [launch] table —
		// a duplicate key that leaves config.toml unparseable.
		if locked.HasLaunchSection() || hasLaunchSection(raw) {
			return fmt.Errorf("config already has a [launch] section; refusing to overwrite an existing launch profile")
		}
		if recheckErr := ops.sourceRevalidate(boundary.Source); recheckErr != nil {
			return recheckErr
		}
		// Not the legacy binary paths: nothing judged who could write that
		// file, and the config.toml written here is trusted at the next load.
		importable, droppedBinaryKeys = boundary.Source.Launch.WithoutLegacyBinaryPaths()
		// Not a live filter today: this route refuses a config.toml with a
		// [launch] section above, so locked sets no binary path. It keeps the
		// rule in one place should that refusal ever loosen.
		droppedBinaryKeys = binaryKeysNotUsed(droppedBinaryKeys, locked.Launch.Defaults)
		rendered, renderErr := renderImportedLaunch(raw, importable, boundary.LegacyPath)
		if renderErr != nil {
			return renderErr
		}
		result.Action = configWritten
		result.Commit, renderErr = ops.writeConfig(boundary.ConfigPath, rendered, ops.atomic)
		return renderErr
	})
	if err != nil {
		result.Err = err
		return result
	}
	if result.Commit != commitDurable {
		result.Err = fmt.Errorf("explicit migration config commit did not become durable")
		return result
	}
	// The legacy profile as captured, set only once the commit is durable: its
	// binary paths carry the legacy verdict from the boundary's decode, so a
	// consumer that resolves a binary from it is refused rather than sent to
	// PATH. Every result with Err set — a refusal, a failed write, a commit
	// that did not become durable — hands back no profile at all rather than
	// one decoded with no verdict.
	result.Effective = boundary.Source.Launch
	result.Notice = fmt.Sprintf("Imported %d launch profile(s)", len(boundary.Source.Launch.Projects))
	if len(droppedBinaryKeys) > 0 {
		result.DroppedBinaryKeys = droppedBinaryKeys
		result.Notice += "; " + droppedBinaryNotice(droppedBinaryKeys, "imported")
	}
	return result
}

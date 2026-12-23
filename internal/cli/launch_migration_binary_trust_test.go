package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestMigration_DoesNotCopyALegacyBinaryPathIntoConfig: a binary path from the
// legacy file was never judged for who could write it, and the config.toml the
// migration writes is trusted at the next load. The path must stay out of it,
// stay in the backup, and be named in the notice. This launch still sees the
// path, refused.
func TestMigration_DoesNotCopyALegacyBinaryPathIntoConfig(t *testing.T) {
	base := t.TempDir()
	legacy := []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\n")
	b := transactionBoundary(t, base, legacy)

	eff, notice, _, _ := autoMigrateOrWarnLegacyLaunch(b, config.Config{})
	if eff.Defaults.Model != "sonnet" {
		t.Fatalf("effective model = %q, want sonnet", eff.Defaults.Model)
	}
	if got, err := os.ReadFile(b.ConfigPath); err != nil || strings.Contains(string(got), "/legacy/claude") || !strings.Contains(string(got), "sonnet") {
		t.Fatalf("config.toml = %q, %v; want the model migrated and the legacy path left out", got, err)
	}
	if !strings.Contains(notice, "binary_path") || !strings.Contains(notice, "[launch.defaults]") {
		t.Errorf("notice = %q, want it to name the dropped key and the fix", notice)
	}
	if eff.Defaults.BinaryPath != "/legacy/claude" {
		t.Errorf("this launch lost the legacy path (%q): it would fall through to PATH instead of being refused", eff.Defaults.BinaryPath)
	}
	if !errors.Is(eff.Defaults.BinaryFileError("claude"), config.ErrLegacyBinaryPath) {
		t.Errorf("this launch's legacy path is not refused: %v", eff.Defaults.BinaryFileError("claude"))
	}
	if next := config.LoadPath(b.ConfigPath).Launch.Defaults; next.BinaryPath != "" {
		t.Errorf("next load sees binary_path %q; the migration laundered it", next.BinaryPath)
	}
}

// TestMigration_KeepsTheConfigFileVerdictForItsOwnKeys: the migration re-reads
// config.toml under its lock and decodes it with no verdict; the launch it
// returns must carry the verdict LoadPath recorded, or a group-writable
// config.toml's own binary_path would resolve as soon as a legacy file exists.
func TestMigration_KeepsTheConfigFileVerdictForItsOwnKeys(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the owner and mode check needs a Unix stat")
	}
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\ncodex_binary_path = \"/legacy/codex\"\n"))
	if err := os.MkdirAll(filepath.Dir(b.ConfigPath), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "[launch.defaults]\nmodel = \"opus\"\nbinary_path = \"/own/claude\"\n"
	if err := os.WriteFile(b.ConfigPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(b.ConfigPath, 0o666); err != nil { //nolint:gosec // G302: the test needs a loose mode to prove it is refused
		t.Fatal(err)
	}
	cfg := config.LoadPath(b.ConfigPath)
	if cfg.Launch.Defaults.BinaryFileError("claude") == nil {
		t.Fatal("the fixture is not loose; the test proves nothing")
	}

	eff, _, _, _ := autoMigrateOrWarnLegacyLaunch(b, cfg)
	// The shadow branch writes config.toml too: what it writes must not carry
	// the legacy path, or the next load would trust it.
	if got, err := os.ReadFile(b.ConfigPath); err != nil || strings.Contains(string(got), "/legacy/codex") {
		t.Errorf("config.toml = %q, %v; want the legacy codex path left out", got, err)
	}
	if next := config.LoadPath(b.ConfigPath).Launch.Defaults; next.CodexBinaryPath != "" {
		t.Errorf("next load sees codex_binary_path %q; the shadow migration laundered it", next.CodexBinaryPath)
	}
	if eff.Defaults.CodexBinaryPath != "/legacy/codex" {
		t.Errorf("this launch lost the legacy codex path (%q)", eff.Defaults.CodexBinaryPath)
	}
	if eff.Defaults.BinaryPath != "/own/claude" {
		t.Fatalf("effective binary_path = %q, want config.toml's own", eff.Defaults.BinaryPath)
	}
	if eff.Defaults.BinaryFileError("claude") == nil || errors.Is(eff.Defaults.BinaryFileError("claude"), config.ErrLegacyBinaryPath) {
		t.Errorf("config.toml's own key lost its verdict: %v", eff.Defaults.BinaryFileError("claude"))
	}
	if !errors.Is(eff.Defaults.BinaryFileError("codex"), config.ErrLegacyBinaryPath) {
		t.Errorf("the legacy-filled codex key is not refused: %v", eff.Defaults.BinaryFileError("codex"))
	}
}

// TestExplicitMigration_DoesNotCopyALegacyBinaryPathIntoConfig: the explicit
// `launch migrate` route renders on its own, and the same rule holds there.
func TestExplicitMigration_DoesNotCopyALegacyBinaryPathIntoConfig(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\n"))
	result := migrateLegacyExplicit(b, nativeMigrationTxnOps())
	if result.Err != nil {
		t.Fatalf("explicit migration error = %v", result.Err)
	}
	if got, err := os.ReadFile(b.ConfigPath); err != nil || strings.Contains(string(got), "/legacy/claude") || !strings.Contains(string(got), "sonnet") {
		t.Fatalf("config.toml = %q, %v; want the model imported and the legacy path left out", got, err)
	}
	if !strings.Contains(result.Notice, "binary_path") {
		t.Errorf("notice = %q, want it to name the dropped key", result.Notice)
	}
	if next := config.LoadPath(b.ConfigPath).Launch.Defaults; next.BinaryPath != "" {
		t.Errorf("next load sees binary_path %q; the explicit migration laundered it", next.BinaryPath)
	}
}

// peerRetiresSourceWhileWaiting stages the waiter's race: the legacy source
// is still there for every check before the writer lock, and gone for every
// check made while holding it — as if a peer migrated it while this process
// waited. It keys on the lock rather than on a call count, so it does not
// depend on how many revalidations run before the lock is taken.
func peerRetiresSourceWhileWaiting(t *testing.T) migrationTxnOps {
	t.Helper()
	ops := nativeMigrationTxnOps()
	native, nativeLock := ops.sourceRevalidate, ops.withLock
	locked, sawLockedCheck := false, false
	ops.withLock = func(path string, fn func() error) error {
		return nativeLock(path, func() error {
			locked = true
			defer func() { locked = false }()
			return fn()
		})
	}
	ops.sourceRevalidate = func(source *config.LegacySnapshot) error {
		if locked {
			sawLockedCheck = true
			return config.ErrLegacySourceMissing
		}
		return native(source)
	}
	t.Cleanup(func() {
		if !sawLockedCheck {
			t.Error("the source was never revalidated under the writer lock; the staged race did not run")
		}
	})
	return ops
}

// writeConfigTOML writes body as config.toml for the boundary, owner-only.
func writeConfigTOML(t *testing.T, b *config.LegacyMigrationBoundary, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(b.ConfigPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.ConfigPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestMigrationConcurrent_WaiterRecognizesAPeerThatDroppedBinaryKeys: a peer
// running this code writes config.toml without the legacy binary paths, so the
// winner proof must compare against the source the same way. Asserted through
// the launch's own entry point, so the legacy refusal is checked after the
// verdict funnel, not only on the transaction's result.
func TestMigrationConcurrent_WaiterRecognizesAPeerThatDroppedBinaryKeys(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\n"))
	writeConfigTOML(t, b, "[launch.defaults]\nmodel = \"winner\"\n")
	eff, notice, from, _ := autoMigrateOrWarnLegacyLaunchWithOps(b, config.LoadPath(b.ConfigPath), peerRetiresSourceWhileWaiting(t))
	if eff.Defaults.Model != "winner" || from != "" {
		t.Fatalf("waiter effective model = %q from %q, want config.toml's winner", eff.Defaults.Model, from)
	}
	// The peer left binary_path out of config.toml; this launch must still be
	// refused it, not sent to PATH, and told why.
	if eff.Defaults.BinaryPath != "/legacy/claude" || !errors.Is(eff.Defaults.BinaryFileError("claude"), config.ErrLegacyBinaryPath) {
		t.Errorf("waiter effective binary_path = %q (%v), want the legacy path refused", eff.Defaults.BinaryPath, eff.Defaults.BinaryFileError("claude"))
	}
	// The proof is that the source is gone and config.toml sets every key it
	// held (model here, to a different value); the notice claims that and
	// nothing about who removed it or whether the values match.
	if want := "claunch.conf is gone and config.toml already sets every key it held; binary_path from claunch.conf was not migrated because nothing judged who could write that file: set it in [launch.defaults] in config.toml"; notice != want {
		t.Errorf("waiter notice = %q, want %q", notice, want)
	}
}

// TestMigrationConcurrent_WaiterNamesSeveralDroppedKeysInThePlural: the
// waiter's notice with more than one legacy binary key left out.
func TestMigrationConcurrent_WaiterNamesSeveralDroppedKeysInThePlural(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\npi_binary_path = \"/legacy/pi\"\n"))
	writeConfigTOML(t, b, "[launch.defaults]\nmodel = \"winner\"\n")
	eff, notice, _, _ := autoMigrateOrWarnLegacyLaunchWithOps(b, config.LoadPath(b.ConfigPath), peerRetiresSourceWhileWaiting(t))
	if want := "claunch.conf is gone and config.toml already sets every key it held; binary_path, pi_binary_path from claunch.conf were not migrated because nothing judged who could write that file: set them in [launch.defaults] in config.toml"; notice != want {
		t.Errorf("waiter notice = %q, want %q", notice, want)
	}
	if !errors.Is(eff.Defaults.BinaryFileError("pi"), config.ErrLegacyBinaryPath) {
		t.Errorf("waiter pi_binary_path verdict = %v, want the legacy refusal", eff.Defaults.BinaryFileError("pi"))
	}
}

// TestMigrationConcurrent_WaiterSaysNothingWhenConfigSetsTheKey: a key
// config.toml already sets was never going to come from the legacy file, so
// the waiter keeps config.toml's value, with config.toml's own verdict (none,
// for an owner-only file), and has nothing to report.
func TestMigrationConcurrent_WaiterSaysNothingWhenConfigSetsTheKey(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\n"))
	writeConfigTOML(t, b, "[launch.defaults]\nmodel = \"winner\"\nbinary_path = \"/own/claude\"\n")
	eff, notice, _, _ := autoMigrateOrWarnLegacyLaunchWithOps(b, config.LoadPath(b.ConfigPath), peerRetiresSourceWhileWaiting(t))
	if eff.Defaults.BinaryPath != "/own/claude" || notice != "" {
		t.Errorf("waiter binary_path=%q notice=%q, want config.toml's path and no notice", eff.Defaults.BinaryPath, notice)
	}
	if err := eff.Defaults.BinaryFileError("claude"); err != nil {
		t.Errorf("waiter binary_path verdict = %v, want none for an owner-only config.toml", err)
	}
}

// TestMigrationConcurrent_WaiterReadsADottedKeyConfig: config.toml holds its
// launch settings as dotted keys, with no [launch] table header for the line
// scan to find. The parsed check still sees them, so the waiter proves the
// peer won rather than reporting an unproved disappearance.
func TestMigrationConcurrent_WaiterReadsADottedKeyConfig(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\n"))
	writeConfigTOML(t, b, "launch.defaults.model = \"winner\"\n")
	if hasLaunchSection([]byte("launch.defaults.model = \"winner\"\n")) {
		t.Fatal("the line scan sees the dotted key; the test proves nothing about the parsed check")
	}
	eff, notice, from, _ := autoMigrateOrWarnLegacyLaunchWithOps(b, config.LoadPath(b.ConfigPath), peerRetiresSourceWhileWaiting(t))
	if eff.Defaults.Model != "winner" || from != "" || notice != "" {
		t.Errorf("waiter model=%q from=%q notice=%q, want config.toml's winner and no notice", eff.Defaults.Model, from, notice)
	}
}

// TestExplicitMigration_EffectiveCarriesTheLegacyVerdict: no consumer resolves
// a binary from the explicit route's profile today, and the automatic route's
// verdict funnel does not cover it, so the profile it returns must carry the
// legacy refusal itself; a refusal hands back no profile at all.
func TestExplicitMigration_EffectiveCarriesTheLegacyVerdict(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nbinary_path = \"/legacy/claude\"\n"))
	result := migrateLegacyExplicit(b, nativeMigrationTxnOps())
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if !errors.Is(result.Effective.Defaults.BinaryFileError("claude"), config.ErrLegacyBinaryPath) {
		t.Errorf("explicit effective binary_path verdict = %v, want the legacy refusal", result.Effective.Defaults.BinaryFileError("claude"))
	}

	refused := transactionBoundary(t, t.TempDir(), []byte("[defaults]\nmodel = \"sonnet\"\n"))
	if err := os.MkdirAll(filepath.Dir(refused.ConfigPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(refused.ConfigPath, []byte("[launch.defaults]\nbinary_path = \"/own/claude\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result = migrateLegacyExplicit(refused, nativeMigrationTxnOps())
	if result.Err == nil {
		t.Fatal("explicit migration over an existing [launch] section did not refuse")
	}
	if !result.Effective.IsZero() {
		t.Errorf("refused explicit migration effective = %+v, want none (it was decoded with no verdict)", result.Effective)
	}
}

// TestExplicitMigration_RefusesALaunchSectionTheLineScanMisses: a dotted
// launch.* key or an inline launch table has no [launch] header for the line
// scan to find. The route refuses on the parsed check too, rather than append
// a second [launch] table that leaves config.toml unparseable.
func TestExplicitMigration_RefusesALaunchSectionTheLineScanMisses(t *testing.T) {
	for name, body := range map[string]string{
		"dotted key":   "launch.defaults.model = \"opus\"\n",
		"inline table": "launch = { defaults = { model = \"opus\" } }\n",
	} {
		t.Run(name, func(t *testing.T) {
			b := transactionBoundary(t, t.TempDir(), []byte("[defaults]\nmodel = \"sonnet\"\n"))
			writeConfigTOML(t, b, body)
			if hasLaunchSection([]byte(body)) {
				t.Fatal("the line scan sees this launch section; the test proves nothing about the parsed check")
			}
			result := migrateLegacyExplicit(b, nativeMigrationTxnOps())
			if result.Err == nil || !strings.Contains(result.Err.Error(), "already has a [launch] section") {
				t.Fatalf("explicit migration err = %v, want the existing-section refusal", result.Err)
			}
			if !result.Effective.IsZero() || result.Action != configUnchanged {
				t.Errorf("refused explicit migration effective=%+v action=%v, want none and unchanged", result.Effective, result.Action)
			}
			if got, err := os.ReadFile(b.ConfigPath); err != nil || string(got) != body {
				t.Errorf("config.toml = %q, %v; want it untouched", got, err)
			}
			if _, err := os.Stat(b.LegacyPath); err != nil {
				t.Errorf("legacy source: %v; want it left in place", err)
			}
		})
	}
}

// TestExplicitMigration_FailedCommitHandsBackNoProfile: Effective is set only
// once the commit is durable, so a failed write returns no profile either.
func TestExplicitMigration_FailedCommitHandsBackNoProfile(t *testing.T) {
	b := transactionBoundary(t, t.TempDir(), []byte("[defaults]\nmodel = \"sonnet\"\n"))
	ops := nativeMigrationTxnOps()
	ops.writeConfig = func(string, []byte, atomicWriteOps) (commitState, error) {
		return commitNone, errors.New("injected write failure")
	}
	result := migrateLegacyExplicit(b, ops)
	if result.Err == nil {
		t.Fatal("explicit migration with a failed write reported no error")
	}
	if !result.Effective.IsZero() {
		t.Errorf("failed explicit migration effective = %+v, want none", result.Effective)
	}
}

// TestMigrationNotice_NamesOnlyKeysConfigDidNotSet: a legacy key whose value
// config.toml already sets would never have been used, so the notice does not
// tell the operator to set it again; one key reads in the singular.
func TestMigrationNotice_NamesOnlyKeysConfigDidNotSet(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nbinary_path = \"/legacy/claude\"\ncodex_binary_path = \"/legacy/codex\"\n"))
	if err := os.MkdirAll(filepath.Dir(b.ConfigPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.ConfigPath, []byte("[launch.defaults]\nmodel = \"opus\"\nbinary_path = \"/own/claude\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := migrateLegacyAutomatically(b, config.LoadPath(b.ConfigPath), nativeMigrationTxnOps())
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if len(result.DroppedBinaryKeys) != 1 || result.DroppedBinaryKeys[0] != "codex_binary_path" {
		t.Fatalf("dropped = %v, want only codex_binary_path (config.toml sets binary_path itself)", result.DroppedBinaryKeys)
	}
	if !strings.Contains(result.Notice, "; codex_binary_path from claunch.conf was not migrated because nothing judged who could write that file: set it in [launch.defaults] in config.toml") {
		t.Errorf("notice = %q, want the singular sentence for the one key", result.Notice)
	}
}

func TestDroppedBinaryNoticeWording(t *testing.T) {
	two := droppedBinaryNotice([]string{"binary_path", "pi_binary_path"}, "imported")
	if want := "binary_path, pi_binary_path from claunch.conf were not imported because nothing judged who could write that file: set them in [launch.defaults] in config.toml"; two != want {
		t.Errorf("plural = %q, want %q", two, want)
	}
}

// TestExplicitMigration_ReportsTheKeysItLeftOut: the explicit verb prints its
// own lines rather than the result's notice, so the dropped keys are on the
// result and printed there.
func TestExplicitMigration_ReportsTheKeysItLeftOut(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\n"))
	var out strings.Builder
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if err := runLaunchMigrate(cmd, b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "binary_path from claunch.conf was not imported because nothing judged who could write that file: set it in [launch.defaults] in config.toml") {
		t.Errorf("output = %q, want the dropped key named", out.String())
	}
}

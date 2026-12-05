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

	eff, notice, _ := autoMigrateOrWarnLegacyLaunch(b, config.Config{})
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

	eff, _, _ := autoMigrateOrWarnLegacyLaunch(b, cfg)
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

// TestMigrationConcurrent_WaiterRecognizesAPeerThatDroppedBinaryKeys: a peer
// running this code writes config.toml without the legacy binary paths, so the
// winner proof must compare against the source the same way.
func TestMigrationConcurrent_WaiterRecognizesAPeerThatDroppedBinaryKeys(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\n"))
	if err := os.MkdirAll(filepath.Dir(b.ConfigPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.ConfigPath, []byte("[launch.defaults]\nmodel = \"winner\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := nativeMigrationTxnOps()
	native := ops.sourceRevalidate
	calls := 0
	ops.sourceRevalidate = func(source *config.LegacySnapshot) error {
		calls++
		if calls == 3 {
			return config.ErrLegacySourceMissing
		}
		return native(source)
	}
	result := migrateLegacyAutomatically(b, config.LoadPath(b.ConfigPath), ops)
	if result.Err != nil || result.Effective.Defaults.Model != "winner" || result.Retirement != retirementRemoved {
		t.Fatalf("waiter result=%+v", result)
	}
	// The peer left binary_path out of config.toml; this launch must still be
	// refused it, not sent to PATH, and told why.
	if result.Effective.Defaults.BinaryPath != "/legacy/claude" || !errors.Is(result.Effective.Defaults.BinaryFileError("claude"), config.ErrLegacyBinaryPath) {
		t.Errorf("waiter effective binary_path = %q (%v), want the legacy path refused", result.Effective.Defaults.BinaryPath, result.Effective.Defaults.BinaryFileError("claude"))
	}
	if want := "claunch.conf was migrated by another forgectl process; binary_path from claunch.conf was not migrated because nothing judged who could write that file: set it in [launch.defaults] in config.toml"; result.Notice != want {
		t.Errorf("waiter notice = %q, want %q", result.Notice, want)
	}
	if len(result.DroppedBinaryKeys) != 1 || result.DroppedBinaryKeys[0] != "binary_path" {
		t.Errorf("waiter dropped = %v, want [binary_path]", result.DroppedBinaryKeys)
	}
}

// TestMigrationConcurrent_WaiterSaysNothingWhenConfigSetsTheKey: a key
// config.toml already sets was never going to come from the legacy file, so
// the waiter keeps config.toml's value and has nothing to report.
func TestMigrationConcurrent_WaiterSaysNothingWhenConfigSetsTheKey(t *testing.T) {
	base := t.TempDir()
	b := transactionBoundary(t, base, []byte("[defaults]\nmodel = \"sonnet\"\nbinary_path = \"/legacy/claude\"\n"))
	if err := os.MkdirAll(filepath.Dir(b.ConfigPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.ConfigPath, []byte("[launch.defaults]\nmodel = \"winner\"\nbinary_path = \"/own/claude\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := nativeMigrationTxnOps()
	native := ops.sourceRevalidate
	calls := 0
	ops.sourceRevalidate = func(source *config.LegacySnapshot) error {
		calls++
		if calls == 3 {
			return config.ErrLegacySourceMissing
		}
		return native(source)
	}
	result := migrateLegacyAutomatically(b, config.LoadPath(b.ConfigPath), ops)
	if result.Err != nil || result.Retirement != retirementRemoved {
		t.Fatalf("waiter result=%+v", result)
	}
	if result.Effective.Defaults.BinaryPath != "/own/claude" || result.Notice != "" || len(result.DroppedBinaryKeys) != 0 {
		t.Errorf("waiter binary_path=%q notice=%q dropped=%v, want config.toml's path and no notice", result.Effective.Defaults.BinaryPath, result.Notice, result.DroppedBinaryKeys)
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

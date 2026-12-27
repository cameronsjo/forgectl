package cli

import (
	"log/slog"
	"os"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// overlaySyncedDefaults fills empty launch-default fields from the synced
// defaults file named by `[launch] defaults_source`, so a value another machine
// set (and pushed) reaches this one through the dotfiles pull. This machine's
// own config.toml wins: only fields it leaves unset are taken from the synced
// file. A missing file is silent — nothing has been synced yet — while an
// unreadable or unparseable one is a clear warning that changes nothing, so a
// launch never depends on the synced file being present or valid. Binary paths,
// env and add_dir are machine-local and are never taken from the synced file.
func overlaySyncedDefaults(lc config.LaunchConfig) config.LaunchConfig {
	src := expandDefaultsSource(strings.TrimSpace(lc.DefaultsSource))
	if src == "" {
		return lc
	}
	data, err := os.ReadFile(src) //nolint:gosec // G304: an operator-configured launch defaults_source path
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("Could not read the launch defaults_source; using this machine's config only.",
				"path", termsafe.QuotePath(src), "error", safeText(err.Error()))
		}
		return lc
	}
	var synced config.Config
	if _, err := toml.Decode(string(data), &synced); err != nil {
		slog.Warn("The launch defaults_source did not parse; using this machine's config only.",
			"path", termsafe.QuotePath(src), "error", safeText(err.Error()))
		return lc
	}
	lc.Defaults = fillLaunchDefaultsUnder(lc.Defaults, synced.Launch.Defaults)
	return lc
}

// fillLaunchDefaultsUnder returns base with each unset posture field taken from
// fb (the synced file). base — this machine's own config — always wins where it
// set a value; fb only fills the gaps. Machine-local fields (binary paths, env,
// add_dir) are left untouched.
func fillLaunchDefaultsUnder(base, fb config.LaunchDefaults) config.LaunchDefaults {
	base.Harness = orStr(base.Harness, fb.Harness)
	base.Model = orStr(base.Model, fb.Model)
	base.Provider = orStr(base.Provider, fb.Provider)
	base.Effort = orStr(base.Effort, fb.Effort)
	base.PermissionMode = orStr(base.PermissionMode, fb.PermissionMode)
	base.ApprovalPolicy = orStr(base.ApprovalPolicy, fb.ApprovalPolicy)
	base.Sandbox = orStr(base.Sandbox, fb.Sandbox)
	if base.AllowDanger == nil {
		base.AllowDanger = fb.AllowDanger
	}
	if base.Claude == nil {
		base.Claude = fb.Claude
	}
	if base.Codex == nil {
		base.Codex = fb.Codex
	}
	if base.Pi == nil {
		base.Pi = fb.Pi
	}
	if base.Agy == nil {
		base.Agy = fb.Agy
	}
	return base
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

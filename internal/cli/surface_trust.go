package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// errUntrustedFolder refuses a surface launch whose directory the harness
// (Claude Code, codex or pi) has never trusted for the account the session will
// run as (forgectl#1240).
// Without it the launch exits 0 and the session sits at the folder-trust
// dialog in a pane nobody may be watching, and the first sign is `surface
// ready` reporting the dialog. forgectl never writes trust itself: the dialog
// guards repo-supplied hooks, MCP servers and CLAUDE.md, so the operator
// answers it once, by hand.
var errUntrustedFolder = errors.New("launch: the harness has not trusted this folder")

// claudeTrustState is what the folder-trust check could tell.
type claudeTrustState int

const (
	// trustUnknown: the account's config could not be read or parsed, so the
	// check refuses nothing. A missing file is unknown too: Claude Code then
	// also runs its first-start onboarding, which the check does not model.
	trustUnknown claudeTrustState = iota
	trustTrusted
	trustUntrusted
)

// claudeGlobalConfigFile is the file Claude Code keeps an account's state in,
// folder trust included: <config dir>/.claude.json for a CLAUDE_CONFIG_DIR
// account, else ~/.claude.json. A legacy .config.json in the config home
// (CLAUDE_CONFIG_DIR, else ~/.claude) wins when it exists, as it does for
// Claude Code. "" when no home is known for the default account.
func claudeGlobalConfigFile(configDir, home string) string {
	configHome := configDir
	if configHome == "" {
		if home == "" {
			return ""
		}
		configHome = filepath.Join(home, ".claude")
	}
	if legacy := filepath.Join(configHome, ".config.json"); fileExists(legacy) {
		return legacy
	}
	if configDir != "" {
		return filepath.Join(configDir, ".claude.json")
	}
	return filepath.Join(home, ".claude.json")
}

func fileExists(path string) bool {
	info, err := os.Stat(path) //nolint:gosec // G703: the harness account's config home, from CLAUDE_CONFIG_DIR or the home directory, only stat'd
	return err == nil && info.Mode().IsRegular()
}

// claudeFolderTrust reports whether dir is trusted in the Claude Code config
// file. Trust is inherited: Claude Code skips the dialog for a directory under
// any trusted one. That was observed live on 2.1.289
// (docs/plans/2026-09-28-forgectl-herdr-coordinator.md) and read from
// 2.1.296's source, whose check walks the parents of the session's cwd and
// also accepts the git root's own entry. So dir's physical path and every
// parent of it count, and the spelling given counts as an exact key. That is the widest reading of the
// inheritance rule, chosen so the check never refuses a folder the harness
// would open without the dialog.
func claudeFolderTrust(configFile, dir string) claudeTrustState {
	if configFile == "" {
		return trustUnknown
	}
	data, err := os.ReadFile(configFile) //nolint:gosec // G304: the harness account's own config file, read only
	if err != nil {
		return trustUnknown
	}
	var doc struct {
		Projects map[string]struct {
			HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return trustUnknown
	}
	trusted := func(path string) bool {
		return doc.Projects[path].HasTrustDialogAccepted || doc.Projects[filepath.ToSlash(path)].HasTrustDialogAccepted
	}
	// The spelling given counts only as an exact key: Claude Code sees the
	// physical path, so a trusted parent of a symlinked spelling
	// (/trusted/link -> /untrusted) says nothing about the folder.
	if trusted(filepath.Clean(dir)) {
		return trustTrusted
	}
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		physical = filepath.Clean(dir)
	}
	for d := physical; ; d = filepath.Dir(d) {
		if trusted(d) {
			return trustTrusted
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return trustUntrusted
}

// homeEnvKey is the environment variable a harness reads its home directory
// from on goos: USERPROFILE on Windows, where Node's os.homedir and Rust's
// home lookup read it, else HOME.
func homeEnvKey(goos string) string {
	if goos == "windows" {
		return "USERPROFILE"
	}
	return "HOME"
}

// sessionHomeEnv is the home the session environment env sets, by this
// platform's key (homeEnvKey), or "" when it sets none.
func sessionHomeEnv(env []string) string {
	return envValue(env, homeEnvKey(runtime.GOOS))
}

// sessionHome is the home directory the harness session resolves ~ and its
// default account files against: envHome, the home the session gets
// (sessionHomeEnv), when it is absolute, else forgectl's own home. An unset
// value means the session inherits forgectl's; a relative one would resolve
// against a working directory the check does not model. "" when neither is
// known, which makes the default account's trust unknown, so nothing is
// refused.
func sessionHome(envHome string) string {
	if filepath.IsAbs(envHome) {
		return envHome
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// checkClaudeFolderTrust refuses a claude launch into dir when the account
// whose config dir is configDir ("" for the default account) has not trusted
// it. envHome is the HOME the session gets (see sessionHome). It refuses only
// on a definite "untrusted": an unreadable config lets the launch go ahead as
// before.
func checkClaudeFolderTrust(dir, configDir, envHome string) error {
	home := sessionHome(envHome)
	file := claudeGlobalConfigFile(configDir, home)
	if claudeFolderTrust(file, dir) != trustUntrusted {
		return nil
	}
	run := "claude"
	if configDir != "" {
		run = "CLAUDE_CONFIG_DIR=" + quoteShellWord(configDir) + " claude"
	}
	return fmt.Errorf("%w: %s has no trusted entry, for it or a parent, in %s; trust it once by hand: cd %s && %s, accept the folder-trust dialog, then /exit",
		errUntrustedFolder, termsafe.QuotePath(dir), termsafe.QuotePath(file), quoteShellWord(dir), run)
}

// codexConfigFile is the file codex keeps folder trust in:
// <CODEX_HOME>/config.toml, else ~/.codex/config.toml. "" when neither a
// CODEX_HOME nor a home directory is known.
func codexConfigFile(codexHome, home string) string {
	if codexHome != "" {
		return filepath.Join(codexHome, "config.toml")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".codex", "config.toml")
}

// codexFolderTrust reports whether codex has a trust decision for any of
// dirs in its config file. Unlike Claude Code, codex does not inherit trust
// from a parent: a trusted home directory did not cover a new repository
// inside it (codex-cli 0.163.0, forgectl#1240). It keeps one
// [projects."<path>"] entry per folder, written under the repository root's
// physical path. So each dir counts by its exact spelling and its physical
// path, and no parent counts.
//
// Any recorded trust_level counts, "untrusted" included: that is a decision
// the operator already made, and codex does not ask again. Only a folder with
// no entry at all gets the dialog.
func codexFolderTrust(configFile string, dirs ...string) claudeTrustState {
	if configFile == "" {
		return trustUnknown
	}
	data, err := os.ReadFile(configFile) //nolint:gosec // G304: the harness account's own config file, read only
	if err != nil {
		return trustUnknown
	}
	var doc struct {
		Projects map[string]struct {
			TrustLevel string `toml:"trust_level"`
		} `toml:"projects"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return trustUnknown
	}
	decided := func(path string) bool {
		for _, key := range []string{path, filepath.ToSlash(path)} {
			if entry, ok := doc.Projects[key]; ok && entry.TrustLevel != "" {
				return true
			}
		}
		return false
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if decided(filepath.Clean(dir)) {
			return trustTrusted
		}
		if physical, err := filepath.EvalSymlinks(dir); err == nil && decided(physical) {
			return trustTrusted
		}
	}
	return trustUntrusted
}

// checkCodexFolderTrust refuses a codex launch when the account whose home is
// codexHome ("" for the default ~/.codex) has no trust entry for dir or for
// root, its repository root ("" outside a repository). The fix names root
// when there is one: codex applies trust to the repository root. Only a
// definite "untrusted" refuses; an unreadable config lets the launch go ahead.
// envHome is the HOME the session gets (see sessionHome).
func checkCodexFolderTrust(dir, root, codexHome, envHome string) error {
	home := sessionHome(envHome)
	file := codexConfigFile(codexHome, home)
	if codexFolderTrust(file, dir, root) != trustUntrusted {
		return nil
	}
	fixDir := root
	if fixDir == "" {
		fixDir = dir
	}
	run := "codex"
	if codexHome != "" {
		run = "CODEX_HOME=" + quoteShellWord(codexHome) + " codex"
	}
	return fmt.Errorf("%w: %s has no trust entry in %s; trust it once by hand: cd %s && %s, accept \"Trust this folder\", then /quit",
		errUntrustedFolder, termsafe.QuotePath(fixDir), termsafe.QuotePath(file), quoteShellWord(fixDir), run)
}

// checkSurfaceFolderTrust is the trust preflight for a plain surface launch:
// the claude check for a claude session, the codex check (with the folder's
// repository root, when it is in one) for a codex session, the pi check for a
// pi session. Other harnesses are not checked.
func checkSurfaceFolderTrust(ctx context.Context, run worker.GitRunner, harness, dir string, env []string) error {
	switch harness {
	case "claude":
		return checkClaudeFolderTrust(dir, envValue(env, "CLAUDE_CONFIG_DIR"), sessionHomeEnv(env))
	case "codex":
		root, err := worker.RepoTop(ctx, run, dir)
		if err != nil {
			root = "" // not a repository: codex trusts the folder itself
		}
		return checkCodexFolderTrust(dir, root, envValue(env, "CODEX_HOME"), sessionHomeEnv(env))
	case "pi":
		return checkPiFolderTrust(dir, "", envValue(env, "PI_CODING_AGENT_DIR"), sessionHomeEnv(env), false)
	}
	return nil
}

// quoteShellWord is shellQuote for a command printed in an error, falling
// back to the escaped form when the text cannot be one shell word.
func quoteShellWord(s string) string {
	if q, err := shellQuote(s); err == nil {
		return q
	}
	return termsafe.QuotePathMax(s, termsafe.PathEchoMaxRunes)
}

// envValue is the last value of key in a KEY=value list, or "".
func envValue(env []string, key string) string {
	v := ""
	for _, e := range env {
		if k, val, ok := strings.Cut(e, "="); ok && k == key {
			v = val
		}
	}
	return v
}

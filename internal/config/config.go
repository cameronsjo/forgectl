// Package config loads persistent user preferences for forgectl and wires the
// global slog logger. All public functions have safe zero-value defaults so a
// missing config file is never an error.
package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/tomlerr"
)

// logKeepDays is how many daily log files are retained before pruning.
const logKeepDays = 7

// Config holds user-settable defaults. Fields map directly to config.toml keys.
//
//	# ~/.config/forgectl/config.toml  (macOS: ~/Library/Application Support/forgectl/config.toml)
//	no_icons  = false
//	log_level = "off"   # off | debug | info | warn | error
//	log_file  = ""      # empty = auto (daily rotation, 7 days kept); "-" = stderr
//
//	[launch.defaults]    # per-project Claude Code launcher (forgectl launch)
//	model = "opus"
//	effort = ""          # low|medium|high|xhigh|max; unset = derived from the model
//	[[launch.project]]
//	match = "~/Projects/minute"
//	model = "sonnet"
//
//	[net]                # forgectl net — cached reachability probe
//	probe_host = "1.1.1.1"           # baked default; public host
//	probe_port = 443
//	ttl_seconds = 60
//	timeout_ms = 1000
//	[proxy]              # forgectl proxy — named proxy profiles
//	launch_profile = "work"   # applied to every launch/resume/surface launch
//	[proxy.profiles.work]
//	http_proxy  = "http://proxy.example:8080"
//	https_proxy = "http://proxy.example:8080"
//	no_proxy    = "localhost,127.0.0.1"
//	[bench]              # interop with the local bench (forgectl bench)
//	hearth_dir    = "~/Projects/hearth"      # else $HEARTH_DIR
//	chronicle_dir = "~/Projects/chronicle"   # else $CHRONICLE_DIR
//	otlp_endpoint = "http://localhost:16317" # hearth's frozen OTLP transport
//	otlp_protocol = "grpc"
//	telemetry     = false                    # opt-in: inject OTLP env into launches
//	[docker]             # forgectl docker — git-derived build/run/shell
//	default_platform = "linux/amd64" # --platform default when the flag is omitted
//	label_template    = ""           # extra "key=value" OCI label appended to every build
//	[clean]              # forgectl clean — dep/build-dir reclaim
//	default_root = "~/Projects"      # --root default when the flag is omitted
//	default_type = ""                # --type default: node|python|go|build, "" = all
//	[sessions]           # forgectl sessions — cross-machine operational concordance ETL
//	dsn     = "postgres://user@host:5433/concordance" # password via ~/.pgpass; env FORGECTL_SESSIONS_DSN wins
//	machine = ""                     # provenance label; default: short hostname
//	[github]             # deployment-wide GitHub host (spans projects + review)
//	host = ""                        # GitHub hostname, e.g. "github.example.com"; empty = github.com
//	[github_cache]       # how long pr dash, status and projects list reuse a GitHub result
//	pr_ttl_seconds   = 60            # pull-request searches; 1 to 86400
//	repo_ttl_seconds = 300           # an owner's repository list; 1 to 86400
//	[projects]           # forgectl projects — GitHub inventory scope
//	owners = ["your-login"]          # gh repo list scope; unset/[] = authenticated login
//	[[projects.wings]]   # optional: file these repos under <root>/<name>/<repo>, not the host tree
//	name  = "cadence-ecosystem"      # directory directly under the projects root
//	repos = ["cameronsjo/cadence"]   # "owner/name", matched case-insensitively
//	[review]             # forgectl review — cross-project work inventory
//	owners = ["your-login"]          # gh search --owner scope; unset/[] = authenticated login
//	[review.gitea]       # forgectl review — additional Gitea source (opt-in)
//	enabled = false                  # false by default; the tea CLI must be on PATH
//	host    = "git.example.com"      # required when enabled
//	login   = "your-login"           # optional; omitted → tea's own configured default login
//	owners  = ["your-login"]         # tea --owner scope, independent of [review] owners
//	[docs]               # forgectl docs — local markdown reader
//	roots = ["~/Projects/notes"]     # extra root dirs indexed alongside cwd/./docs
//	addr  = "127.0.0.1:4712"         # --addr default when the flag is omitted
//	[preflight]          # forgectl preflight — plugin/catalog alignment
//	catalog_path = ""    # override auto-locate; direct path to the generated catalog.md
//	default_set  = []    # extra "plugin@marketplace" entries always folded into the core-tier target
//	[update]             # forgectl update — weekly package-manager + OS maintenance
//	roster  = []          # step names to run when --only is omitted; empty = every roster step
//	log_dir = ""          # transcript log directory; empty = <config dir>/update-logs
//	[pr]                 # forgectl pr — bulk-launch cap and clean-room reviewer posture
//	max_concurrent = 4   # governs every launch path (pr <ref>, pr local, pr pick); <= 0 = default (4)
//	model  = ""          # reviewer model; unset = the ambient launch profile's
//	effort = ""          # reviewer effort; unset = the ambient profile's, re-derived when model is set
//	[theme]              # forgectl TUI colour theme
//	preset = "artificer" # "artificer" (default) | "legacy"
//	mode   = "dark"      # "auto" (default) | "dark" | "light"
//	[theme.colors]
//	accent = "#dbbb6f"                              # scalar: both modes
//	danger = { dark = "#e6a8a2", light = "#8a2418" } # table: per mode
//	[herdr.organize]     # forgectl herdr organize — group herdr tabs into workspaces
//	default = "misc"                 # workspace for tabs no rule matches
//	workspace_order = ["forge", "misc"]
//	[[herdr.organize.rule]]
//	glob      = "*/Projects/forge/* :: *"  # matched against "<cwd> :: <title>"
//	workspace = "forge"
//	[attention]          # forgectl attention — the per-machine attention queue
//	worker_prefix = "cos-"           # sessions whose name starts with this are workers
//	[sweep]              # forgectl sweep — the chief-of-staff ledger; nothing is defaulted
//	owner = "your-login"             # GitHub account whose repos the sweep covers
//	since = "2026-10-14"             # first day (UTC) whose merges and worker briefs count
//	briefs = "/abs/path/to/briefs"   # one subdirectory per worker
//	reviewers = ["pr-reviewer"]      # cadence-review marker names that count (a claim filter)
//	[[schedule.job]]     # forgectl schedule — a recurring job; repeat per job
//	name = "prune-notes"
//	command = ["prune-notes", "/abs/notes"]  # argv, no shell
//	at = "sun 03:00"                 # or every = "7d"
type Config struct {
	NoIcons   bool            `toml:"no_icons"`
	LogLevel  string          `toml:"log_level"`
	LogFile   string          `toml:"log_file"`
	Launch    LaunchConfig    `toml:"launch"`
	Workflow  WorkflowConfig  `toml:"workflow"`
	Net       NetConfig       `toml:"net"`
	Proxy     ProxyConfig     `toml:"proxy"`
	Bench     BenchConfig     `toml:"bench"`
	Clean     CleanConfig     `toml:"clean"`
	Sessions  SessionsConfig  `toml:"sessions"`
	Projects  ProjectsConfig  `toml:"projects"`
	Review    ReviewConfig    `toml:"review"`
	Docs      DocsConfig      `toml:"docs"`
	Pr        PrConfig        `toml:"pr"`
	Github    GithubConfig    `toml:"github"`
	GhCache   GhCacheConfig   `toml:"github_cache"`
	Theme     ThemeConfig     `toml:"theme"`
	Herdr     HerdrConfig     `toml:"herdr"`
	Resume    ResumeConfig    `toml:"resume"`
	Desk      DeskConfig      `toml:"desk"`
	Attention AttentionConfig `toml:"attention"`
	Sweep     SweepConfig     `toml:"sweep"`
	Surface   SurfaceConfig   `toml:"surface"`
	Schedule  ScheduleConfig  `toml:"schedule"`
	launchSet bool
	// resumeUnknown lists the undecoded keys under [resume], so
	// ResumeConfig.Validate can name a misspelled hook key instead of
	// running a hook that silently lost it.
	resumeUnknown []string
	// scheduleUnknown is the same for [schedule] (ScheduleConfig.Validate).
	scheduleUnknown []string
	// fileTrust is why someone else could have written the file LoadPath
	// read (ScheduleFileError); nil when nobody could.
	fileTrust error
	// launchUnknown lists the undecoded keys under [launch], so `launch`,
	// `launch which` and `launch doctor` can name a misspelled key
	// (allow_dangr, macth) instead of silently applying the built-in value
	// in its place (forgectl#1699).
	launchUnknown []string
	// herdrOrganizeSet records that [herdr.organize] is present in the file,
	// even as an empty table (what `forgectl init` writes).
	herdrOrganizeSet bool
	// decodeDegraded records that the config file existed but failed to
	// decode, so this Config may be missing sections the operator wrote.
	// Host-sensitive consumers (projects, review) must refuse loudly rather
	// than run against a silently-defaulted github.com — see DecodeDegraded.
	decodeDegraded bool
	// decodeErr is the failure behind decodeDegraded, already worded for the
	// operator: the file plus a line and column when it did not parse, or a
	// fixed reason when it could not be read (forgectl#684). Nil when the file
	// was absent or loaded cleanly.
	decodeErr error
}

// DecodeDegraded reports whether the loaded config file failed to decode and
// this Config is a partial fallback. A tolerant LoadPath is right for launch
// profiles, but a GitHub-Enterprise deployment whose [github] host line was
// lost to a parse error would silently query public github.com and stamp rows
// as that host's data — so the projects and review seams check this flag and
// refuse with a config error instead.
func (c Config) DecodeDegraded() bool {
	return c.decodeDegraded
}

// DecodeError returns why config.toml failed to load, or nil when it loaded or
// was absent. The error names the file and either, for a syntax error, the
// line and column, or, for a file that exists but cannot be read (permission
// denied, a directory, a FIFO), the reason. Execute refuses to run most
// commands on a non-nil value rather than fall back to defaults the operator
// never chose (forgectl#653, forgectl#684).
func (c Config) DecodeError() error {
	return c.decodeErr
}

// HasLaunchSection distinguishes an explicitly present but empty [launch]
// table from a missing table. The distinction is authoritative during legacy
// migration: even an empty table shadows the compatibility source.
func (c Config) HasLaunchSection() bool {
	return c.launchSet || !c.Launch.IsZero()
}

// LaunchUnknownKeysWarning names the keys under [launch] that forgectl does
// not read, or returns "" when there are none. Such a key is ignored, so a
// misspelled allow_danger or permission_mode leaves the built-in value in
// place, and a misspelled match skips its [[launch.project]] block
// (forgectl#1699). Launch stays tolerant and warns; `launch doctor` fails on
// it. The keys are quoted and capped through tomlerr.KeyStrings.
func (c Config) LaunchUnknownKeysWarning() string {
	if len(c.launchUnknown) == 0 {
		return ""
	}
	return "[launch]: unknown key(s) " + tomlerr.KeyStrings(c.launchUnknown) +
		" are ignored, so the built-in value applies in their place; fix the spelling in config.toml"
}

// LaunchUnknownKeys returns the keys under [launch] that forgectl does not
// read, as dotted names. See LaunchUnknownKeysWarning.
func (c Config) LaunchUnknownKeys() []string {
	return slices.Clone(c.launchUnknown)
}

// HasHerdrOrganizeSection reports whether the file defines [herdr.organize],
// even empty. `forgectl init` writes an empty one, and `herdr organize` words
// its no-rules guidance differently once the section exists.
func (c Config) HasHerdrOrganizeSection() bool {
	return c.herdrOrganizeSet || !c.Herdr.Organize.IsZero()
}

// LaunchConfig is the [launch] section: base defaults plus directory-keyed
// project overrides for the `forgectl launch` command group. The resolution
// logic (longest-prefix match, merge) lives in internal/launch — this package
// owns only the on-disk schema.
type LaunchConfig struct {
	Defaults LaunchDefaults `toml:"defaults"`
	// DefaultsSource is [launch] defaults_source: an optional path to a file
	// that `launch default set` ALSO writes the shared [launch.defaults] /
	// [launch.defaults.<harness>] block to, so a chezmoi-managed copy can sync
	// the defaults across machines. Empty disables the mirror and `set` writes
	// only this machine's config.toml. forgectl writes the file but never
	// commits or pushes it — the operator commits it to propagate (#1841).
	DefaultsSource string `toml:"defaults_source,omitempty"`
	// DefaultsSync is [launch] defaults_sync: when true (and defaults_source is
	// set), `launch default set` also commits just that one file and pushes it,
	// so the change reaches the other machines with no further step. It never
	// force-pushes and never stages anything but the defaults file; a rejected
	// or protected push stops with a message, leaving the commit local (#1841).
	DefaultsSync bool            `toml:"defaults_sync,omitempty"`
	Projects     []LaunchProject `toml:"project"`
	// Worker is [launch.worker]: the posture a coordinator's worker starts
	// with (`surface launch --worktree`). See LaunchWorker.
	Worker LaunchWorker `toml:"worker"`
	// Roles is [launch.roles.<name>]: declarative role profiles selected with
	// `--role <name>` on `forgectl launch`, `forgectl launch which`, and
	// `forgectl surface launch` (#1515).
	Roles map[string]LaunchRole `toml:"roles,omitempty"`
	// Harnesses is [launch.harnesses.<name>]: agent CLIs beyond the built-in
	// claude, codex and pi, selected by `harness = "<name>"` (#1543).
	Harnesses map[string]LaunchHarness `toml:"harnesses,omitempty"`

	// UsageStats is the informed opt-in for local launch statistics (#240).
	// Absent and explicit false are both disabled, and nothing but an operator
	// editing this key may set it: no migration, fallback, environment
	// variable, init, doctor, or stats path ever writes true here. See
	// internal/launch/usage.go for exactly what a recorded row contains.
	UsageStats bool `toml:"usage_stats"`
}

// LaunchWorker is [launch.worker]: a worker's posture. Each field left empty
// takes the built-in worker value (auto, workspace-write, on-request).
// A worker takes, field by field, the stricter of this and the matched
// [[launch.project]] block's own value; [launch.defaults] is the interactive
// posture and does not bind workers. The worker floor still caps the result.
type LaunchWorker struct {
	PermissionMode string `toml:"permission_mode,omitempty"`
	Sandbox        string `toml:"sandbox,omitempty"`
	ApprovalPolicy string `toml:"approval_policy,omitempty"`
	// Settings is a JSON file merged into a claude worker's --settings. It
	// may only remove things (plugins, skills, agents, the output style);
	// internal/launch/workersettings.go says which keys it takes (#1323).
	Settings string `toml:"settings,omitempty"`
	// Tools is the built-in tool allowlist a claude worker gets as --tools.
	// Unset keeps every built-in tool; internal/launch/workertools.go says
	// which names it takes.
	Tools []string `toml:"tools,omitempty"`
	// InheritLauncherMode lets `surface launch --inherit-mode` raise a claude
	// worker to the launching session's mode, capped at auto. Without it the
	// flag only tightens. The operator sets it, because the flag is the
	// caller's own unverifiable claim. It cannot be set with PermissionMode:
	// a worker takes one or the other.
	InheritLauncherMode bool `toml:"inherit_launcher_mode,omitempty"`
}

// LaunchRole is one [launch.roles.<name>] declarative role profile (#1515).
// Selecting a role exports FORGECTL_ROLE=<name> and (when Posture is set)
// FORGECTL_POSTURE=<posture>, and for Claude sessions applies CharterFile
// (--append-system-prompt-file), DisablePlugins (fail-closed guard-hook
// checked enabledPlugins in --settings), ExcludeClaudeMD / ClaudeMDExcludes
// (claudeMdExcludes in --settings), and SessionName (--name).
type LaunchRole struct {
	// CharterFile is a path to the role's system-prompt charter file, passed
	// to Claude Code as --append-system-prompt-file. A leading ~/ is expanded.
	CharterFile string `toml:"charter_file,omitempty"`
	// DisablePlugins lists plugin names (matched before @marketplace in
	// installed_plugins.json) to turn off in --settings. Every plugin stays on
	// unless the fail-closed guard-hook check proves it declares only
	// non-blocking hooks from a verifiable remote marketplace, or
	// AllowUnsafePluginDisable is explicitly true.
	DisablePlugins []string `toml:"disable_plugins,omitempty"`
	// Posture is the session's operational posture: "autonomous" or
	// "interactive" (or "" when unset), exported as FORGECTL_POSTURE.
	Posture string `toml:"posture,omitempty"`
	// ExcludeClaudeMD excludes the user's global CLAUDE.md, rules/**, and the
	// launch directory's CLAUDE.md and AGENTS.md via claudeMdExcludes.
	ExcludeClaudeMD bool `toml:"exclude_claude_md,omitempty"`
	// ClaudeMDExcludes adds explicit claudeMdExcludes globs/paths (leading ~/
	// expanded) to Claude's --settings.
	ClaudeMDExcludes []string `toml:"claude_md_excludes,omitempty"`
	// SessionName sets a default --name for interactive Claude sessions
	// launched under this role (e.g. "chief-of-staff"). Workers keep their
	// worker name.
	SessionName string `toml:"session_name,omitempty"`
	// AllowUnsafePluginDisable bypasses the guard-hook safety check for
	// DisablePlugins when explicitly set to true. Default false (fail-closed).
	AllowUnsafePluginDisable bool `toml:"allow_unsafe_plugin_disable,omitempty"`
}

// isZero reports whether the [launch.worker] table set nothing. An empty
// tools list is set (the launch refuses it), so only a nil one counts.
func (w LaunchWorker) isZero() bool {
	return w.PermissionMode == "" && w.Sandbox == "" && w.ApprovalPolicy == "" && w.Settings == "" && w.Tools == nil && !w.InheritLauncherMode
}

// LaunchDefaults is [launch.defaults]: the base posture applied when no project
// matches (and the floor a matching project overrides). AllowDanger is a pointer
// so an explicit `false` is distinguishable from "unset".
//
// Effort is a plain string, not a pointer, because there is no user for
// "explicitly emit no --effort flag": an unset value already derives a level
// from the model (launch.EffortForModel), and an unmapped model already emits
// nothing. The whole point of the key is raising or lowering a derived level,
// not suppressing one.
type LaunchDefaults struct {
	Harness         string            `toml:"harness"` // claude (default) | codex | pi | agy
	Model           string            `toml:"model"`
	Provider        string            `toml:"provider"` // Pi provider; empty = Pi's own default
	Effort          string            `toml:"effort"`   // low|medium|high|xhigh|max; unset = derived from Model
	PermissionMode  string            `toml:"permission_mode"`
	AllowDanger     *bool             `toml:"allow_danger"`
	ApprovalPolicy  string            `toml:"approval_policy"` // Codex: untrusted|on-request|never
	Sandbox         string            `toml:"sandbox"`         // Codex: read-only|workspace-write|danger-full-access
	Env             map[string]string `toml:"env"`
	AddDir          []string          `toml:"add_dir"`
	BinaryPath      string            `toml:"binary_path"`       // explicit claude path; env FORGECTL_CLAUDE_BIN wins
	CodexBinaryPath string            `toml:"codex_binary_path"` // env FORGECTL_CODEX_BIN wins
	PiBinaryPath    string            `toml:"pi_binary_path"`    // env FORGECTL_PI_BIN wins
	AgyBinaryPath   string            `toml:"agy_binary_path"`   // env FORGECTL_AGY_BIN wins

	// Per-harness default posture, `[launch.defaults.<harness>]`. Each block
	// overrides the scalars above when its harness is the one being launched,
	// so claude and agy can carry different models/effort/permission from one
	// config. A nil block changes nothing. Only the four built-ins have a slot;
	// a declared harness keeps using the top-level scalars for now.
	Claude *LaunchHarnessDefaults `toml:"claude"`
	Codex  *LaunchHarnessDefaults `toml:"codex"`
	Pi     *LaunchHarnessDefaults `toml:"pi"`
	Agy    *LaunchHarnessDefaults `toml:"agy"`

	// binaryTrust is why the file each binary path came from cannot be trusted
	// to choose an executable (BinaryFileError). Unexported, so the decoder
	// leaves it alone; a copy of LaunchDefaults carries it.
	binaryTrust binaryTrust
}

// LaunchHarnessDefaults is one `[launch.defaults.<harness>]` block: the posture
// scalars a single harness overrides. Only the fields a harness actually reads
// live here — binary paths, env and add_dir stay on the top-level
// [launch.defaults] because they are not posture and not harness-specific.
type LaunchHarnessDefaults struct {
	Model          string `toml:"model"`
	Provider       string `toml:"provider"`
	Effort         string `toml:"effort"`
	PermissionMode string `toml:"permission_mode"`
	AllowDanger    *bool  `toml:"allow_danger"`
	ApprovalPolicy string `toml:"approval_policy"`
	Sandbox        string `toml:"sandbox"`
}

// HarnessDefaults returns the `[launch.defaults.<harness>]` block for one of the
// four built-in harnesses, or nil when none is declared (or the name is not a
// built-in). The caller overlays its non-empty fields over the top-level
// [launch.defaults] scalars.
func (d LaunchDefaults) HarnessDefaults(harness string) *LaunchHarnessDefaults {
	switch harness {
	case "claude":
		return d.Claude
	case "codex":
		return d.Codex
	case "pi":
		return d.Pi
	case "agy":
		return d.Agy
	default:
		return nil
	}
}

// binaryTrust holds one verdict per harness binary key. A key a legacy file
// filled in a merge carries the legacy refusal, whatever config.toml's own
// verdict is.
type binaryTrust struct{ claude, codex, pi, agy error }

// ErrLegacyBinaryPath is the verdict on a binary path read from the legacy
// claunch config: that reader cannot judge who could write the file, so a
// path from it is refused rather than trusted.
var ErrLegacyBinaryPath = errors.New("a binary path from the legacy claunch config is not judged for who could write the file; set it in [launch.defaults] in config.toml")

// BinaryFileError says why the file the binary path for harness (claude,
// codex, pi or agy) came from cannot be trusted to choose an executable to run:
// owned by someone other than you or root, writable by group or other, or a
// legacy file. Nil when it can, when no file was read, or for any other
// harness. It was decided from the descriptor LoadPath read.
func (d LaunchDefaults) BinaryFileError(harness string) error {
	switch harness {
	case "claude":
		return d.binaryTrust.claude
	case "codex":
		return d.binaryTrust.codex
	case "pi":
		return d.binaryTrust.pi
	case "agy":
		return d.binaryTrust.agy
	}
	return nil
}

// WithBinaryTrustFrom carries the verdicts of base (the Config as LoadPath
// read it) onto lc, a launch profile rebuilt from a second decode of the same
// file (the legacy migration re-reads config.toml under its lock and decodes
// it without a verdict). A key with no verdict of its own takes base's when
// both hold the same path; a key set to a path base does not hold, with no
// verdict, has no known source and is refused like a legacy path.
func (lc LaunchConfig) WithBinaryTrustFrom(base LaunchConfig) LaunchConfig {
	carry := func(path, basePath string, own, baseTrust *error) {
		if path == "" || *own != nil {
			return
		}
		if path == basePath {
			*own = *baseTrust
			return
		}
		*own = ErrLegacyBinaryPath
	}
	d, b := &lc.Defaults, base.Defaults
	carry(d.BinaryPath, b.BinaryPath, &d.binaryTrust.claude, &b.binaryTrust.claude)
	carry(d.CodexBinaryPath, b.CodexBinaryPath, &d.binaryTrust.codex, &b.binaryTrust.codex)
	carry(d.PiBinaryPath, b.PiBinaryPath, &d.binaryTrust.pi, &b.binaryTrust.pi)
	carry(d.AgyBinaryPath, b.AgyBinaryPath, &d.binaryTrust.agy, &b.binaryTrust.agy)
	lc.Harnesses = harnessesWithTrustFrom(lc.Harnesses, base.Harnesses)
	return lc
}

// WithoutLegacyBinaryPaths returns lc without the binary paths that were read
// from the legacy file, and the config keys it dropped. The legacy migration
// renders from this, so it never copies a path nothing judged into a
// config.toml that LoadPath would then trust.
func (lc LaunchConfig) WithoutLegacyBinaryPaths() (LaunchConfig, []string) {
	var dropped []string
	drop := func(key string, path *string, trust error) {
		if *path != "" && errors.Is(trust, ErrLegacyBinaryPath) {
			*path = ""
			dropped = append(dropped, key)
		}
	}
	d := &lc.Defaults
	drop("binary_path", &d.BinaryPath, d.binaryTrust.claude)
	drop("codex_binary_path", &d.CodexBinaryPath, d.binaryTrust.codex)
	drop("pi_binary_path", &d.PiBinaryPath, d.binaryTrust.pi)
	drop("agy_binary_path", &d.AgyBinaryPath, d.binaryTrust.agy)
	return lc, dropped
}

// untrustedLegacy marks every binary path in lc as read from the legacy file.
func untrustedLegacy(lc LaunchConfig) LaunchConfig {
	lc.Defaults.binaryTrust = binaryTrust{ErrLegacyBinaryPath, ErrLegacyBinaryPath, ErrLegacyBinaryPath, ErrLegacyBinaryPath}
	return lc
}

// LaunchProject is one [[launch.project]] directory-keyed override block.
type LaunchProject struct {
	Match          string            `toml:"match"`
	Harness        string            `toml:"harness"`
	Model          string            `toml:"model"`
	Provider       string            `toml:"provider"`
	Effort         string            `toml:"effort"`
	PermissionMode string            `toml:"permission_mode"`
	AllowDanger    *bool             `toml:"allow_danger"`
	ApprovalPolicy string            `toml:"approval_policy"`
	Sandbox        string            `toml:"sandbox"`
	Env            map[string]string `toml:"env"`
	AddDir         []string          `toml:"add_dir"`
}

// IsZero reports whether the [launch] section was absent or empty — the signal
// the launcher uses to fall back to a legacy claunch.conf.
//
// A [launch.worker] table counts toward non-empty the same way usage_stats
// does, below.
//
// usage_stats counts toward non-empty, which changes how one specific operator
// is routed: someone holding both a claunch.conf and a config.toml containing
// nothing but the opt-in used to get wholesale legacy import and now gets the
// additive shadow-merge in MergeLegacyIntoLaunch. Every legacy setting survives
// either route — the difference is which code path carries it, and that is
// worth stating here because the opt-in reads like it should be inert.
func (lc LaunchConfig) IsZero() bool {
	return len(lc.Projects) == 0 && lc.Defaults.isZero() && lc.Worker.isZero() && len(lc.Roles) == 0 && len(lc.Harnesses) == 0 && !lc.UsageStats
}

// WorkflowConfig is the [workflow] section: extra strip-list entries the
// `strip` step adds when a workflow file's [[step]] omits `globs`. It WIDENS
// quarantine.DefaultTargets (#20) rather than replacing it — the built-in
// clean room is forgectl's own control, not something an operator narrows from
// this key by accident; see quarantine.stripFallback. To use a narrower list,
// set `globs` on the [[step]] itself.
type WorkflowConfig struct {
	StripGlobs []string `toml:"strip_globs"`
}

// IsZero reports whether the [workflow] section was absent or empty.
func (wc WorkflowConfig) IsZero() bool {
	return len(wc.StripGlobs) == 0
}

// NetConfig is the [net] section: the endpoint `forgectl net` probes for
// reachability, and how long a cached answer stays fresh. A zero value means
// "section absent" — internal/net's Client applies its own built-in defaults
// (probe_host 1.1.1.1, probe_port 443, ttl_seconds 60, timeout_ms 1000) for
// whichever fields are left unset. Those defaults point at a public host, so
// an unconfigured [net] answers "is the internet up" — set probe_host to an
// internal-only endpoint for an internal-network answer.
type NetConfig struct {
	ProbeHost  string `toml:"probe_host"`
	ProbePort  int    `toml:"probe_port"`
	TTLSeconds int    `toml:"ttl_seconds"`
	TimeoutMs  int    `toml:"timeout_ms"`
}

// IsZero reports whether the [net] section was absent or empty.
func (nc NetConfig) IsZero() bool {
	return nc.ProbeHost == "" && nc.ProbePort == 0 && nc.TTLSeconds == 0 && nc.TimeoutMs == 0
}

// ProxyConfig is the [proxy] section: named profiles whose values are emitted
// only by `forgectl proxy use NAME` for a shell wrapper to capture and eval,
// or injected into a launched harness's environment by LaunchProfile.
// The generic config renderer deliberately exposes profile names but, because
// Profiles is a map, applies its map-value redaction policy to every value.
type ProxyConfig struct {
	Profiles map[string]ProxyProfile `toml:"profiles"`

	// LaunchProfile names the profile every launch injects into the harness
	// environment. A profile name is not sensitive — only its values are — so
	// this renders plain in config output while the profile it names stays
	// redacted. Empty means launches inherit whatever proxy variables the
	// calling shell exported, which is the behaviour of every release before
	// this field existed.
	LaunchProfile string `toml:"launch_profile"`
}

// ErrUnknownLaunchProfile reports a launch_profile naming a profile the config
// does not define. Refusing beats launching unproxied: a typo that fell back to
// the calling shell's variables would leave the harness reaching the network by
// a path the operator did not choose, and the launch would look successful.
// The message names the profile because a profile NAME is not sensitive — only
// its values are.
var ErrUnknownLaunchProfile = errors.New("proxy: launch_profile names no configured profile")

// ErrEmptyLaunchProfile reports a launch_profile naming a profile that sets no
// values. Distinct from internal/proxy's ErrEmptyProfile, whose message sends
// the operator to `proxy off` — advice about the shell protocol that would
// neither explain nor fix an empty launch profile.
var ErrEmptyLaunchProfile = errors.New("proxy: launch_profile names a profile that sets no values")

// ErrLaunchProfileNoBypass reports a launch profile that routes traffic through
// a proxy but names no bypass list. Measured 2026-09-11 with curl 8.7.1: an
// ABSENT no_proxy and an EMPTY no_proxy are equivalent, and NEITHER bypasses
// loopback — `http://localhost:9/` was dialed at the proxy under both, and
// direct only with no_proxy=localhost. So a profile omitting no_proxy sends the
// harness's loopback requests to the proxy, whoever operates it.
//
// Only Go hard-codes a loopback exemption ahead of the bypass list, so
// forgectl's own HTTP is immune and a Go test suite cannot see this. The
// harness's curl, libcurl, and Node subprocesses are not immune — and forgectl
// points the harness at a loopback OTLP collector in the same breath.
//
// Refusing is cheap to satisfy (add one field) and the alternative is a silent
// egress path the operator did not choose, which is the same harm the
// unknown-profile refusal exists to prevent.
var ErrLaunchProfileNoBypass = errors.New(
	"proxy: launch_profile sets a proxy but no no_proxy, so the harness would send loopback traffic to it; " +
		"add no_proxy (include localhost and 127.0.0.1) to the profile")

// ResolveLaunchProfile returns the profile named by LaunchProfile, or ok=false
// when no launch profile is configured. It lives here rather than in
// internal/proxy so `forgectl launch doctor` can reach the same refusal the
// launch paths hit: a doctor that cannot see this key reports a healthy config
// while every launch refuses.
func (pc ProxyConfig) ResolveLaunchProfile() (profile ProxyProfile, ok bool, err error) {
	if pc.LaunchProfile == "" {
		return ProxyProfile{}, false, nil
	}
	profile, found := pc.Profiles[pc.LaunchProfile]
	if !found {
		return ProxyProfile{}, false, fmt.Errorf("%w: %s", ErrUnknownLaunchProfile, quoteConfigValue(pc.LaunchProfile))
	}
	if profile.IsZero() {
		return ProxyProfile{}, false, fmt.Errorf("%w: %s", ErrEmptyLaunchProfile, quoteConfigValue(pc.LaunchProfile))
	}
	if profile.RoutesTraffic() && profile.NoProxy == "" {
		return ProxyProfile{}, false, fmt.Errorf("%w: %s", ErrLaunchProfileNoBypass, quoteConfigValue(pc.LaunchProfile))
	}
	if field, found := profile.credentialField(); found {
		return ProxyProfile{}, false, fmt.Errorf("%w: %s sets %s", ErrLaunchProfileCredentials, quoteConfigValue(pc.LaunchProfile), field)
	}
	return profile, true, nil
}

// ErrLaunchProfileCredentials reports a launch profile whose proxy URL carries
// userinfo (user:pass@). The profile's values go into the environment of every
// launch, a review of someone else's code included, where the credential could
// be read. The message names the field, never
// its value.
var ErrLaunchProfileCredentials = errors.New(
	"proxy: launch_profile puts credentials in a proxy URL, which would put them in the environment of every launch; " +
		"remove the user:pass@ part and authenticate to the proxy another way")

// credentialField reports the first proxy field whose URL carries userinfo.
func (p ProxyProfile) credentialField() (string, bool) {
	for _, f := range []struct{ name, value string }{
		{"http_proxy", p.HTTPProxy},
		{"https_proxy", p.HTTPSProxy},
		{"all_proxy", p.AllProxy},
	} {
		if URLHasUserinfo(f.value) {
			return f.name, true
		}
	}
	return "", false
}

// URLHasUserinfo reports whether value, read as a URL, carries a user:pass@
// part. A value with no scheme is parsed as http://, the way curl reads a
// proxy. A value that does not parse counts as carrying userinfo when it
// contains an '@', so a malformed URL fails closed rather than slipping
// through. The empty string carries none.
//
// Two readings run, and either one refuses. Go's url.Parse is one; the other
// is authorityHasAt, because curl and Node read `http:/u:p@h` and
// `http:///u:p@h` as user:pass@h while url.Parse reads them as a path with no
// user. The consumer's parser decides where a credential goes, not ours.
func URLHasUserinfo(value string) bool {
	if value == "" {
		return false
	}
	if authorityHasAt(value) {
		return true
	}
	raw := value
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return strings.Contains(value, "@")
	}
	return u.User != nil
}

// Validate reports a proxy section that would make every launch refuse. It
// checks only the launch profile's resolvability; profile VALUES are validated
// at their sink, where the representability rules live.
func (pc ProxyConfig) Validate() error {
	_, _, err := pc.ResolveLaunchProfile()
	return err
}

// IsZero reports whether the section configures nothing: no named profiles and
// no launch profile.
func (pc ProxyConfig) IsZero() bool {
	return len(pc.Profiles) == 0 && pc.LaunchProfile == ""
}

// ProxyProfile is one [proxy.profiles.NAME] table. Each configured value is
// copied to both its lower- and upper-case environment spelling; an omitted
// value unsets both spellings so a profile switch cannot retain stale halves.
// Values are sensitive and must never appear in logs, errors, or ordinary
// config/status output.
type ProxyProfile struct {
	HTTPProxy  string `toml:"http_proxy"`
	HTTPSProxy string `toml:"https_proxy"`
	AllProxy   string `toml:"all_proxy"`
	NoProxy    string `toml:"no_proxy"`
}

// IsZero reports whether the profile sets no proxy value at all.
func (p ProxyProfile) IsZero() bool {
	return p.HTTPProxy == "" && p.HTTPSProxy == "" && p.AllProxy == "" && p.NoProxy == ""
}

// RoutesTraffic reports whether the profile names a proxy for any scheme. It
// deliberately excludes NoProxy, which routes nothing — it only carves
// exceptions out of whatever the other three set.
func (p ProxyProfile) RoutesTraffic() bool {
	return p.HTTPProxy != "" || p.HTTPSProxy != "" || p.AllProxy != ""
}

// The methods below make the never-print guarantee a property of the type
// rather than of every call site that happens to hold one. They mirror
// exec.SecretArg and backend.BootstrapCommand: every rendering interface the
// standard library reaches for — fmt, slog, encoding/json, encoding —
// answers with exec.Redacted. Reading a field explicitly still works, so the
// one sanctioned sink (internal/proxy's shell protocol) is unaffected.
//
// The guarantee has one documented exception, and it is a property of fmt,
// not of these methods: fmt consults Formatter/Stringer/GoStringer only when
// reflect.Value.CanInterface reports true, which is false for a value reached
// through an UNEXPORTED struct field. A holder keeping a Config,
// ProxyConfig, or ProxyProfile in an unexported field therefore renders the
// fields verbatim under %v/%+v — and slog's TextHandler renders a
// non-TextMarshaler value with exactly fmt.Sprintf("%+v", v). Closing that
// would mean holding the values in a closure the way exec.SecretArg does,
// which the TOML decoder's need for settable exported fields rules out. So:
// hold a proxy value in an exported field, or not at all.
// TestProxyProfile_RedactionIsScopedToExportedHolders pins this.

func (ProxyProfile) String() string   { return exec.Redacted }
func (ProxyProfile) GoString() string { return exec.Redacted }

func (ProxyProfile) Format(f fmt.State, verb rune) {
	if verb == 'q' {
		_, _ = io.WriteString(f, strconv.Quote(exec.Redacted))
		return
	}
	_, _ = io.WriteString(f, exec.Redacted)
}

func (ProxyProfile) LogValue() slog.Value { return slog.StringValue(exec.Redacted) }

func (ProxyProfile) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Quote(exec.Redacted)), nil
}

func (ProxyProfile) MarshalText() ([]byte, error) { return []byte(exec.Redacted), nil }

// ErrProxyProfileNotEncodable reports an attempt to TOML-encode a profile.
var ErrProxyProfileNotEncodable = errors.New(
	"config: a proxy profile cannot be TOML-encoded; write the [proxy.profiles] section from its fields")

// MarshalTOML makes a TOML encode of a profile fail loudly instead of
// destroying it. The BurntSushi encoder honors encoding.TextMarshaler, so
// MarshalText above — added for the redaction guarantee on the READ side —
// would otherwise rewrite a whole [proxy.profiles.NAME] table as the scalar
// `NAME = "[redacted]"`. There is no UnmarshalText, so that output does not
// even round-trip: the next load fails to decode the section. Silent data
// loss is the inverse of the failure this method set exists to prevent, and
// the encoder consults toml.Marshaler before encoding.TextMarshaler, so
// returning an error here is what makes the write path fail closed.
//
// No caller TOML-encodes a Config today; this exists so the one added later
// gets an error rather than a truncated config file.
func (ProxyProfile) MarshalTOML() ([]byte, error) { return nil, ErrProxyProfileNotEncodable }

// CleanConfig is the [clean] section: the default root and --type filter
// `forgectl clean` uses when the corresponding flag is omitted. A zero value
// means "section absent" — internal/clean's Client falls back to its own
// built-in default (~/Projects, every Kind) for whichever fields are unset.
type CleanConfig struct {
	DefaultRoot string `toml:"default_root"`
	DefaultType string `toml:"default_type"`
}

// IsZero reports whether the [clean] section was absent or empty.
func (cc CleanConfig) IsZero() bool {
	return cc.DefaultRoot == "" && cc.DefaultType == ""
}

// SessionsConfig is the [sessions] section: how `forgectl sessions` reaches
// the cross-machine operational concordance (an always-on Postgres holding the
// session index + runbook full-text index). A zero value means "section
// absent" — internal/sessions applies its own defaults (metrics/runbooks
// under the Cadence state home, machine from the short hostname) and requires a DSN from
// FORGECTL_SESSIONS_DSN or --dsn. The DSN SHOULD omit the password: pgx
// resolves it from ~/.pgpass (libpq-compatible), keeping the secret outside
// the repo and the config file.
type SessionsConfig struct {
	DSN         string `toml:"dsn"`          // e.g. postgres://user@host:5433/concordance
	Machine     string `toml:"machine"`      // provenance label; default: short hostname
	MetricsDir  string `toml:"metrics_dir"`  // default Cadence XDG state metrics
	RunbooksDir string `toml:"runbooks_dir"` // default Cadence XDG state runbooks
}

// IsZero reports whether the [sessions] section was absent or empty.
func (sc SessionsConfig) IsZero() bool {
	return sc.DSN == "" && sc.Machine == "" && sc.MetricsDir == "" && sc.RunbooksDir == ""
}

// ProjectsConfig is the [projects] section: which GitHub.com accounts
// `forgectl projects` enumerates. A zero value — the section absent, or
// `owners = []` written explicitly — means "the authenticated GitHub.com
// login", resolved once per operation by internal/githubauth.
//
// It is deliberately independent of ReviewConfig.Owners: which repos you jump
// between and which repos you triage work in are different policies, and
// neither list ever inherits from the other. Owner values are low-trust argv
// input; internal/githubauth validates them against the anchored owner
// charset and bounds the set before any subprocess is spawned.
type ProjectsConfig struct {
	Owners []string     `toml:"owners"`
	Wings  []WingConfig `toml:"wings"`
}

// IsZero reports whether the [projects] section was absent or empty. A section
// carrying only wings is present: `[[projects.wings]]` with no `owners` is a
// legitimate configuration (wings steer placement, owners steer enumeration),
// and reporting it absent would make the CLI seam skip a table the operator
// wrote.
func (pc ProjectsConfig) IsZero() bool {
	return len(pc.Owners) == 0 && len(pc.Wings) == 0
}

// WingConfig is one `[[projects.wings]]` entry: a named directory directly
// under the projects root that a listed set of repos is filed into, instead of
// the host/owner/name tree.
//
// This is PLACEMENT, and it is deliberately config rather than inference:
// where a NEW clone belongs is a judgment call about how the operator groups
// work, and disk state cannot answer it — a wing tells you what already lives
// there, not what should. Wing DISCOVERY is the mirror-image decision and is
// structural (a depth-1 directory holding at least one git repo), so a wing
// missing from this table is still listed; it just is not a clone target.
//
// Name lands verbatim as a filesystem path segment directly under the projects
// root, where it shares a namespace with the host trees — so it is validated
// against the same anchored charset a host segment is, and a name colliding
// with the configured GitHub host is refused at the CLI seam.
type WingConfig struct {
	Name  string   `toml:"name"`
	Repos []string `toml:"repos"` // "owner/name", matched case-insensitively
}

// ReviewConfig is the [review] section: which owners `forgectl review` fans
// its gh searches across, plus the opt-in Gitea source. A zero value means
// "section absent" — the GitHub source then resolves the authenticated
// GitHub.com login, exactly as an absent [projects] section does, and
// independently of it. Owner values are low-trust argv input; the search
// layer validates them against the anchored owner charset.
type ReviewConfig struct {
	Owners []string    `toml:"owners"`
	Gitea  GiteaConfig `toml:"gitea"`
}

// IsZero reports whether the [review] section was absent or empty.
func (rc ReviewConfig) IsZero() bool {
	return len(rc.Owners) == 0 && rc.Gitea.IsZero()
}

// PrConfig is the [pr] section: `forgectl pr pick`'s bulk-launch concurrency
// cap, plus the clean-room reviewer's model and effort. A zero value means
// "section absent" — internal/pr owns the built-in concurrency default
// (DefaultMaxConcurrentReviews) applied when MaxConcurrent is unset or
// non-positive, and an unset Model/Effort leaves the reviewer on the ambient
// launch profile's posture, per the house zero-means-absent convention every
// other *Config section in this file follows.
//
// SECURITY BOUNDARY — this section carries model and effort ONLY, and
// TestPrConfig_FieldSetIsPinned enforces that. The clean-room review's
// hardening (AllowDanger=false, PermissionMode="plan", StrictMCP=true,
// AddDir=nil) is forgectl's own control over a third party's checkout, not an
// operator preference. A `permission_mode` key here would let a config file
// turn that control off; adding one is a deliberate act that must break the
// pinning test first.
type PrConfig struct {
	MaxConcurrent int `toml:"max_concurrent"`
	// Model overrides the reviewer's model independently of whatever repo it
	// happens to be reviewing. Setting it re-derives Effort from the new model
	// (internal/pr launchInline) rather than carrying the ambient repo's level
	// across — see that call site for why filling only when empty is wrong.
	Model string `toml:"model"`
	// Effort overrides the reviewer's --effort outright, beating both the
	// ambient profile and the Model-derived level.
	Effort string `toml:"effort"`
}

// IsZero reports whether the [pr] section was absent or empty.
func (pc PrConfig) IsZero() bool {
	return pc.MaxConcurrent == 0 && pc.Model == "" && pc.Effort == ""
}

// GithubConfig is the [github] section: the one GitHub host this deployment's
// projects and review inventories talk to. A zero value means github.com. The
// section is deliberately deployment-wide rather than per-module: divergent
// per-module hosts would stamp clones and review keys with different hosts —
// exactly the mislabeling internal/githubauth's pin exists to prevent. The
// section name leaves room for a later [[github.hosts]] multi-source form
// (declined for now — forgectl#412).
//
// SECURITY BOUNDARY — this section carries the host ONLY, and
// TestGithubConfig_FieldSetIsPinned enforces that. The value is low-trust
// config input: internal/githubauth.ResolveHost validates it against an
// anchored hostname allowlist before it may reach a subprocess env, and any
// non-default host has the gh token env vars scrubbed so a hostile host line
// cannot redirect an ambient credential. Adding a field here that widens what
// a config file can steer is a deliberate act that must break the pinning
// test first.
type GithubConfig struct {
	Host string `toml:"host"`
}

// IsZero reports whether the [github] section was absent or empty.
func (gc GithubConfig) IsZero() bool {
	return gc.Host == ""
}

// GiteaConfig is the [review.gitea] section: forgectl review's opt-in second
// source, a self-hosted Gitea instance enumerated over the tea CLI (Phase
// C). A zero value means "section absent" or disabled — the review module
// omits the source entirely rather than constructing one doomed to error at
// Items() time. Host and Owners are low-trust config input headed for an
// argv and a persisted store key: Host is validated at review.NewGitea
// construction (an anchored hostname charset, since it lands in every
// Item's Host field); Owners ride the same anchored owner/repo charset
// every review/pr owner does, validated per-query in Items.
type GiteaConfig struct {
	Enabled bool     `toml:"enabled"`
	Host    string   `toml:"host"`
	Login   string   `toml:"login"`
	Owners  []string `toml:"owners"`
}

// IsZero reports whether the [review.gitea] section was absent or empty.
func (gc GiteaConfig) IsZero() bool {
	return !gc.Enabled && gc.Host == "" && gc.Login == "" && len(gc.Owners) == 0
}

// ThemeRoleNames lists every colour role the TUI theme accepts, in the exact
// order they are documented to an operator — the [theme].colors keys, and the
// list ThemeConfig.Validate joins into its "unknown role" error.
var ThemeRoleNames = []string{
	"accent", "ok", "danger", "warn", "active", "muted", "meta", "dim", "fg", "steel",
	"brand", "surfaceraised", "accentfill", "onaccent", "urgentfill", "onurgent", "bg",
}

// themeRoleSet is ThemeRoleNames as a lookup set, built once. Role keys are
// compared case-insensitively, so the set holds only the canonical (already
// lowercase) spellings.
var themeRoleSet = func() map[string]bool {
	set := make(map[string]bool, len(ThemeRoleNames))
	for _, name := range ThemeRoleNames {
		set[name] = true
	}
	return set
}()

// hexColorRe matches a strict #rrggbb hex colour — no shorthand, no alpha.
var hexColorRe = lazyregexp.New(`^#[0-9a-fA-F]{6}$`)

// ThemeConfig is the [theme] section: which built-in palette the TUI starts
// from, which mode it renders in, and any per-role colour overrides. A zero
// value means "section absent" — the TUI applies its own baked defaults.
type ThemeConfig struct {
	Preset string                   `toml:"preset"`
	Mode   string                   `toml:"mode"`
	Colors map[string]ColorOverride `toml:"colors"`
}

// Validate reports the first semantically invalid [theme] value. Colors is
// walked in sorted key order so the error is the same on every run, mirroring
// DocsConfig.Validate above.
func (tc ThemeConfig) Validate() error {
	switch tc.Preset {
	case "", "artificer", "legacy":
	default:
		return fmt.Errorf("[theme].preset = %s: must be \"artificer\" or \"legacy\"", quoteConfigValue(tc.Preset))
	}
	switch tc.Mode {
	case "", "auto", "dark", "light":
	default:
		return fmt.Errorf("[theme].mode = %s: must be \"auto\", \"dark\", or \"light\"", quoteConfigValue(tc.Mode))
	}

	keys := make([]string, 0, len(tc.Colors))
	for key := range tc.Colors {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	// Canonical role name -> the spelling that claimed it. Role keys match
	// case-insensitively, so `accent` and `ACCENT` are one role written twice,
	// and TOML permits both in a table. Without this check ValidatePath reports
	// the file as valid while theme.FromConfig rejects it at startup — doctor
	// would say the config is fine about a config the binary refuses.
	claimed := make(map[string]string, len(keys))

	for _, key := range keys {
		canonical := strings.ToLower(key)
		if !themeRoleSet[canonical] {
			return fmt.Errorf("[theme].colors[%s]: unknown role; roles are %s", quoteConfigValue(key), strings.Join(ThemeRoleNames, ", "))
		}
		if prev, dup := claimed[canonical]; dup {
			return fmt.Errorf("[theme].colors: role %q set twice, as %s and %s; keep one", canonical, quoteConfigValue(prev), quoteConfigValue(key))
		}
		claimed[canonical] = key
		c := tc.Colors[key]
		if c.Dark == "" && c.Light == "" {
			return fmt.Errorf("[theme].colors[%s]: no colour given", quoteConfigValue(key))
		}
		if c.Dark != "" && !hexColorRe.MatchString(c.Dark) {
			return fmt.Errorf("[theme].colors[%s].dark = %s: must be a #rrggbb hex colour", quoteConfigValue(key), quoteConfigValue(c.Dark))
		}
		if c.Light != "" && !hexColorRe.MatchString(c.Light) {
			return fmt.Errorf("[theme].colors[%s].light = %s: must be a #rrggbb hex colour", quoteConfigValue(key), quoteConfigValue(c.Light))
		}
	}
	return nil
}

// IsZero reports whether the [theme] section was absent or empty.
func (tc ThemeConfig) IsZero() bool {
	return tc.Preset == "" && tc.Mode == "" && len(tc.Colors) == 0
}

// ColorOverride is one role's colour, either a single hex value used for both
// modes or a per-mode pair. A field left empty means "no override for that
// mode" — it is not itself a colour value, and ThemeConfig.Validate treats
// both fields empty as an error rather than a silent no-op, since a bare
// `role = {}` in the file is never what an operator meant.
type ColorOverride struct {
	Dark  string `toml:"dark"`
	Light string `toml:"light"`
}

// UnmarshalTOML accepts either TOML spelling [theme.colors] writes: a bare
// hex string, which sets both Dark and Light, or a table with "dark"/"light"
// keys, either of which may be omitted. Any other TOML shape is a decode
// error naming what was found, so a malformed [theme.colors] entry fails
// loudly here rather than leaving both fields silently empty. ThemeConfig.Validate
// (not this method) is responsible for checking that the resulting strings
// are well-formed hex colours — Load must stay tolerant, and only strict
// decode callers (ValidatePath) reject a bad value.
func (co *ColorOverride) UnmarshalTOML(data any) error {
	switch v := data.(type) {
	case string:
		co.Dark = v
		co.Light = v
		return nil
	case map[string]any:
		if raw, ok := v["dark"]; ok {
			s, ok := raw.(string)
			if !ok {
				return fmt.Errorf("[theme.colors]: dark must be a string, got %T", raw)
			}
			co.Dark = s
		}
		if raw, ok := v["light"]; ok {
			s, ok := raw.(string)
			if !ok {
				return fmt.Errorf("[theme.colors]: light must be a string, got %T", raw)
			}
			co.Light = s
		}
		// An unrecognized key is an ERROR, not something to drop. A typo like
		// `{ dark = "#111111", ligth = "#222222" }` otherwise decodes with the
		// misspelt half discarded and passes Validate, because Dark is set —
		// so the operator's light colour silently never applies and nothing
		// anywhere says so. This branch's doc comment promises a malformed
		// entry fails loudly; without this it did not.
		var unknown []string
		for k := range v {
			if k != "dark" && k != "light" {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			// Keys are the operator's own text: quoted and capped (#706),
			// and at most a few of them, so a pasted table cannot flood
			// the error.
			const maxShown = 5
			shown := make([]string, 0, maxShown)
			for i, k := range unknown {
				if i == maxShown {
					shown = append(shown, "…")
					break
				}
				shown = append(shown, quoteConfigValue(k))
			}
			return fmt.Errorf("[theme.colors]: unknown key(s) %s; a colour table takes only dark and light",
				strings.Join(shown, ", "))
		}
		return nil
	default:
		return fmt.Errorf("[theme.colors]: expected a hex string or a {dark=, light=} table, got %T", data)
	}
}

// DocsConfig is the [docs] section: extra root directories `forgectl docs`
// indexes alongside its built-in defaults (cwd, ./docs), and the bind address
// `serve` uses when --addr is omitted. A zero value means "section absent" —
// internal/docs applies its own built-in defaults for whichever fields are
// unset.
type DocsConfig struct {
	Roots []string `toml:"roots"`
	Addr  string   `toml:"addr"`
	// RootKinds overrides docs.detectRootKind's filesystem-based inference
	// for a root, keyed by the root path; internal/docs matches keys to
	// roots by absolute cleaned path, so "." and "./docs" name the same
	// roots the CLI derives. A leading "~" or "~/" in a key expands to the
	// home directory at use (ExpandHome), not at decode, so the printable
	// effective config shows the path as written. Values are RootKindDocs or
	// RootKindVault; any other value is a config error (Validate names the
	// key, the value, and the two allowed values).
	RootKinds map[string]string `toml:"root_kinds"`
	// SearchBackend picks the `docs search` backend when --backend is
	// omitted: SearchBackendRipgrep (the default when empty) or
	// SearchBackendQMD. qmd is opt-in only, never chosen because it is
	// installed. Any other value is a config error.
	SearchBackend string `toml:"search_backend"`
}

// The two values [docs].search_backend accepts. internal/docs names the same
// backends with the same strings.
const (
	SearchBackendRipgrep = "ripgrep"
	SearchBackendQMD     = "qmd"
)

// The two values [docs].root_kinds accepts.
const (
	RootKindDocs  = "docs"
	RootKindVault = "vault"
)

// Validate reports the first semantically invalid [docs] value, in key
// order so the error is the same on every run. root_kinds and search_backend
// carry closed value sets; Roots and Addr are validated by their consumers
// against the filesystem and the network, which a config check cannot do.
func (dc DocsConfig) Validate() error {
	switch dc.SearchBackend {
	case "", SearchBackendRipgrep, SearchBackendQMD:
	default:
		return fmt.Errorf("[docs].search_backend = %s: must be %q or %q", quoteConfigValue(dc.SearchBackend), SearchBackendRipgrep, SearchBackendQMD)
	}
	keys := make([]string, 0, len(dc.RootKinds))
	for key := range dc.RootKinds {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		switch value := dc.RootKinds[key]; value {
		case RootKindDocs, RootKindVault:
		default:
			return fmt.Errorf("[docs].root_kinds[%s] = %s: must be %q or %q", quoteConfigValue(key), quoteConfigValue(value), RootKindDocs, RootKindVault)
		}
	}
	return nil
}

// IsZero reports whether the [docs] section was absent or empty.
func (dc DocsConfig) IsZero() bool {
	return len(dc.Roots) == 0 && dc.Addr == "" && len(dc.RootKinds) == 0 && dc.SearchBackend == ""
}

// ExpandHome returns a copy of dc with a leading "~" or "~/" expanded to home
// in every Roots entry and every RootKinds key. It runs at use, not at decode,
// so the printable effective configuration keeps the paths as written. Two
// keys that expand to the same path with different kinds are an error; with
// the same kind they merge.
func (dc DocsConfig) ExpandHome(home string) (DocsConfig, error) {
	out := dc
	if dc.Roots != nil {
		out.Roots = make([]string, len(dc.Roots))
		for i, r := range dc.Roots {
			out.Roots[i] = expandTilde(r, home)
		}
	}
	if dc.RootKinds == nil {
		return out, nil
	}
	keys := make([]string, 0, len(dc.RootKinds))
	for key := range dc.RootKinds {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out.RootKinds = make(map[string]string, len(dc.RootKinds))
	origin := make(map[string]string, len(dc.RootKinds))
	for _, key := range keys {
		expanded := expandTilde(key, home)
		value := dc.RootKinds[key]
		if prev, ok := origin[expanded]; ok && out.RootKinds[expanded] != value {
			return DocsConfig{}, fmt.Errorf("[docs].root_kinds: %s and %s name the same root with different kinds", quoteConfigValue(prev), quoteConfigValue(key))
		}
		if _, ok := origin[expanded]; !ok {
			origin[expanded] = key
		}
		out.RootKinds[expanded] = value
	}
	return out, nil
}

// Baked defaults for hearth's frozen OTLP transport. These are the values a
// hearth-on-Colima collector listens on out of the box; a user overrides them
// in [bench] only when running a non-default endpoint.
const (
	DefaultOTLPEndpoint = "http://localhost:16317"
	DefaultOTLPProtocol = "grpc"
)

// BenchConfig is the [bench] section: how forgectl discovers and wires the
// local bench (hearth telemetry stack, chronicle transcript retention). Repo
// paths fall back to environment variables and degrade to empty when unset; the
// OTLP transport carries baked defaults so a zero config still points at a
// standard hearth. Mirrors WorkflowConfig — this package owns only the on-disk
// schema, not the probing logic (that lives in internal/bench).
type BenchConfig struct {
	HearthDir    string `toml:"hearth_dir"`
	ChronicleDir string `toml:"chronicle_dir"`
	OTLPEndpoint string `toml:"otlp_endpoint"` // default http://localhost:16317
	OTLPProtocol string `toml:"otlp_protocol"` // default grpc
	Telemetry    bool   `toml:"telemetry"`
}

// ResolvedHearthDir resolves the hearth checkout: the configured value, else
// $HEARTH_DIR, else empty (the signal to degrade to not-configured). A leading
// ~/ is expanded. A ~ path whose home cannot be resolved also yields empty
// (fail closed); use ResolveHearthDir to learn why.
func (bc BenchConfig) ResolvedHearthDir() string {
	dir, _ := bc.ResolveHearthDir()
	return dir
}

// ResolveHearthDir is ResolvedHearthDir with the failure reason: a configured
// ~ path whose home directory cannot be resolved returns ("", err) rather than
// the literal ~/... path, which would resolve against the working directory.
func (bc BenchConfig) ResolveHearthDir() (string, error) {
	return resolveDir(bc.HearthDir, "HEARTH_DIR", os.UserHomeDir)
}

// ResolvedChronicleDir resolves the chronicle checkout: the configured value,
// else $CHRONICLE_DIR, else empty. A leading ~/ is expanded; an unresolvable
// home yields empty (fail closed), as for ResolvedHearthDir.
func (bc BenchConfig) ResolvedChronicleDir() string {
	dir, _ := bc.ResolveChronicleDir()
	return dir
}

// ResolveChronicleDir is ResolvedChronicleDir with the failure reason.
func (bc BenchConfig) ResolveChronicleDir() (string, error) {
	return resolveDir(bc.ChronicleDir, "CHRONICLE_DIR", os.UserHomeDir)
}

// ResolvedOTLPEndpoint returns the configured OTLP endpoint or the baked
// default when unset.
func (bc BenchConfig) ResolvedOTLPEndpoint() string {
	if bc.OTLPEndpoint != "" {
		return bc.OTLPEndpoint
	}
	return DefaultOTLPEndpoint
}

// ResolvedOTLPProtocol returns the configured OTLP protocol or the baked
// default when unset.
func (bc BenchConfig) ResolvedOTLPProtocol() string {
	if bc.OTLPProtocol != "" {
		return bc.OTLPProtocol
	}
	return DefaultOTLPProtocol
}

// resolveDir picks the configured value, falls back to an environment variable,
// and expands a leading ~/. An empty result with a nil error means
// "unconfigured" — callers degrade rather than error. A ~ path whose home
// lookup fails returns ("", err): the literal ~/... would resolve against the
// working directory. The home is looked up only for a ~ path.
func resolveDir(configured, envVar string, userHome func() (string, error)) (string, error) {
	dir := configured
	if dir == "" {
		dir = os.Getenv(envVar)
	}
	if dir == "" {
		return "", nil
	}
	if dir != "~" && !strings.HasPrefix(dir, "~/") {
		return dir, nil
	}
	home, err := userHome()
	if err != nil {
		return "", fmt.Errorf("resolve %s: home directory: %w", dir, err)
	}
	return expandTilde(dir, home), nil
}

// expandTilde expands a leading ~ or ~/ to the home directory. Mirrors the
// launcher's helper (internal/launch) — kept local so config stays a
// lower-level package with no launch import.
func expandTilde(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

// isZero reports whether no [launch.defaults] value was set. LaunchDefaults
// holds maps/slices, so it is not comparable with == — check each field.
func (d LaunchDefaults) isZero() bool {
	return d.Harness == "" && d.Model == "" && d.Provider == "" && d.Effort == "" && d.PermissionMode == "" &&
		d.AllowDanger == nil && d.ApprovalPolicy == "" && d.Sandbox == "" &&
		len(d.Env) == 0 && len(d.AddDir) == 0 && d.BinaryPath == "" &&
		d.CodexBinaryPath == "" && d.PiBinaryPath == "" && d.AgyBinaryPath == ""
}

// LoadPath reads the config file at the already-resolved path of a process
// attempt. A missing file is not an error: it yields defaults. It stays
// tolerant of a malformed file, logging a loud warning, recording the parse
// failure in DecodeError and returning whatever the decoder populated, so the
// [launch] profiles are not wiped; cli.Execute is what refuses to run most
// commands on it. It runs before SetupLogger, so the warning reaches the
// default stderr handler regardless of the configured log_level. Taking the
// path keeps migration callers from recomputing HOME/XDG after their
// authoritative boundary was captured.
func LoadPath(path string) Config {
	data, trust, err := readPathTrust(path)
	if os.IsNotExist(err) {
		return Config{}
	}
	cfg, decodeErr := DecodeStrict(data)
	cfg.Launch.setFileTrust(trust)
	cfg.fileTrust = trust
	if err == nil {
		err = decodeErr
	}
	if err != nil && !os.IsNotExist(err) {
		slog.Warn("Failed to decode config file; using built-in defaults for unreadable sections.",
			"path", termsafe.QuotePath(path), "error", termsafe.SafeLineMax(err.Error(), logErrMaxRunes))
		cfg.decodeDegraded = true
		switch {
		case isInvalidValueError(decodeErr):
			cfg.decodeErr = describeInvalidError(path, decodeErr)
		case decodeErr != nil:
			cfg.decodeErr = describeDecodeError(path, decodeErr)
		default:
			cfg.decodeErr = describeReadError(path, err)
		}
	}
	return cfg
}

// describeReadError words a config file that exists but cannot be read
// (forgectl#684): the file and a fixed reason, never the raw error text. A
// permission failure and a non-regular file (a directory, FIFO, socket or
// device, which ReadPath refuses to read) are named; anything else carries
// the operating system's own errno text. The underlying error stays on the
// chain for errors.Is.
func describeReadError(path string, err error) error {
	reason := "read failed"
	var errno syscall.Errno
	switch {
	case errors.Is(err, ErrConfigNonRegular):
		reason = "not a regular file"
	case errors.Is(err, fs.ErrPermission):
		reason = "permission denied"
	case errors.As(err, &errno):
		reason = errno.Error()
	}
	return termsafe.Categorical(fmt.Sprintf("config file %s cannot be read: %s", termsafe.QuotePath(path), reason), err)
}

// describeDecodeError words a config parse failure for the operator: the file
// and, when the decoder located the fault, its line and column (carried by
// tomlerr.Scrub's text). The underlying error stays on the chain.
func describeDecodeError(path string, err error) error {
	return fmt.Errorf("config file %s does not parse: %w", termsafe.QuotePath(path), tomlerr.Scrub(err))
}

// describeInvalidError words a config file that parses and holds a value the
// loader refuses. Calling that file one that "does not parse" would send the
// operator looking for a syntax error that is not there.
func describeInvalidError(path string, err error) error {
	return fmt.Errorf("config file %s is not valid: %w", termsafe.QuotePath(path), err)
}

// logErrMaxRunes caps an error text config logs (#934): internal/cli's
// textMaxRunes, room for a decode error naming a path and a key.
const logErrMaxRunes = 1280

// quoteConfigValue is how a validation error echoes a value from config.toml
// (forgectl#706): visibly quoted with control characters escaped, and capped
// at termsafe.ArgEchoMaxRunes so a pasted blob cannot flood the terminal or
// the log. It is echoed rather than made categorical because the file is the
// operator's own and the rejected value is the useful half of the diagnostic.
func quoteConfigValue(v string) string {
	return termsafe.QuoteArgMax(v, 0)
}

// DecodeStrict decodes an immutable config snapshot and retains table
// presence metadata. Migration uses it only after acquiring the writer lock.
// A parse error comes back scrubbed of the value text it quotes (#687).
func DecodeStrict(data []byte) (Config, error) {
	var cfg Config
	if len(data) == 0 {
		return cfg, nil
	}
	meta, err := toml.Decode(string(data), &cfg)
	cfg.launchSet = meta.IsDefined("launch")
	cfg.herdrOrganizeSet = meta.IsDefined("herdr", "organize")
	cfg.Surface.Identity.set = meta.IsDefined("surface", "identity")
	for _, k := range meta.Undecoded() {
		// A top-level on_update table is collected too, so Validate can point
		// at [[resume.on_update]] instead of the table being silently ignored.
		if len(k) > 0 && (k[0] == "resume" || k[0] == "on_update") {
			cfg.resumeUnknown = append(cfg.resumeUnknown, k.String())
		}
		// The decoder matches table names in any case, so this must too.
		if len(k) > 1 && strings.EqualFold(k[0], "schedule") {
			cfg.scheduleUnknown = append(cfg.scheduleUnknown, k.String())
		}
		if len(k) > 1 && k[0] == "launch" {
			cfg.launchUnknown = append(cfg.launchUnknown, k.String())
		}
		// A misspelled [surface.identity] key would leave a field at zero,
		// so Resolve refuses it rather than guess.
		if len(k) > 2 && k[0] == "surface" && k[1] == "identity" {
			cfg.Surface.Identity.unknown = append(cfg.Surface.Identity.unknown, k.String())
		}
	}
	if err != nil {
		return cfg, tomlerr.Scrub(err)
	}
	// log_level is checked here, at decode: a value the logger does not know
	// would otherwise turn logging off, which is what "off" does, and nothing
	// would say so. It is dropped with the error, so a caller that goes on
	// with this Config has logging off — what the value did before it was
	// checked, and nothing louder.
	//
	// Every refused value is dropped before the first error is returned, so
	// a file with two refused values carries neither into the Config.
	var invalid error
	if err := validateLogLevel(cfg.LogLevel); err != nil {
		cfg.LogLevel = ""
		invalid = err
	}
	// [surface.profiles] names the Claude config directory a worker runs
	// under, so a bad entry is refused at load like log_level, and the
	// whole table is dropped: a worker asking for any profile then fails as
	// unknown rather than running under a guessed directory.
	if err := cfg.Surface.ValidateProfiles(); err != nil {
		cfg.Surface.Profiles = nil
		if invalid == nil {
			invalid = invalidValueError{message: err.Error()}
		}
	}
	// [surface.identity] decides which GitHub identity a worker acts as. A
	// bad value is refused at load and kept, so a worker launch resolves it
	// again and refuses instead of falling back to the operator.
	if err := cfg.Surface.Identity.Validate(); err != nil && invalid == nil {
		invalid = invalidValueError{message: err.Error()}
	}
	if _, err := cfg.GhCache.validate(); err != nil {
		cfg.GhCache = GhCacheConfig{}
		if invalid == nil {
			invalid = err
		}
	}
	return cfg, invalid
}

// Validate decodes the config file and checks the sections that carry semantic
// rules — see ValidatePath. A missing file is valid (built-in defaults). Used
// by `forgectl launch doctor` to surface a config that LoadPath tolerated with a
// warning, whether it was malformed or merely unlaunchable.
func Validate() error {
	path, err := ConfigPath()
	if err != nil {
		return err
	}
	return ValidatePath(path)
}

// ValidatePath strictly decodes the already-resolved config path, then asks
// each section that owns a semantic rule to check itself — [docs], [proxy],
// [herdr.organize], [surface.identity], [resume], [schedule], and [theme]. log_level and
// [github_cache] are checked by the decode itself. A missing file remains valid and selects built-in defaults.
//
// The semantic half is the point for `launch doctor`: a config can decode
// cleanly and still be one every launch path refuses, and a doctor that only
// parsed would report it healthy.
func ValidatePath(path string) error {
	data, err := ReadPath(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return describeReadError(path, err)
	}
	cfg, err := DecodeStrict(data)
	if err != nil {
		return err
	}
	if err := cfg.Docs.Validate(); err != nil {
		return err
	}
	if err := cfg.Proxy.Validate(); err != nil {
		return err
	}
	if err := cfg.Herdr.Organize.Validate(); err != nil {
		return err
	}
	if err := cfg.Surface.Identity.Validate(); err != nil {
		return err
	}
	if err := cfg.Resume.Validate(cfg.resumeUnknown); err != nil {
		return err
	}
	if err := cfg.Schedule.Validate(cfg.scheduleUnknown); err != nil {
		return err
	}
	return cfg.Theme.Validate()
}

// SetupLogger configures the global slog default from cfg and returns a Closer
// that flushes/closes any opened log file. Logging setup is best-effort: if a
// log file cannot be created, the logger falls back to stderr. The returned
// Closer is always non-nil.
func SetupLogger(cfg Config) io.Closer {
	level, ok := parseLevel(cfg.LogLevel)
	if !ok {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
		return nopCloser{}
	}
	w, closer := openLogWriter(cfg.LogFile)
	slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})))
	return closer
}

// ResolvedLogPath returns the effective log file path for the given log_file
// config value — useful for display. Empty means auto (today's dated file),
// "-" means stderr, anything else is returned as-is.
func ResolvedLogPath(logFile string) string {
	switch logFile {
	case "-":
		return "stderr"
	case "":
		path, err := autoLogPath()
		if err != nil {
			return "(unavailable)"
		}
		return path
	default:
		return logFile
	}
}

// logLevelKey is the dotted key of LogLevel, as Report names a key.
const logLevelKey = "log_level"

// validateLogLevel refuses a log_level the logger would not act on. It accepts
// exactly what SetupLogger has always acted on — the names parseLevel knows —
// and the ways of saying off: absent, empty, blank, or "off". Case and
// surrounding space are ignored, as they are by parseLevel.
func validateLogLevel(s string) error {
	if _, ok := parseLevel(s); ok {
		return nil
	}
	if level := strings.ToLower(strings.TrimSpace(s)); level == "" || level == "off" {
		return nil
	}
	return invalidValueError{message: fmt.Sprintf(
		"log_level = %s: must be one of off, debug, info, warn, warning, or error; leave it out for off",
		quoteConfigValue(s))}
}

// parseLevel maps a level name to slog.Level. Returns (level, true) for known
// names; (0, false) for "off". Any other value is refused at decode
// (validateLogLevel), so it does not reach here from a loaded config.
func parseLevel(s string) (slog.Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, true
	case "info":
		return slog.LevelInfo, true
	case "warn", "warning":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	default:
		return 0, false
	}
}

// openLogWriter resolves cfg.LogFile to an (io.Writer, io.Closer) pair.
//   - ""  → auto: daily-rotated forgectl-YYYY-MM-DD.log in the config dir
//   - "-" → os.Stderr (not closed)
//   - anything else → the literal path (no rotation)
//
// Falls back to (os.Stderr, nopCloser{}) on any setup error.
func openLogWriter(logFile string) (io.Writer, io.Closer) {
	if logFile == "-" {
		return os.Stderr, nopCloser{}
	}

	var path string
	if logFile == "" {
		p, err := autoLogPath()
		if err != nil {
			return os.Stderr, nopCloser{}
		}
		path = p
	} else {
		path = logFile
	}

	f, err := OpenAppendFile(path)
	if err != nil {
		return os.Stderr, nopCloser{}
	}

	// Prune old daily log files (auto mode only; best-effort, non-fatal).
	if logFile == "" {
		pruneOldLogs(filepath.Dir(path))
	}

	return f, f
}

// OpenAppendFile ensures path's directory exists (MkdirAll 0700) and opens
// path itself for append (O_CREATE|O_APPEND|O_WRONLY, 0600) — the shared
// mkdir+open trio behind every forgectl log-file writer. Exported so a
// module's own log-file plumbing (e.g. `forgectl update`'s per-run
// transcript log) can reuse it instead of re-deriving the same two calls;
// unlike openLogWriter, it returns the error rather than silently degrading,
// since callers differ on what "silently degrading" should look like (a
// bare fallback to stderr here, a warned fallback there).
func OpenAppendFile(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create log directory %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file %s: %w", termsafe.QuotePath(path), termsafe.Error(err))
	}
	return f, nil
}

// configDir returns the OS config base directory for forgectl
// (os.UserConfigDir()/forgectl). Shared by ConfigPath and autoLogPath.
func configDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "forgectl"), nil
}

// autoLogPath returns today's log file path inside the config dir. No side effects.
func autoLogPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	name := "forgectl-" + time.Now().Format("2006-01-02") + ".log"
	return filepath.Join(dir, name), nil
}

// pruneOldLogs deletes forgectl-YYYY-MM-DD.log files in dir that are older
// than logKeepDays days. Errors are silently ignored — log pruning is never
// fatal.
func pruneOldLogs(dir string) {
	pruneLogsMatching(dir, "forgectl-", ".log", "2006-01-02")
}

// PruneUpdateLogs deletes update-YYYYMMDD-HHMMSS.log files in dir that are
// older than logKeepDays days — `forgectl update`'s equivalent of
// pruneOldLogs above, since its transcript logs use their own timestamped
// naming (one file per run, not one per day) rather than the daily-rotated
// scheme. Exported (unlike pruneOldLogs) because the update-logs directory
// is opened from internal/cli, not this package; errors are silently
// ignored — log pruning is never fatal. Safe to call regardless of whether
// dir is the default (UpdateLogDir()) or a user override ([update] log_dir):
// it only ever touches files matching this exact pattern, never anything
// else that might share the directory.
func PruneUpdateLogs(dir string) {
	pruneLogsMatching(dir, "update-", ".log", "20060102-150405")
}

// pruneLogsMatching deletes files in dir named prefix+<timestamp>+suffix
// whose embedded timestamp (parsed per layout) is older than logKeepDays —
// the shared body behind pruneOldLogs (daily forgectl-*.log) and
// PruneUpdateLogs (per-run update-*.log), which differ only in naming
// scheme. Errors are silently ignored — log pruning is never fatal.
func pruneLogsMatching(dir, prefix, suffix, layout string) {
	cutoff := time.Now().AddDate(0, 0, -logKeepDays)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		dateStr := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
		t, err := time.Parse(layout, dateStr)
		if err != nil {
			continue
		}
		if t.Before(cutoff) {
			os.Remove(filepath.Join(dir, name)) //nolint:errcheck
		}
	}
}

// ConfigPath returns the expected config file path.
func ConfigPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.toml"), nil
}

// WorkflowsDir returns the user workflow directory `workflow run <name>`
// checks before the embedded built-ins: <os.UserConfigDir()>/forgectl/workflows
// (macOS: ~/Library/Application Support/forgectl/workflows; Linux:
// ~/.config/forgectl/workflows). It derives from the same configDir() base as
// every other forgectl path, so the two never drift.
func WorkflowsDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "workflows"), nil
}

// LensesDir returns the directory `desk show --lens NAME` reads NAME.toml
// from: <os.UserConfigDir()>/forgectl/lenses (macOS: ~/Library/Application
// Support/forgectl/lenses; Linux: ~/.config/forgectl/lenses). A lens teaches
// forgectl to read one app's log as a run (ADR-0014).
func LensesDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lenses"), nil
}

// WorkflowStateDir returns the directory holding per-workflow run-state
// sidecars that back `workflow run --resume` and `workflow status`:
// <os.UserConfigDir()>/forgectl/workflows/.state (macOS: ~/Library/Application
// Support/forgectl/workflows/.state; Linux: ~/.config/forgectl/workflows/.state).
// It nests under WorkflowsDir so a user's workflow files and the run state that
// tracks them share one base, and the leading dot keeps it out of the way of
// the *.workflow.toml files the loader globs beside it.
func WorkflowStateDir() (string, error) {
	dir, err := WorkflowsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".state"), nil
}

// TrustStorePath returns the on-disk path for the workflow-blessing trust
// store: <os.UserConfigDir()>/forgectl/trust.toml (macOS: ~/Library/Application
// Support/forgectl/trust.toml; Linux: ~/.config/forgectl/trust.toml). It derives
// from the same configDir() base as ConfigPath/NetCachePath, so all of them
// never drift. The store lists enrolled machine keys and is itself a blessed
// file — its .blessing sidecar sits alongside it (internal/bless).
func TrustStorePath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "trust.toml"), nil
}

// NetCachePath returns the on-disk path for the internal/net reachability
// cache: <os.UserConfigDir()>/forgectl/net-cache.json (macOS: ~/Library/
// Application Support/forgectl/net-cache.json; Linux: ~/.config/forgectl/
// net-cache.json). It derives from the same configDir() base as ConfigPath
// and WorkflowsDir, so all three never drift.
func NetCachePath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "net-cache.json"), nil
}

// UpdateLogDir returns the default directory for `forgectl update`'s
// timestamped transcript logs: <os.UserConfigDir()>/forgectl/update-logs
// (macOS: ~/Library/Application Support/forgectl/update-logs; Linux:
// ~/.config/forgectl/update-logs). It derives from the same configDir()
// base as every other forgectl path, so it never drifts from them. [update]
// log_dir overrides this; callers should prefer that when set.
func UpdateLogDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "update-logs"), nil
}

// DockerLastTagPath returns the on-disk path for the `forgectl docker`
// last-built-tag cache: <os.UserConfigDir()>/forgectl/docker-lasttag (macOS:
// ~/Library/Application Support/forgectl/docker-lasttag; Linux:
// ~/.config/forgectl/docker-lasttag). It derives from the same configDir()
// base as ConfigPath/NetCachePath, so all three never drift. `run`/`shell`
// read this to reuse the tag `build` most recently produced when --tag is
// omitted.
func DockerLastTagPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "docker-lasttag"), nil
}

// PrReviewedPath returns the on-disk path for the `forgectl pr` reviewed-state
// store: <os.UserConfigDir()>/forgectl/pr-reviewed.json (macOS: ~/Library/
// Application Support/forgectl/pr-reviewed.json; Linux: ~/.config/forgectl/
// pr-reviewed.json). It derives from the same configDir() base as every other
// forgectl path, so they never drift. The store maps a PR's "owner/repo#N"
// breadcrumb form to the timestamp it was last marked reviewed (internal/pr).
func PrReviewedPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pr-reviewed.json"), nil
}

// ReviewReviewedPath returns the on-disk path for the `forgectl review`
// reviewed-state store: <os.UserConfigDir()>/forgectl/review-reviewed.json.
// Deliberately separate from PrReviewedPath's store — review keys are
// host-qualified ("github.com/owner/repo#N") and span issues, so sharing the
// pr file would mix two key dialects in one map. Same configDir() base as
// every other forgectl path, so they never drift.
func ReviewReviewedPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "review-reviewed.json"), nil
}

// PrSessionsDir returns the forgectl-owned directory that holds `forgectl pr`
// session breadcrumbs: <os.UserConfigDir()>/forgectl/pr-sessions (macOS:
// ~/Library/Application Support/forgectl/pr-sessions; Linux:
// ~/.config/forgectl/pr-sessions). It derives from the same configDir() base
// as ConfigPath/WorkflowsDir/NetCachePath, so all four never drift. The
// breadcrumb location check (internal/pr) enforces that a breadcrumb path
// resolves to inside this dir before any `git -C <workspace>` can run.
func PrSessionsDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pr-sessions"), nil
}

// DocsServerPath returns the LEGACY single-file discovery record:
// <os.UserConfigDir()>/forgectl/docs-server.json (macOS: ~/Library/Application
// Support/forgectl/docs-server.json; Linux: ~/.config/forgectl/
// docs-server.json). It derives from the same configDir() base as every other
// forgectl path, so none of them drift.
//
// This path is now READ-ONLY. Current servers neither write nor remove it; they
// publish one immutable record per generation under DocsServersDir instead,
// because a single shared pathname cannot be owned — two overlapping servers
// both wrote this file, and whichever stopped first deleted the other's
// discoverability (forgectl#277).
//
// It remains here so a new client can still find a server started by an older
// binary, and so rolling back to an older binary leaves that binary's record
// intact. Nothing in forgectl deletes or rewrites it.
//
// The record exists at all because `docs open` STEERS an already-running reader
// rather than launching one, and the bound address is not knowable in advance —
// the default bind uses port 0, so the OS assigns it.
func DocsServerPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "docs-server.json"), nil
}

// PrFindingsDir returns the forgectl-owned directory that holds `forgectl pr`
// local-review findings: <os.UserConfigDir()>/forgectl/pr-findings (macOS:
// ~/Library/Application Support/forgectl/pr-findings; Linux:
// ~/.config/forgectl/pr-findings). It derives from the same configDir() base
// as ConfigPath/WorkflowsDir/PrSessionsDir, so all of them never drift.
// Findings are the deliverable of a local clean-room review and must outlive
// the disposable workspace, so they live here rather than under the OS temp
// root.
func PrFindingsDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pr-findings"), nil
}

// ResumeStoreDir returns the forgectl-owned directory that holds `forgectl
// resume` session snapshots: <os.UserConfigDir()>/forgectl/resume-sessions
// (macOS: ~/Library/Application Support/forgectl/resume-sessions; Linux:
// ~/.config/forgectl/resume-sessions). It derives from the same configDir()
// base as ConfigPath/PrSessionsDir/NetCachePath, so none of them drift.
//
// One JSON file per Claude Code session id. The store exists because two
// things a session owns do NOT survive its exit: the /rename name, and the
// task bodies under ~/.claude/tasks — Claude Code deletes those. It also
// carries the session-id → task-directory association, which nothing on disk
// records durably (internal/resume).
func ResumeStoreDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "resume-sessions"), nil
}

// LegacyLaunchPath returns the legacy claunch config location, honoring
// $XDG_CONFIG_HOME. Retained so `forgectl launch` keeps reading an existing
// ~/.config/claunch/claunch.conf until the user migrates the profiles into the
// [launch] section of config.toml (via `forgectl launch init`).
func LegacyLaunchPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "claunch", "claunch.conf"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "claunch", "claunch.conf"), nil
}

// ErrNoLegacyLaunch signals that no legacy claunch.conf exists at the resolved
// path — the expected "nothing to import / nothing to shadow" outcome, distinct
// from a path-resolution or decode failure (which callers surface as real
// errors). Test for it with errors.Is.
var (
	ErrNoLegacyLaunch   = errors.New("no legacy claunch.conf found")
	ErrConfigNonRegular = errors.New("config path does not resolve to a regular file")
)

// LoadLegacyLaunch reads a legacy claunch.conf into a LaunchConfig — the same
// TOML shape as [launch] ([defaults] + [[project]]) — and returns the resolved
// legacy path alongside, so callers can report it without recomputing it via
// LegacyLaunchPath(). The error distinguishes the three outcomes callers care
// about: nil on success; ErrNoLegacyLaunch (wrapped with the path) when the file
// is simply absent; and a wrapped path-resolution or decode error otherwise.
// Its one caller, resolveLaunchConfig (cli/launch.go), is lenient: an absent
// file is silent, and any other error is logged as a warning before it falls
// through to config.toml.
func LoadLegacyLaunch() (LaunchConfig, string, error) {
	path, err := LegacyLaunchPath()
	if err != nil {
		return LaunchConfig{}, "", fmt.Errorf("resolve legacy claunch path: %w", err)
	}
	var lc LaunchConfig
	if _, err := toml.DecodeFile(path, &lc); err != nil {
		if os.IsNotExist(err) {
			return LaunchConfig{}, path, fmt.Errorf("%w at %s", ErrNoLegacyLaunch, termsafe.QuotePath(path))
		}
		// A file that exists but cannot be read (EISDIR, EACCES, ELOOP) is an
		// *os.PathError, which Scrub passes through with its path raw;
		// termsafe.Error rebuilds it with the path quoted (#761).
		cause := tomlerr.Scrub(err)
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			cause = termsafe.Error(err)
		}
		return LaunchConfig{}, path, fmt.Errorf("read legacy claunch.conf at %s: %w", termsafe.QuotePath(path), cause)
	}
	return untrustedLegacy(stripLegacyUsageOptIn(lc)), path, nil
}

// MergeLegacyIntoLaunch performs the additive-only merge behind the
// shadow-scenario auto-migration (#114): legacy claunch.conf fields are
// folded into cfg.Launch only where the corresponding config.toml field is
// still zero-valued, and legacy [[project]] entries are appended only for
// match paths not already present in [[launch.project]]. It never overwrites
// or duplicates anything already set in [launch] — added counts how many
// defaults fields and project entries actually came from legacy, so a caller
// can tell "nothing new" (0, the legacy file is fully superseded) from a real
// merge.
func MergeLegacyIntoLaunch(cfg Config, legacy LaunchConfig) (merged LaunchConfig, added int) {
	merged = cfg.Launch
	d := &merged.Defaults
	l := legacy.Defaults

	fillString := func(dst *string, src string) {
		if *dst == "" && src != "" {
			*dst = src
			added++
		}
	}
	fillString(&d.Harness, l.Harness)
	fillString(&d.Model, l.Model)
	fillString(&d.Provider, l.Provider)
	fillString(&d.Effort, l.Effort)
	fillString(&d.PermissionMode, l.PermissionMode)
	fillString(&d.ApprovalPolicy, l.ApprovalPolicy)
	fillString(&d.Sandbox, l.Sandbox)
	// A binary path filled from legacy carries the legacy refusal; one the
	// config file already set keeps that file's own verdict.
	fillBinary := func(dst *string, src string, trust *error) {
		if *dst == "" && src != "" {
			*trust = ErrLegacyBinaryPath
		}
		fillString(dst, src)
	}
	fillBinary(&d.BinaryPath, l.BinaryPath, &d.binaryTrust.claude)
	fillBinary(&d.CodexBinaryPath, l.CodexBinaryPath, &d.binaryTrust.codex)
	fillBinary(&d.PiBinaryPath, l.PiBinaryPath, &d.binaryTrust.pi)
	fillBinary(&d.AgyBinaryPath, l.AgyBinaryPath, &d.binaryTrust.agy)

	if d.AllowDanger == nil && l.AllowDanger != nil {
		v := *l.AllowDanger
		d.AllowDanger = &v
		added++
	}
	if len(d.Env) == 0 && len(l.Env) > 0 {
		d.Env = l.Env
		added++
	}
	if len(d.AddDir) == 0 && len(l.AddDir) > 0 {
		d.AddDir = l.AddDir
		added++
	}

	existing := make(map[string]bool, len(merged.Projects))
	for _, p := range merged.Projects {
		existing[p.Match] = true
	}
	for _, p := range legacy.Projects {
		if existing[p.Match] {
			continue
		}
		merged.Projects = append(merged.Projects, p)
		existing[p.Match] = true
		added++
	}

	return merged, added
}

// nopCloser is an io.Closer that does nothing — stdlib io.NopCloser wraps
// io.Reader, not a generic Closer, so we keep this small private type.
type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// HasURLScheme reports whether value begins with a URL scheme followed by a
// slash (`http:/`, `socks5://`). It is how a caller that must not read every
// value as a URL (no_proxy may hold an '@') picks out the ones that are.
func HasURLScheme(value string) bool {
	_, rest, ok := cutScheme(value)
	return ok && strings.HasPrefix(rest, "/")
}

// authorityHasAt reports an '@' in the authority of value, read the lenient
// way curl and Node read it: drop a leading scheme, then every slash after
// it, and look for '@' before the first '/', '?' or '#'. A value with no
// scheme is all authority up to its first '/'.
func authorityHasAt(value string) bool {
	rest := value
	if _, afterScheme, ok := cutScheme(value); ok && strings.HasPrefix(afterScheme, "/") {
		rest = strings.TrimLeft(afterScheme, "/")
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return strings.Contains(rest, "@")
}

// cutScheme splits a leading RFC 3986 scheme (`ALPHA *( ALPHA / DIGIT / "+" /
// "-" / "." ) ":"`) off value. ok is false when value has none.
func cutScheme(value string) (scheme, rest string, ok bool) {
	for i, r := range value {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
		case i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.'):
		case i > 0 && r == ':':
			return value[:i], value[i+1:], true
		default:
			return "", value, false
		}
	}
	return "", value, false
}

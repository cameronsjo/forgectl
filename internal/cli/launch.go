package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/step"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// skipLegacyMigrateEnv disables the automatic claunch.conf migration
// (fallback + shadow scenarios below) and restores the original warn-only
// behavior (legacyShadowWarning). Not a CLI flag — an operator who wants to
// keep hand-managing the legacy file sets this once in their shell profile.
const skipLegacyMigrateEnv = "FORGECTL_SKIP_LEGACY_MIGRATE"

// launchStdoutIsTerminal reports whether forgectl's stdout, which the exec'd
// harness inherits, is a terminal.
var launchStdoutIsTerminal = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }

// launchAliases maps each canonical launch subcommand to its accepted
// aliases — migrated here from forgive.LaunchAliases at conversion. The `cl`
// shorthand for the group itself is a GroupAlias on the manifest (and a
// Cobra alias in newLaunchCmd's literal), not listed here. Separate var for
// the same initialization-cycle reason as yAliases.
var launchAliases = map[string][]string{
	"which": {"config"},
}

// launchModule declares the Claude Code launcher core module (ADR-0005):
// owns the [launch] config section. The pre-Cobra launchIntercept in
// execute.go stays host-owned and hardcoded — it is dispatch-pipeline
// plumbing, not module surface (ADR-0005 §Future work). The launch step
// stub's contribution arrives with the step-plane inversion.
var launchModule = module.Manifest{
	Name:         "launch",
	Tier:         module.TierCore,
	ConfigKey:    "launch",
	GroupAliases: []string{"cl"},
	SubAliases:   launchAliases,
	New:          newLaunchCmd,
	Steps: func(module.Deps) step.Registry {
		return launch.Steps()
	},
}

// ownLaunchVerbs are the canonical `forgectl launch <verb>` tokens handled by
// the Cobra launch subtree (styled help/usage) rather than passed through to
// claude; subcommand aliases are resolved via isOwnLaunchVerb.
// version/completion are intentionally absent — forgectl owns those at the root.
var ownLaunchVerbs = map[string]bool{
	"which": true, "edit": true, "init": true, "doctor": true, "migrate": true,
	"stats": true,
	"help":  true, "--help": true, "-h": true,
}

// isOwnLaunchVerb reports whether tok routes to the Cobra launch subtree — a
// canonical own-verb, or any subcommand alias registered in launchAliases
// (the single source of truth, so a new alias there is recognized here
// without a matching edit).
func isOwnLaunchVerb(tok string) bool {
	if ownLaunchVerbs[tok] {
		return true
	}
	for _, aliases := range launchAliases {
		for _, a := range aliases {
			if a == tok {
				return true
			}
		}
	}
	return false
}

// newLaunchCmd builds the `launch` parent command (alias `cl`). Own-verbs are
// attached as subcommands for styled help; the bare/builder/agents passthrough
// is intercepted in Execute before Cobra ever parses, so Cobra never rewrites
// `forgectl launch --model sonnet -p hi`: it reaches claude verbatim after the
// print posture's `--permission-mode`.
func newLaunchCmd(deps module.Deps) *cobra.Command {
	cfg := deps.Cfg
	boundary := deps.LegacyBoundary
	th := deps.Theme
	cmd := &cobra.Command{
		Use:         "launch [harness args…]",
		Annotations: map[string]string{rootHelpUseAnnotation: "launch [args…]"},
		Aliases:     []string{"cl"},
		Short:       "Per-project launcher for Claude Code, Codex CLI, Pi, or Antigravity CLI",
		Long: `launch resolves a per-project profile from your working directory,
then execs the configured harness with that posture — no prompts.

  forgectl launch                 drop straight into the resolved profile
  forgectl launch <args…>          apply the profile and pass args through
  forgectl launch agents …         Claude-only agent-management passthrough
  forgectl launch mcp …            subcommands run with no posture
  forgectl launch -p …             print mode: only the permission mode
  forgectl launch -- <args…>       skip launch's own verbs; "--" is dropped
  forgectl launch --here [args…]   stay in this directory (see below)
  forgectl launch --harness <name> override the resolved harness for this launch
  forgectl launch --yolo [args…]   elevate an interactive launch to full bypass
  forgectl launch --agy-skip-permissions [args…]  enable --dangerously-skip-permissions alongside --mode on interactive agy launches
  forgectl launch --role <name>    apply a [launch.roles.<name>] role profile
  forgectl launch --dry-run […]    print the resolved invocation without starting it
  forgectl launch --no-danger […]  turn allow_danger off for this launch only

Started in a subfolder of a git repository whose root has
.claude/settings.json or .claude/settings.local.json, and with no settings of
its own, a claude session runs at the repository root, because Claude Code
reads those settings only from the directory it starts in. The profile is still
the one for the directory you ran launch from. A launch that continues or
resumes a session (-c, --continue, -r, --resume, --from-pr, --teleport) never
moves, since Claude Code keeps sessions per directory. After a move, relative paths in arguments
and prompts resolve against the root; --here, as the first argument, keeps the
session (and those paths) where it was started.

--yolo elevates an interactive launch to full bypass (bypassPermissions on
claude/agy, danger-full-access + never on codex, unchanged on pi, or the
bypassPermissions entry of a declared harness). It fails closed under
--no-danger, FORGECTL_LAUNCH_NO_DANGER, allow_danger = false, workers, and
handoffs.

--agy-skip-permissions (or agy_skip_permissions = true in [launch.defaults] /
[[launch.project]]) replaces --sandbox with --dangerously-skip-permissions on
interactive terminal agy launches while preserving --mode (plan, accept-edits,
auto) for Shift+Tab mode cycling. Explicit agy_skip_permissions = false in
config.toml, allow_danger = false, --no-danger, FORGECTL_LAUNCH_NO_DANGER,
print mode, and non-terminal stdout all withhold it.

--no-danger, or FORGECTL_LAUNCH_NO_DANGER=1, drops
--allow-dangerously-skip-permissions whatever allow_danger says, and refuses a
launch that would still reach bypassPermissions (a bypassPermissions profile, or
a bypass flag in the arguments). An unreadable value of the variable counts as
on.

To resume or fork an earlier session, use "forgectl resume" — it discovers
sessions across repos, flags the live ones, and restores their tasks.

Run "forgectl launch which" to see the profile resolved for the current
directory. Profiles live in the [launch] section of config.toml — scaffold one
with "forgectl launch init". Another agent CLI can be declared there under
[launch.harnesses.<name>] and selected with harness = "<name>".`,
		// Bare `forgectl launch` is handled by the Execute intercept, so this
		// RunE only fires if Cobra reaches it directly; keep it correct.
		RunE: func(_ *cobra.Command, args []string) error {
			return launchExec(boundary, cfg, args)
		},
	}
	cmd.AddCommand(
		newLaunchWhichCmd(boundary, cfg, th),
		newLaunchEditCmd(),
		newLaunchInitCmd(boundary),
		newLaunchDoctorCmd(boundary, cfg, th),
		newLaunchMigrateCmd(boundary),
		newLaunchStatsCmd(),
	)
	applyAliases(cmd, launchAliases)
	return cmd
}

// runLaunch dispatches a `forgectl launch …` invocation. Own-verbs return
// handled=false and are left for the normal fang path (styled help); everything
// else (bare, builder, agents) execs claude directly.
func runLaunch(deps module.Deps, rest []string) (handled bool, err error) {
	if len(rest) > 0 && isOwnLaunchVerb(rest[0]) {
		return false, nil // own-verb → fang dispatches the launch subtree
	}
	return true, launchExec(deps.LegacyBoundary, deps.Cfg, rest)
}

// launchExec is the resolve → exec path. It prepares the effective launch
// config (migrating a legacy claunch.conf once, up front), hands the rest to
// launch.BuildInvocation, then does the three things a builder returning pure
// data cannot: banner the posture, record the usage event, and exec. On success
// it does not return (syscall.Exec replaces the process).
func launchExec(boundary *config.LegacyMigrationBoundary, cfg config.Config, args []string) error {
	// Read the opt-in from the config.toml snapshot taken at process start,
	// BEFORE the automatic legacy migration rewrites cfg.Launch below. The
	// legacy decode already strips usage_stats (config.stripLegacyUsageOptIn);
	// reading it here too means collection stays off even if a future
	// migration path forgets.
	usageEnabled := cfg.Launch.UsageStats

	// Verb dispatch has already happened (runLaunch), so a leading `--` has
	// done its job: it kept a prompt such as "doctor" or "which" from reaching
	// a forgectl verb. The harness never sees it. Everything below, usage
	// classification included, reads the consumed args.
	//
	// Leading forgectl-owned flags (--here, --harness, --yolo, --role, --dry-run,
	// --allow-guarded-plugin-disable, --no-danger) are consumed only before `--` or the
	// first non-forgectl token; anything after them is still the harness's.
	args, ownFlags, err := consumeLaunchFlags(args)
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitUsage)
	}
	args = launch.ConsumeLeadingSeparator(args)

	// Before the automatic legacy migration below, which renames claunch.conf
	// and rewrites config.toml: this refusal is a pure function of the config,
	// so it must not arrive after a launch has already written to disk. The
	// builder layers the set block UNDER the profile's env, so a profile value
	// wins over an injected default. Contents and rationale: injectedLaunchEnv.
	injected, unset, err := injectedLaunchEnv(cfg)
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitUsage)
	}

	// The flag or the environment variable turns allow_danger off for this
	// launch; neither can turn it on (CAM-2422).
	noDanger, noDangerWarn := noDangerFromEnv(os.LookupEnv)
	if noDangerWarn != "" {
		fmt.Fprintln(os.Stderr, "forgectl: "+noDangerWarn)
	}
	noDanger = noDanger || ownFlags.noDanger

	effLaunch, notice, effFrom, unknownWarn := autoMigrateOrWarnLegacyLaunch(boundary, cfg)
	if notice != "" {
		fmt.Fprintln(os.Stderr, "forgectl: "+safeText(notice))
	}
	if unknownWarn != "" {
		fmt.Fprintln(os.Stderr, "forgectl: "+unknownWarn)
	}
	cfg.Launch = effLaunch
	lc, _ := resolveLaunchConfig(boundary, cfg, effFrom)

	cwd, err := launchWorkingDirectory()
	if err != nil {
		return err
	}
	built, err := launch.BuildInvocation(launch.InvocationRequest{
		Config:      lc,
		CWD:         cwd,
		Args:        args,
		BaseEnv:     withoutClaudeInbox(os.Environ()),
		InjectedEnv: injected,
		UnsetEnv:    unset,
		Resolve:     launch.ResolverFor(lc),
		// The harness inherits this stdout through the exec, so whether it
		// is a terminal is what claude itself will see (forgectl#795).
		StdoutTerminal:           launchStdoutIsTerminal(),
		StayInCWD:                ownFlags.here,
		Harness:                  ownFlags.harness,
		Yolo:                     ownFlags.yolo,
		AgySkipPermissions:       ownFlags.agySkipPermissions,
		Role:                     ownFlags.role,
		AllowUnsafePluginDisable: ownFlags.allowGuardedPluginDisable,
		NoDanger:                 noDanger,
	})
	if err != nil {
		return err
	}
	profile := built.Profile

	for _, n := range built.Notes {
		fmt.Fprintln(os.Stderr, "forgectl: note: "+termsafe.SafeLineMax(n, 300))
	}

	if ownFlags.dryRun {
		return printLaunchDryRun(os.Stdout, built)
	}

	// The profile was resolved for cwd; a claude session may still run at the
	// repository root, where its .claude settings live (cadence-ecosystem#608).
	// The exec seam does the chdir, as the last step before the exec; "" keeps
	// the process where it is.
	runIn := ""
	if dir := built.Invocation.CWD; dir != cwd {
		runIn = dir
		fmt.Fprintln(os.Stderr, settingsRootNotice(cwd, dir))
	}

	// Banner the resolved posture to stderr — the builder path and the agents
	// scripting passthrough stay silent, which EmitBanner owns. This is the only
	// place --allow-dangerously-skip-permissions becomes visible before an
	// INTERACTIVE session starts (the scaffold ships allow_danger = true), and
	// the cheapest way to eyeball the resolved effort.
	launch.EmitBanner(os.Stderr, built)

	slog.Debug("Preparing to exec harness.", "harness", safeLabel(profile.Harness), "path", termsafe.QuotePath(built.Invocation.Binary.Path), "argc", len(built.Invocation.Args), "match", safeText(profile.Match))

	// One event, immediately before the exec that would replace this process.
	// Everything that can refuse the launch — profile validation, the Codex
	// agents refusal, binary resolution — has already returned above, so a
	// recorded row means forgectl really did attempt to hand off. It does not
	// mean the harness started: nothing after syscall.Exec is observable.
	sessionMode, posture := launchUsageClassification(args)
	recordUsageSilently(usageEnabled, newLaunchUsageEvent(profile.Harness, profile.Model, sessionMode, posture))
	return execHarness(runIn, built.Invocation.Binary.Path, built.Invocation.Args, built.Invocation.Env)
}

// hereFlag keeps a claude launch in the directory it was started from. See
// launch.SettingsRoot for where it would otherwise run.
const (
	hereFlag                      = "--here"
	harnessFlag                   = "--harness"
	yoloFlag                      = "--yolo"
	agySkipPermissionsFlag        = "--agy-skip-permissions"
	roleFlag                      = "--role"
	dryRunFlag                    = "--dry-run"
	allowGuardedPluginDisableFlag = "--allow-guarded-plugin-disable"
	noDangerFlag                  = "--no-danger"
)

// noDangerEnv is the environment form of --no-danger: set it to force
// allow_danger off for every `forgectl launch`, `forgectl resume` and
// `forgectl surface launch` that sees it.
const noDangerEnv = "FORGECTL_LAUNCH_NO_DANGER"

// noDangerFromEnv reads noDangerEnv. Unset or empty leaves the config in
// charge, and so does an explicit false (0, false, no, off). Anything else
// turns allow_danger off: a recognized true value, and also a value it cannot
// read, which also returns a warning. A typo in a switch whose only job is to
// remove a flag must not leave that flag in place, so an unreadable value
// fails closed.
func noDangerFromEnv(lookup func(string) (string, bool)) (on bool, warning string) {
	v, ok := lookup(noDangerEnv)
	if !ok {
		return false, ""
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return false, ""
	case "1", "true", "yes", "on":
		return true, ""
	case "0", "false", "no", "off":
		return false, ""
	default:
		return true, fmt.Sprintf("%s=%s is not a boolean; treating it as on (allow_danger off for this launch)",
			noDangerEnv, termsafe.QuoteArgMax(v, 40))
	}
}

type launchOwnFlags struct {
	here                      bool
	harness                   string
	yolo                      bool
	agySkipPermissions        bool
	role                      string
	dryRun                    bool
	allowGuardedPluginDisable bool
	noDanger                  bool
}

// consumeLaunchFlags consumes leading forgectl-owned flags (--here, --harness,
// --yolo, --role, --dry-run, --allow-guarded-plugin-disable, --no-danger) in
// any order before `--` or the first non-forgectl token. Everything from that
// point onward belongs to the harness untouched.
func consumeLaunchFlags(args []string) ([]string, launchOwnFlags, error) {
	var f launchOwnFlags
	for len(args) > 0 {
		tok := args[0]
		switch {
		case tok == hereFlag:
			f.here = true
			args = args[1:]
		case tok == yoloFlag:
			f.yolo = true
			args = args[1:]
		case tok == agySkipPermissionsFlag:
			f.agySkipPermissions = true
			args = args[1:]
		case tok == dryRunFlag:
			f.dryRun = true
			args = args[1:]
		case tok == allowGuardedPluginDisableFlag:
			f.allowGuardedPluginDisable = true
			args = args[1:]
		case tok == noDangerFlag:
			f.noDanger = true
			args = args[1:]
		case tok == harnessFlag:
			if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
				return nil, launchOwnFlags{}, errors.New("--harness requires a harness name")
			}
			f.harness = args[1]
			args = args[2:]
		case strings.HasPrefix(tok, harnessFlag+"="):
			val := strings.TrimPrefix(tok, harnessFlag+"=")
			if strings.TrimSpace(val) == "" {
				return nil, launchOwnFlags{}, errors.New("--harness requires a harness name")
			}
			f.harness = val
			args = args[1:]
		case tok == roleFlag:
			if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
				return nil, launchOwnFlags{}, errors.New("--role requires a role name")
			}
			f.role = args[1]
			args = args[2:]
		case strings.HasPrefix(tok, roleFlag+"="):
			val := strings.TrimPrefix(tok, roleFlag+"=")
			if strings.TrimSpace(val) == "" {
				return nil, launchOwnFlags{}, errors.New("--role requires a role name")
			}
			f.role = val
			args = args[1:]
		default:
			return args, f, nil
		}
	}
	return args, f, nil
}

// consumeHereFlag drops a leading --here from args and reports whether it was
// there. Only the first token counts: launch passes everything else through to
// the harness, so a --here anywhere later belongs to the harness, and
// `forgectl launch -- --here` is how to hand it one.
func consumeHereFlag(args []string) ([]string, bool) {
	if len(args) > 0 && args[0] == hereFlag {
		return args[1:], true
	}
	return args, false
}

// printLaunchDryRun prints the resolved invocation for `forgectl launch --dry-run`
// without executing the harness.
func printLaunchDryRun(w io.Writer, b launch.BuiltInvocation) error {
	sw := &stickyWriter{w: w}
	sw.printf("dry_run=true\nharness=%s\ncwd=%s\nbinary=%s\n",
		safeText(b.Invocation.Harness),
		safeColumnPath(b.Invocation.CWD),
		safeColumnPath(b.Invocation.Binary.Path),
	)
	if b.Role != nil {
		sw.printf("role=%s\n", safeText(b.Role.Name))
		if b.Role.Posture != "" {
			sw.printf("posture=%s\n", safeText(b.Role.Posture))
		}
		if b.Role.CharterFile != "" {
			sw.printf("charter_file=%s\n", safeColumnPath(b.Role.CharterFile))
		}
	}
	if roleVal := envValue(b.Invocation.Env, launch.RoleEnv); roleVal != "" {
		sw.printf("env=%s=%s\n", launch.RoleEnv, safeText(roleVal))
	}
	if postureVal := envValue(b.Invocation.Env, launch.PostureEnv); postureVal != "" {
		sw.printf("env=%s=%s\n", launch.PostureEnv, safeText(postureVal))
	}
	cmdParts := make([]string, 0, len(b.Invocation.Args)+1)
	cmdParts = append(cmdParts, b.Invocation.Binary.Path)
	cmdParts = append(cmdParts, b.Invocation.Args...)
	sw.printf("argv=%s\n", termsafe.SafeLineMax(strings.Join(cmdParts, " "), 4096))
	return sw.err
}

// settingsRootNotice is the one stderr line a launch prints when it starts a
// claude session at the repository root rather than in the subfolder it was
// run from. A move nobody mentioned would be the same silent surprise as the
// settings it exists to apply.
func settingsRootNotice(from, to string) string {
	return "forgectl: starting claude in " + termsafe.QuotePath(to) +
		", the repository root, so its .claude settings apply (from " +
		termsafe.QuotePath(from) + "; pass " + hereFlag + " to stay)"
}

// legacyShadowWarning reports the one-line #114 fallback-cliff warning when
// config.toml declares a live [launch] section AND a legacy claunch.conf is
// still present on disk. resolveLaunchConfig returns config.toml's [launch]
// wholesale the instant it's non-zero — even a bare [launch.defaults]
// binary_path — so any [[project]] profiles left in the legacy file are
// silently orphaned: no error, no stderr, exit 0. This is presence-not-parse:
// the warning fires on the legacy file merely existing (its own os.Stat),
// regardless of whether it would even parse, because either way it's being
// ignored.
// Returns "" when there's nothing to warn about.
//
// The remedy MUST point at `forgectl launch edit`, not `launch init`: init's
// own RunE refuses with "config already has a [launch] section" (see
// launch_init.go) whenever cfg.Launch is non-zero — which is exactly the only
// state this warning ever fires in. Pointing at init here would be a
// guaranteed dead end.
func legacyShadowWarning(boundary *config.LegacyMigrationBoundary, cfg config.Config) string {
	if !cfg.HasLaunchSection() {
		return "" // legacy honored, nothing shadowed
	}
	if boundary == nil || boundary.Status == config.BoundaryNoSource {
		return ""
	}
	return "legacy claunch config at " + termsafe.QuotePath(boundary.LegacyPath) + " is present but ignored — config.toml's " +
		"[launch] section takes precedence; migrate its profiles into [launch] and remove it " +
		"(edit it with `forgectl launch edit`)"
}

// resolveLaunchConfig returns the [launch] section from config.toml plus a
// human source label. When that section is absent it falls back to a legacy
// ~/.config/claunch/claunch.conf (zero-migration grace); when neither exists it
// returns the empty config and points at where `forgectl launch init` writes.
func resolveLaunchConfig(boundary *config.LegacyMigrationBoundary, cfg config.Config, effectiveFrom string) (config.LaunchConfig, string) {
	lc, src := resolveLaunchConfigSource(boundary, cfg, effectiveFrom)
	return lc, src.label()
}

// launchConfigSource is where the [launch] profile came from: the file's path,
// and a note when it is not simply that file's [launch] section ("legacy",
// "missing — built-in defaults", ...). launch which --json reports the two
// apart, so the path is usable as a path (forgectl#1095).
type launchConfigSource struct {
	Path string
	Note string
}

// launchNoteLegacy is the note for a profile read from a legacy claunch.conf.
const launchNoteLegacy = "legacy"

// label is the human source label: the path, then the note in parentheses.
func (s launchConfigSource) label() string {
	if s.Note == "" {
		return s.Path
	}
	return s.Path + " (" + s.Note + ")"
}

// resolveLaunchConfigSource is resolveLaunchConfig with the source split into
// its path and note.
func resolveLaunchConfigSource(boundary *config.LegacyMigrationBoundary, cfg config.Config, effectiveFrom string) (config.LaunchConfig, launchConfigSource) {
	// A declined, skipped, or failed migration hands back a profile read from
	// the legacy file. The caller has already assigned it into cfg.Launch, so
	// HasLaunchSection below cannot tell it from a real [launch] section —
	// crediting config.toml for it, and naming a path that need not even
	// exist. The provenance settles it (#418 review).
	if effectiveFrom != "" {
		return cfg.Launch, launchConfigSource{effectiveFrom, launchNoteLegacy}
	}
	path := ""
	if boundary != nil {
		path = boundary.ConfigPath
	} else {
		path, _ = config.ConfigPath()
	}
	if cfg.HasLaunchSection() {
		return cfg.Launch, launchConfigSource{Path: path}
	}
	var legacy config.LaunchConfig
	var err error
	legacyPath := ""
	if boundary != nil {
		legacyPath = boundary.LegacyPath
		legacy, err = boundary.LoadReadOnlyLegacy()
	} else {
		legacy, legacyPath, err = config.LoadLegacyLaunch()
	}
	switch {
	case err == nil:
		slog.Debug("Using legacy claunch config (no [launch] section in config.toml).", "path", termsafe.QuotePath(legacyPath))
		return legacy, launchConfigSource{legacyPath, launchNoteLegacy}
	case !errors.Is(err, config.ErrNoLegacyLaunch):
		// A malformed or unreadable legacy file shouldn't block normal launch —
		// warn and fall through to config.toml (an absent file is silent).
		slog.Warn("Ignoring unreadable legacy claunch config.", "path", termsafe.QuotePath(legacyPath), "error", safeText(err.Error()))
	}
	switch _, err := os.Stat(path); {
	case err == nil:
		// config.toml exists but declares no [launch] section (and there is no
		// legacy claunch.conf). Distinguish this from a truly absent file so the
		// label doesn't send the reader chasing a phantom missing-file problem (#57).
		return cfg.Launch, launchConfigSource{path, "no [launch] section — built-in defaults"}
	case os.IsNotExist(err):
		return cfg.Launch, launchConfigSource{path, "missing — built-in defaults"}
	default:
		// A permission failure (or other stat error) is not the same as an
		// absent file — surface it distinctly rather than let it masquerade
		// as "missing" and send the reader chasing the wrong fix.
		return cfg.Launch, launchConfigSource{path, "unreadable: " + err.Error() + " — built-in defaults"}
	}
}

// autoMigrateOrWarnLegacyLaunch is the entry point every launch surface
// (bare exec, which, doctor) calls before resolving a profile. When a legacy
// claunch.conf is present it migrates it automatically instead of just
// warning about it:
//
//   - fallback scenario (cfg.Launch.IsZero()): import the legacy file
//     wholesale into a fresh [launch] section (the same logic `launch
//     migrate` runs on demand) — see migrateLocked's non-shadow branch,
//     which renders via renderImportedLaunch.
//   - shadow scenario (cfg.Launch non-zero, #114's "present but ignored"
//     warning): additively merge the legacy file into [launch] — see
//     migrateLocked's shadow branch, which merges via
//     config.MergeLegacyIntoLaunch and renders via renderReplacedLaunch.
//     This can never clobber or duplicate anything already set, so it's
//     always safe to run without asking.
//
// In both of those the legacy file is renamed to claunch.conf.bak (never
// deleted) so the warning stops recurring once there's nothing left to
// migrate. There is a third outcome: when the legacy file carries keys
// LaunchConfig has no field for, migration is refused outright (#417) — the
// source is left in place, nothing is rendered or backed up, and this
// degrades to the warn arm rather than failing the launch.
// FORGECTL_SKIP_LEGACY_MIGRATE=1 disables all of this and restores the
// original warn-only behavior (legacyShadowWarning).
//
// Returns four values: the effective LaunchConfig for this invocation —
// cfg.Launch, rewritten in place when a migration just ran, so callers don't
// need to re-read config.toml — a message to print, or "" when there's
// nothing to report, and the legacy path when that profile was read from the
// legacy file rather than config.toml ("" when it came from config.toml).
// Callers pass that third value to resolveLaunchConfig, which cannot
// otherwise tell a legacy-sourced profile from a real [launch] section and
// would credit config.toml for it (#418). The fourth is the unknown-key warning
// to print, or "": callers use it rather than cfg.LaunchUnknownKeysWarning,
// because the merge may have just removed those keys from config.toml (#1743).
func autoMigrateOrWarnLegacyLaunch(boundary *config.LegacyMigrationBoundary, cfg config.Config) (config.LaunchConfig, string, string, string) {
	return autoMigrateOrWarnLegacyLaunchWithOps(boundary, cfg, nativeMigrationTxnOps())
}

// autoMigrateOrWarnLegacyLaunchWithOps is autoMigrateOrWarnLegacyLaunch with
// the transaction's filesystem operations injected, so a test can stage a
// race (a peer retiring the source while this process waits for the lock)
// and still assert what the launch receives after the verdict funnel below.
func autoMigrateOrWarnLegacyLaunchWithOps(boundary *config.LegacyMigrationBoundary, cfg config.Config, ops migrationTxnOps) (config.LaunchConfig, string, string, string) {
	if os.Getenv(skipLegacyMigrateEnv) != "" {
		if !cfg.HasLaunchSection() && boundary != nil {
			if fallback, err := boundary.LoadReadOnlyLegacy(); err == nil {
				return fallback, "", boundary.LegacyPath, cfg.LaunchUnknownKeysWarning()
			}
		}
		return cfg.Launch, legacyShadowWarning(boundary, cfg), "", cfg.LaunchUnknownKeysWarning()
	}
	result := migrateLegacyAutomatically(boundary, cfg, ops)
	if boundary != nil {
		result.notePeerRewrite(boundary.ConfigPath, ops.readFile)
	}
	switch {
	case errors.Is(result.Err, config.ErrLegacyUnsupportedFields):
		// #417: a deliberate refusal, not a partial transaction. Nothing was
		// rendered, backed up, or retired, and launch keeps reading the legacy
		// file leniently — so this degrades to the warn arm rather than
		// failing a launch.
		slog.Warn("Declining to migrate a claunch.conf forgectl cannot fully represent.",
			"path", func() string {
				if boundary == nil {
					return ""
				}
				return termsafe.QuotePath(boundary.LegacyPath)
			}(), "error", safeText(result.Err.Error()))
	case result.Err != nil:
		slog.Warn("Automatic claunch.conf migration did not fully retire the source.",
			"path", func() string {
				if boundary == nil {
					return ""
				}
				return termsafe.QuotePath(boundary.LegacyPath)
			}(), "error", safeText(result.Err.Error()), "commit", result.Commit, "backup", result.Backup, "retirement", result.Retirement)
	}
	// The migration re-reads config.toml under its lock and decodes it with no
	// verdict, so the launch it returns is given back the verdicts LoadPath
	// recorded for the file as it was read.
	return result.Effective.WithBinaryTrustFrom(cfg.Launch), result.Notice, result.EffectiveFrom,
		launchUnknownKeysWarning(cfg, result)
}

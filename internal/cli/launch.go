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
	"which": true, "edit": true, "init": true, "doctor": true,
	"stats": true, "default": true,
	"help": true, "--help": true, "-h": true,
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
			return launchExec(cfg, args)
		},
	}
	cmd.AddCommand(
		newLaunchWhichCmd(cfg, th),
		newLaunchEditCmd(),
		newLaunchInitCmd(),
		newLaunchDoctorCmd(cfg, th),
		newLaunchStatsCmd(),
		newLaunchDefaultCmd(),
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
	return true, launchExec(deps.Cfg, rest)
}

// launchExec is the resolve → exec path. It hands the effective launch config
// to launch.BuildInvocation, then does the three things a builder returning
// pure data cannot: banner the posture, record the usage event, and exec. On
// success it does not return (syscall.Exec replaces the process).
func launchExec(cfg config.Config, args []string) error {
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

	// The builder layers the set block UNDER the profile's env, so a profile
	// value wins over an injected default. Contents and rationale: injectedLaunchEnv.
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

	if unknownWarn := cfg.LaunchUnknownKeysWarning(); unknownWarn != "" {
		fmt.Fprintln(os.Stderr, "forgectl: "+unknownWarn)
	}
	lc := cfg.Launch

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

// resolveLaunchConfig returns the [launch] section from config.toml plus a
// human source label. The boundary and effectiveFrom parameters are inert
// compatibility shims for callers that still pass them.
func resolveLaunchConfig(_ *config.LegacyMigrationBoundary, cfg config.Config, _ string) (config.LaunchConfig, string) {
	lc, src := resolveLaunchConfigSource(cfg)
	return lc, src.label()
}

// launchConfigSource is where the [launch] profile came from: the file's path,
// and a note when it is not simply that file's [launch] section
// ("missing — built-in defaults", ...). launch which --json reports the two
// apart, so the path is usable as a path (forgectl#1095).
type launchConfigSource struct {
	Path string
	Note string
}

// label is the human source label: the path, then the note in parentheses.
func (s launchConfigSource) label() string {
	if s.Note == "" {
		return s.Path
	}
	return s.Path + " (" + s.Note + ")"
}

// resolveLaunchConfigSource returns cfg.Launch and its config.toml source path
// and note.
func resolveLaunchConfigSource(cfg config.Config) (config.LaunchConfig, launchConfigSource) {
	path, _ := config.ConfigPath()
	// Fill any field this machine left unset from the synced defaults_source
	// file, so a default another machine set reaches this one. This machine's
	// own config always wins, and with no defaults_source this is a no-op.
	lc := overlaySyncedDefaults(cfg.Launch)
	if cfg.HasLaunchSection() {
		return lc, launchConfigSource{Path: path}
	}
	switch _, err := os.Stat(path); {
	case err == nil:
		return lc, launchConfigSource{path, "no [launch] section — built-in defaults"}
	case os.IsNotExist(err):
		return lc, launchConfigSource{path, "missing — built-in defaults"}
	default:
		return lc, launchConfigSource{path, "unreadable: " + err.Error() + " — built-in defaults"}
	}
}

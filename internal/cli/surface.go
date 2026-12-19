package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/projects"
	"github.com/cameronsjo/forgectl/internal/surface"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// surfaceModule declares the surface extension (ADR-0005).
//
// It enters as TierExtension and stays opt-in: `--surface` is required, there
// is no config default and no auto-detection. Starting a session somewhere the
// operator did not ask for is the failure mode worth designing against, and a
// default backend is how that happens.
//
// The hidden `surface _exec` trampoline is deliberately NOT a subcommand here.
// It is claimed by the classifier in surface_exec.go before any of this
// package's startup runs, because reaching it through Cobra would mean the
// socket path and the nonce had already passed through argv normalization and
// dispatch logging.
var surfaceModule = module.Manifest{
	Name: "surface",
	Tier: module.TierExtension,
	// [surface] holds [surface.drain] only. There is still no default
	// backend, no auto-detection, and no persisted preference: every launch
	// names its manager explicitly.
	ConfigKey: "surface",
	New:       newSurfaceCmd,
}

func newSurfaceCmd(deps module.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "surface",
		Short: "Start a harness in a terminal manager, invocation hidden",
		Long: `surface starts a harness (claude, codex, pi) inside a terminal manager —
tmux, cmux, herdr, hc (herdr-core), or rex (Rex) — without the manager ever
seeing the harness invocation.

A manager necessarily learns the target directory and the command it is asked
to type, because it creates the workspace. What it does not learn is the
resolved harness path, its arguments, its environment, or a prompt: those are
delivered to a private trampoline over a local socket after the workspace
exists.

  forgectl surface launch forgectl --surface tmux
  forgectl surface launch ~/Projects/thing --surface tmux --name review

The backend is always explicit. There is no default and no detection.

enqueue, dequeue and queue manage the machine's queue of briefs, which
surface drain launches as claude, codex, or pi workers in herdr:

  forgectl surface enqueue --repo forgectl --name fix-login --brief brief.md
  forgectl surface queue

intake gh queues a brief for each open GitHub issue the operator labeled:

  forgectl surface intake gh --repo forgectl --dry-run

drain start runs the detached process that launches them; drain status,
events and stop inspect and end it:

  forgectl surface drain start
  forgectl surface drain status

status shows a worker's PR and what the merge policy ([surface.merge])
decides about it; merge merges it when the policy passes, and audit prints
its merge-audit lines; merge-machine prints this machine's policy value:

  forgectl surface status fix-login --json
  forgectl surface merge fix-login --dry-run
  forgectl surface audit --pr cameronsjo/forgectl#1204
  forgectl surface merge-machine

prune removes old closed, failed and expired queue rows and closed ledger
rows, recording their cost in usage-daily.jsonl; the drain runs it daily:

  forgectl surface prune --dry-run

usage sums what the drain's workers cost by UTC day, or prices one worker's
transcript with no GitHub call:

  forgectl surface usage --days 7
  forgectl surface usage fix-login --json

tag stamps display tokens on a worker's herdr pane for the sidebar:

  forgectl surface tag fix-login --token task=PAP-12

send, inbox, flush and event carry messages between a coordinator and
its workers across harnesses. See forgectl surface send --help.

watch is a live, read-only view of chief-of-staff workers in hc: status,
reports, PRs, and the selected worker's screen:

  forgectl surface watch --workers workers.txt --cos`,
	}
	cmd.AddCommand(newSurfaceLaunchCmd(deps))
	cmd.AddCommand(newSurfaceReadyCmd(deps))
	cmd.AddCommand(newSurfaceBriefCmd(deps))
	cmd.AddCommand(newSurfaceWaitCmd(deps))
	cmd.AddCommand(newSurfaceReadCmd(deps))
	cmd.AddCommand(newSurfaceListCmd(deps))
	cmd.AddCommand(newSurfaceCloseCmd(deps))
	cmd.AddCommand(newSurfaceForgetCmd(deps))
	cmd.AddCommand(newSurfaceEnqueueCmd(deps))
	cmd.AddCommand(newSurfaceDequeueCmd(deps))
	cmd.AddCommand(newSurfaceQueueCmd(deps))
	cmd.AddCommand(newSurfaceIntakeCmd(deps))
	cmd.AddCommand(newSurfaceDrainCmd(deps))
	cmd.AddCommand(newSurfaceDrainProcessCmd(deps))
	cmd.AddCommand(newSurfaceStatusCmd(deps))
	cmd.AddCommand(newSurfaceMergeCmd(deps))
	cmd.AddCommand(newSurfaceAuditCmd(deps))
	cmd.AddCommand(newSurfaceMergeMachineCmd(deps))
	cmd.AddCommand(newSurfacePruneCmd(deps))
	cmd.AddCommand(newSurfaceUsageCmd(deps))
	cmd.AddCommand(newSurfaceTagCmd(deps))
	cmd.AddCommand(newSurfaceSendCmd(deps))
	cmd.AddCommand(newSurfaceInboxCmd(deps))
	cmd.AddCommand(newSurfaceFlushCmd(deps))
	cmd.AddCommand(newSurfaceEventCmd(deps))
	cmd.AddCommand(newSurfaceWatchCmd(deps))
	return cmd
}

func newSurfaceLaunchCmd(deps module.Deps) *cobra.Command {
	var (
		backendName               string
		displayName               string
		allowPATH                 bool
		worktree                  string
		harness                   string
		brief                     string
		profile                   string
		model                     string
		inheritMode               string
		herdrSpace                string
		parent                    string
		here                      bool
		dryRun                    bool
		asJSON                    bool
		role                      string
		allowGuardedPluginDisable bool
		noDanger                  bool
	)

	cmd := &cobra.Command{
		Use:   "launch [target]",
		Short: "Start a harness in a new managed surface",
		Long: `launch resolves a target directory, creates a surface in the named
terminal manager, and starts the harness inside it.

The target is a project name or a path. A bare name is looked up beneath the
projects root and must match exactly — an ambiguous name is refused rather than
guessed at, because guessing means opening a session in the wrong repository.
A path may be anywhere, because naming it is the choice being made explicitly.

A claude session aimed at a subfolder of a git repository starts at the
repository root when the root has .claude/settings.json or
.claude/settings.local.json and the subfolder has neither, because Claude Code
reads those settings only from the directory it starts in. The launch profile
is still the target's. After a move, relative paths in a prompt resolve
against the root; --here starts the session in the target itself.

With --worktree <branch> (--surface herdr or hc, --name required) the launch starts a
coordinator worker instead: a git worktree at <repo>/.claude/worktrees/<name>,
created with repository hooks disabled, and a row in the worker ledger under
$XDG_STATE_HOME/forgectl/surface. A branch that does not exist yet starts at
the head of the repository's GitHub default branch, read from the GitHub API,
rather than at the checkout's HEAD; a repository whose origin is not on
github.com starts it at HEAD. Workers take their posture from [launch.worker] (see
docs/commands/launch.md), at most claude auto, or codex
workspace-write with on-request approvals; anything looser is refused, and
workers never get --allow-dangerously-skip-permissions. A pi worker has no
posture flag to cap, so it runs with pi's own config and extensions (ADR-0010,
2026-10-08 amendment). Any other harness is refused, because forgectl has no
worker posture for it.

--brief gives a worker its first brief as the harness's prompt argument, so
the harness starts its first turn with it and nothing is typed into the pane.
A random marker is recorded in the ledger, and the brief asks the worker to
end with a REPORT line naming it (surface read --report). @file reads the
brief from a file of at most 64 KiB. The brief stays in the harness's
process arguments, where any local process can list it, so it must not hold
a secret; point the worker at a file in the worktree instead.

--brief @<file> without --worktree is a handoff launch (--surface hc,
--name required): an interactive session in the existing folder whose first
prompt is the file's text as written. It is the plain launch with a prompt,
with the same target, posture, environment and folder-trust check, and no
worker contract: no worktree, branch, ledger row, REPORT marker or envelope.
hc starts it in the background (hc run --bg), so it never takes focus from
the operator's pane. --parent and --herdr-space place it as they place an
hc worker. A handoff is refused when its interactive profile is looser than
a worker's cap (claude above auto; codex above workspace-write or
on-request), because the brief runs at once with nobody watching. A handoff
that fails exits non-zero and prints the brief file's path on stderr. --dry-run and --json add {"handoff":{"brief"}}.

--inherit-mode <mode> passes the launching Claude Code session's permission
mode (plan, default, acceptEdits, auto, ...) to a claude worker as a ceiling:
the worker is never looser than it, so a launcher in plan starts plan workers
even under [launch.worker] permission_mode = "auto". By default it never
raises a worker: the value is the caller's claim, which nothing can check
(Claude Code does not tell a child process its live mode). An operator who
wants workers to follow the launcher up sets [launch.worker]
inherit_launcher_mode = true (and no permission_mode): the worker then takes
the launcher's mode, capped at auto. Codex and pi workers ignore the flag,
with a note.

--profile <name> runs a claude worker with CLAUDE_CONFIG_DIR set to the
config_dir of [surface.profiles.<name>] (see docs/configuration.md), so it
uses that Claude account and settings home; main, or no --profile, keeps the
launcher's own CLAUDE_CONFIG_DIR. An unknown name is refused. --model <name>
replaces the launch profile's model for this worker and derives its effort
again; it is a plain token (letters, digits, '.', '-', '_', '[', ']', at most
64 characters, not starting with '-').

--dry-run runs every check the launch runs before it writes (the backend is
on PATH, the target resolves, the harness profile builds, and for a worker the
name, branch and worktree path are free) and prints what it would create, then
creates nothing: no worktree, branch, ledger row or surface. It never prints
the harness path, arguments, environment or brief. A refusal prints as the
launch would and exits as the launch does. Nothing is asked of GitHub, so a new
branch reads as branch_from "new". The preview sees a branch another worktree
has checked out, but git can still refuse the real worktree add for a reason
only it sees, so a clean preview is not a promise. --json prints the preview as one object:
{"dry_run","surface","name","target","harness","worker"}, where worker is
{"repo","worktree","branch","branch_from","ledger_row","brief","posture","session_name","parent"} for --worktree
and absent otherwise. session_name is the --name a claude worker gets (absent
for other harnesses); parent is --parent (absent without it). posture maps each field the harness takes (claude
permission_mode; codex sandbox, approval_policy) to {"value","source"}, where
source is default, launch.worker, repo-profile, or launcher; the text preview prints
<field>= and <field>_source= lines, then session_name= and parent= when set.
The preview checks --parent's shape only; a launch whose parent hc has no
terminal for is refused by hc before anything is created in hc.

Without --dry-run, --json prints what the launch created as one object:
{"surface","name","target","harness","ref","workspace_id","tab_id",
"pane_id","terminal_id","worker"}. ref is the line a launch prints without
--json. The herdr ids are present for a herdr launch; terminal_id is read
after the launch and left out when that read fails. worker is
{"repo","worktree","branch","session_id","transcript","marker"} for
--worktree and absent otherwise; marker is the first brief's REPORT marker.
If a worker starts but its ledger row cannot be read back or completed, the
object is still printed, with the ids and the worktree, and the launch then
exits 1: check the exit code before trusting the empty fields.

A claude worker is started with --name <worker name>, so its session is
titled by the worker name, not a title Claude Code derives from the brief.

A worker launch also shows the worker's name in herdr's sidebar: it sets the
workspace token "forgectl_worker" (herdr workspace report-metadata), which a
[ui.sidebar.spaces] row shows as $forgectl_worker (it was $worker before
forgectl#1287), after the workspace ownership check. The workspace label
stays the ownership marker. A failure to set it is a note on stderr, not a
failed launch.

--surface hc starts the worker in a herdr-core terminal: hc run --bg
--outlive-parent --no-notify, named --name (hc's rules: 1-32 of a-z 0-9 - _ .,
not shaped like an address such as t7) and labeled forgectl.surface with the
ownership marker. It stays out of the herdr-app window unless --herdr-space
<id> (a space id from herdr-app ls) labels it herdr.space=<id>, which
herdr-app reads to show it in that space. The launcher's HC_TERMINAL_*
variables never reach hc, so hc cannot tell which terminal launched the
worker; --parent <address> (such as $HC_TERMINAL_ID) passes it as hc run
--parent, and herdr-app then shows the worker under that terminal. The
worker still outlives it and types no notes into it. The worker verbs (list, read, ready,
wait, brief, close, forget) take --surface hc to reach it; under hc, readiness
needs hc's reported status and the harness's prompt on screen. forget drops a
row whose terminal hc proves gone, such as one on a core whose state was wiped.

  forgectl surface launch . --surface herdr --worktree feat/x --name x --harness codex
  forgectl surface launch . --surface herdr --worktree fix/login --name fix-login --brief @brief.md
  forgectl surface launch . --surface herdr --worktree fix/y --name y --profile work --model sonnet
  forgectl surface launch . --surface herdr --worktree feat/x --name x --dry-run --json
  forgectl surface launch . --surface hc --worktree fix/login --name fix-login --brief @brief.md
  forgectl surface launch ~/Projects/notes --surface hc --name notes --brief @handoff.md`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSurfaceLaunch(cmd, deps, surfaceLaunchOptions{
				Target:                   firstArg(args),
				Backend:                  backendName,
				DisplayName:              displayName,
				AllowPATH:                allowPATH,
				Worktree:                 worktree,
				Harness:                  harness,
				Brief:                    brief,
				Profile:                  profile,
				Model:                    model,
				InheritMode:              inheritMode,
				HerdrSpace:               herdrSpace,
				Parent:                   parent,
				ParentGiven:              cmd.Flags().Changed("parent"),
				Here:                     here,
				DryRun:                   dryRun,
				JSON:                     asJSON,
				Role:                     role,
				AllowUnsafePluginDisable: allowGuardedPluginDisable,
				NoDanger:                 noDanger,
			})
		},
	}

	// The parenthesised list is the DRIVEN set, not the recognised set, and the
	// difference is the point: parseBackendKind accepts "herdr" so a typo and an
	// unimplemented backend get different refusals, but naming it here would
	// advertise something no build can do. It went stale once already — cmux
	// shipped while this still said "(tmux)" — so it is written next to the
	// switch it describes in surfaceAdapterFor, and both change together.
	cmd.Flags().StringVar(&backendName, "surface", "",
		"terminal manager to create the surface in (hc, rex) — required, no default")
	cmd.Flags().StringVar(&displayName, "name", "",
		"display name for the surface (defaults to the target's directory name)")
	cmd.Flags().BoolVar(&allowPATH, "allow-path-binary", false,
		"accept a harness found by searching $PATH rather than named in config")
	cmd.Flags().StringVar(&worktree, "worktree", "",
		"start a worker on this branch in its own git worktree under <repo>/.claude/worktrees/<name> (herdr or hc; --name required)")
	cmd.Flags().StringVar(&harness, "harness", "",
		"run this harness instead of the one the directory's launch profile names (claude, codex, or pi)")
	cmd.Flags().BoolVar(&here, "here", false,
		"start claude in the target itself, not at its repository root when the .claude settings live there (claude only; no effect on workers or codex)")
	cmd.Flags().StringVar(&brief, "brief", "",
		"a worker's first brief, text or @file, passed as the harness's prompt argument; without --worktree, @file only, a handoff launch's first prompt (--surface hc, --name required)")
	cmd.Flags().StringVar(&profile, "profile", "",
		"run the worker under this [surface.profiles] entry's config_dir as CLAUDE_CONFIG_DIR; main is the launcher's own (--worktree only, claude)")
	cmd.Flags().StringVar(&model, "model", "",
		"run the worker on this model instead of the launch profile's (--worktree only)")
	cmd.Flags().StringVar(&inheritMode, "inherit-mode", "",
		"the launching Claude Code session's permission mode: a ceiling on a claude worker's mode, and with [launch.worker] inherit_launcher_mode the worker's mode, capped at auto (--worktree only)")
	cmd.Flags().StringVar(&herdrSpace, "herdr-space", "",
		"show the hc worker in this herdr-app space (an id from herdr-app ls) by labeling its terminal herdr.space=<id>; without it the worker stays out of the window (--surface hc, with --worktree or a handoff --brief)")
	cmd.Flags().StringVar(&parent, "parent", "",
		"nest the hc worker under this hc terminal (an address such as t7; pass $HC_TERMINAL_ID for the launcher's own), shown as its child in herdr-app; the worker still outlives it; an empty value is refused (--surface hc, with --worktree or a handoff --brief)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false,
		"run the launch's checks and print what it would create, creating nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false,
		`print what the launch created as {"surface","name","target","harness","ref","workspace_id","tab_id","pane_id","terminal_id","worker","handoff"} JSON, or with --dry-run the preview as {"dry_run","surface","name","target","harness","run_directory","worker","handoff"}`)
	cmd.Flags().StringVar(&role, "role", "",
		"apply a declarative [launch.roles.<name>] role profile (charter, plugin disables, posture env)")
	cmd.Flags().BoolVar(&allowGuardedPluginDisable, "allow-guarded-plugin-disable", false,
		"bypass the fail-closed guard-hook safety check for --role disable_plugins")
	cmd.Flags().BoolVar(&noDanger, "no-danger", false,
		"turn allow_danger off for this launch, and refuse one that would still reach bypassPermissions (also "+noDangerEnv+")")

	return cmd
}

// surfaceLaunchOptions is the flag set, gathered so the run function reads as
// a sequence of steps rather than a parameter list.
type surfaceLaunchOptions struct {
	Target      string
	Backend     string
	DisplayName string
	AllowPATH   bool
	Worktree    string
	Harness     string
	Brief       string
	Profile     string
	Model       string
	InheritMode string
	// HerdrSpace is the herdr-app space an hc worker is labeled for, or "".
	HerdrSpace string
	// Parent is the hc terminal an hc worker nests under, or "".
	Parent string
	// ParentGiven reports that --parent was on the command line, so an
	// explicit empty value (an unset $HC_TERMINAL_ID) is refused rather than
	// read as no parent.
	ParentGiven              bool
	Here                     bool
	DryRun                   bool
	JSON                     bool
	Role                     string
	AllowUnsafePluginDisable bool
	NoDanger                 bool
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return "."
	}
	return args[0]
}

// runSurfaceLaunch is the CLI half: resolve, build, hand to the service.
//
// It deliberately banners nothing on success. The exception is an advisory
// backend warning: unlike a success banner, a warning about a socket location
// another local user can perturb is actionable at launch time and is routed to
// this command's stderr explicitly rather than depending on optional logging.
func runSurfaceLaunch(cmd *cobra.Command, deps module.Deps, opts surfaceLaunchOptions) error {
	// A handoff runs these same checks inside its wrapper, so every refusal
	// of one names its brief.
	if opts.Worktree == "" && opts.Brief != "" {
		return runHandoffLaunch(cmd, deps, opts)
	}
	if err := checkSurfaceLaunchCommon(opts); err != nil {
		return err
	}
	if opts.Worktree != "" {
		return runWorkerLaunch(cmd, deps, opts)
	}
	if err := refuseWorkerOnlyFlags(opts); err != nil {
		return err
	}
	if opts.HerdrSpace != "" || opts.Parent != "" {
		return WithExitCode(errors.New("--herdr-space and --parent need --worktree or a handoff --brief; a plain launch takes neither"), exitUsage)
	}
	return runInteractiveLaunch(cmd, deps, opts, nil)
}

// checkSurfaceLaunchCommon is what every launch checks first: not inside a
// drain worker, an explicit backend, and no explicitly empty --parent.
func checkSurfaceLaunchCommon(opts surfaceLaunchOptions) error {
	if err := refuseInDrainWorker(os.Getenv, "surface launch"); err != nil {
		return err
	}
	if opts.Backend == "" {
		return WithExitCode(fmt.Errorf(
			"--surface is required and has no default; pass --surface tmux"), 2)
	}
	if opts.ParentGiven && opts.Parent == "" {
		return WithExitCode(errors.New("--parent is empty; pass an hc terminal address such as t7 ($HC_TERMINAL_ID is set only inside an hc terminal), or leave --parent off"), exitUsage)
	}
	return nil
}

// refuseWorkerOnlyFlags refuses, on a launch without --worktree, the flags
// only a worker takes.
func refuseWorkerOnlyFlags(opts surfaceLaunchOptions) error {
	if opts.Profile != "" || opts.Model != "" || opts.InheritMode != "" {
		return WithExitCode(errors.New("--profile, --model and --inherit-mode need --worktree; only a worker launch takes them"), exitUsage)
	}
	return nil
}

// runInteractiveLaunch is a non-worker launch: a plain one (h nil), or a
// handoff whose first prompt is h's brief. Every check below applies to both;
// a handoff adds the prompt and, under hc, its --herdr-space and --parent.
func runInteractiveLaunch(cmd *cobra.Command, deps module.Deps, opts surfaceLaunchOptions, h *handoffBrief) error {
	adapter, err := surfaceAdapterForWithWarnings(cmd.Context(), opts.Backend, cmd.ErrOrStderr())
	if err != nil {
		// A cancel or a timeout is not something the caller can fix by
		// changing the call, so it keeps the default failure code.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return WithExitCode(err, exitUsage)
	}
	if h != nil {
		if err := placeHandoff(adapter, opts); err != nil {
			return err
		}
	}

	// New resolves the root from PROJECTS_DIR or ~/Projects; the surface has no
	// root of its own, so there is one place a project can be looked up.
	client := projects.New(deps.Runner)
	target, err := client.ResolveTarget(opts.Target)
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	// hc names its terminal after the display name and refuses some shapes
	// a directory name can have (uppercase, "t7"); refuse them here.
	if opts.Backend == workerSurfaceHc {
		name := displayNameFor(opts.DisplayName, target)
		if err := hcadapter.CheckName(name); err != nil {
			if opts.DisplayName == "" {
				return WithExitCode(fmt.Errorf("the display name %q, taken from the target directory, is not a name hc accepts: %w; pass --name", name, err), exitUsage)
			}
			return checkHcName(name)
		}
	}

	self, err := surface.SelfPath()
	if err != nil {
		return err
	}

	injected, unset, err := injectedLaunchEnv(deps.Cfg)
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitUsage)
	}

	built, err := buildSurfaceLaunchInvocation(deps.Cfg.Launch, target, injected, unset, opts.Harness, opts.Here, opts.Role, opts.AllowUnsafePluginDisable, opts.NoDanger, h.prompt(), cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	// Before anything is created, and in --dry-run too: a claude, codex or
	// pi session in a folder its account never trusted would sit at the trust
	// dialog.
	if err := checkSurfaceFolderTrust(cmd.Context(), deps.Runner, built.Invocation.Harness, built.Invocation.CWD, built.Invocation.Env); err != nil {
		return err
	}

	if opts.DryRun {
		// The service refuses an unaccepted binary (a harness found on $PATH
		// without --allow-path-binary, a missing or self-looping path) when it
		// launches; the preview asks the same policy so it refuses too.
		if err := (surface.Policy{AllowPATHBinary: opts.AllowPATH}).AcceptBinary(built.Invocation.Binary, self); err != nil {
			return err
		}
		plan := launchPlan{
			DryRun:  true,
			Surface: opts.Backend,
			Name:    displayNameFor(opts.DisplayName, target),
			Target:  target,
			Harness: built.Invocation.Harness,
			Role:    opts.Role,
			Handoff: h.plan(),
		}
		if built.Invocation.Harness == "claude" {
			plan.RunDirectory = built.Invocation.CWD
		}
		return renderLaunchPlan(cmd.OutOrStdout(), plan, opts.JSON)
	}

	if hc, ok := adapter.(*hcadapter.Adapter); ok {
		if err := hc.StampAgent(hcadapter.AgentIdentity{
			Kind:    built.Invocation.Harness,
			Session: built.SessionID,
		}); err != nil {
			return err
		}
	}

	service := surface.NewService(adapter, surface.Policy{AllowPATHBinary: opts.AllowPATH}, "")

	built.Invocation.Env = markPane(built.Invocation.Env, opts.Backend)
	req := surface.NewLaunchRequest(displayNameFor(opts.DisplayName, target), built.Invocation)
	req.Self = self

	result, err := service.Launch(cmd.Context(), req)
	if err != nil {
		h.launchFailed(err)
		return err
	}
	// From here the session is running: a failure below is output only.
	h.launched()

	if opts.JSON {
		res := newLaunchResult(cmd.Context(), adapter, result.Ref(), opts.Backend,
			displayNameFor(opts.DisplayName, target), target, built.Invocation.Harness)
		res.Role = opts.Role
		res.Handoff = h.plan()
		return writeJSON(cmd.OutOrStdout(), res)
	}
	// One line, to stdout, naming only what the manager already knows. The ref
	// renders as its backend and recovery tag; it has no accessor that would
	// print an invocation, an environment, or a server fingerprint.
	_, err = fmt.Fprintln(cmd.OutOrStdout(), safeTitle(result.Ref().String()))
	return err
}

const claudeCodeChildSessionEnv = "CLAUDE_CODE_CHILD_SESSION"

// hcTerminalSocketEnv is the socket of the core an hc terminal runs in.
const hcTerminalSocketEnv = "HC_TERMINAL_SOCKET"

// maxHcSocketPathLen bounds an HC_TERMINAL_SOCKET carried into a harness;
// a unix socket path is far shorter.
const maxHcSocketPathLen = 1024

// claudeMessagingEnv is the inbox Claude Code exports to its own children.
var claudeMessagingEnv = []string{"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN"}

// withoutClaudeInbox drops the inbox of the Claude session forgectl was run
// from. A harness started with it would resolve as that session in surface
// send (mail.LedgerDir keys the coordinator on its socket).
func withoutClaudeInbox(env []string) []string {
	return launch.StripEnv(env, claudeMessagingEnv)
}

// isPaneIdentityKey reports whether key names a pane under any manager. The
// per-manager table lives in the command seam (exec.PaneIdentityEnv), which
// the hc calls' environment scrub reads too.
func isPaneIdentityKey(key string) bool { return exec.IsPaneIdentityKey(key) }

// maxPaneIdentityLen bounds a pane id carried into a harness. herdr's ids are
// short ("w83:p5"), tmux's are "%" and a number, and cmux's are UUIDs;
// anything longer is not one.
const maxPaneIdentityLen = 64

// paneMarkerEnv marks an invocation with the backend that delivered it. Only
// then does the trampoline know which manager opened its pane: a pane can
// carry stale identity variables of another manager inherited from whatever
// started its server, and those must not cross.
const paneMarkerEnv = "FORGECTL_SURFACE_PANE"

// legacyHerdrPaneMarkerEnv is the herdr-only marker an older launcher sets.
// The trampoline still strips it, and reads it as a herdr launch.
const legacyHerdrPaneMarkerEnv = "FORGECTL_SURFACE_HERDR_PANE"

// markPane adds the backend's marker to an invocation's environment.
func markPane(env []string, backend string) []string {
	return append(slices.Clone(env), paneMarkerEnv+"="+backend)
}

// markHerdrPane adds the herdr marker to an invocation's environment.
func markHerdrPane(env []string) []string {
	return markPane(env, "herdr")
}

// paneIdentityEnv removes the pane marker from env and, only when it was
// there, appends the trampoline's own pane identity for the backend it names.
//
// The trampoline runs inside the new pane, so getenv here answers with that
// pane's ids, which the manager set when it opened it. Only the marked
// backend's keys cross, only when env does not already name them, and only
// when the value has the shape of a pane id, so nothing else of the
// trampoline's environment reaches the harness.
func paneIdentityEnv(env []string, getenv func(string) string) []string {
	backend := ""
	out := make([]string, 0, len(env))
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		switch k {
		case paneMarkerEnv:
			backend = v
			continue
		case legacyHerdrPaneMarkerEnv:
			if backend == "" {
				backend = "herdr"
			}
			continue
		}
		out = append(out, e)
	}
	for _, key := range exec.PaneIdentityEnv(backend) {
		value := getenv(key)
		if !validPaneIdentity(value) || slices.ContainsFunc(env, func(e string) bool {
			k, _, _ := strings.Cut(e, "=")
			return k == key
		}) {
			continue
		}
		out = append(out, key+"="+value)
	}
	// A Rex block's own session and block ids, which Rex set when it opened
	// the block, cross into a Rex launch; the launch stripped the launcher's.
	if backend == "rex" {
		for _, key := range rexBlockEnv {
			if value := getenv(key); validRexHandle(value) && !slices.ContainsFunc(out, func(e string) bool {
				k, _, _ := strings.Cut(e, "=")
				return k == key
			}) {
				out = append(out, key+"="+value)
			}
		}
	}
	// hc run does not forward the launcher's environment, and the worker
	// allowlist does not carry HC_SESSION, so an hc worker would otherwise
	// lose the session its terminal runs in and its own `hc send` would reach
	// the default core. The terminal's own value, which hc set, crosses.
	if backend == "hc" {
		if value := getenv(hcSessionEnv); hcadapter.ValidSession(value) && !slices.ContainsFunc(out, func(e string) bool {
			k, _, _ := strings.Cut(e, "=")
			return k == hcSessionEnv
		}) {
			out = append(out, hcSessionEnv+"="+value)
		}
		// The launch stripped the launcher's core socket with the rest of
		// its HC_TERMINAL_ variables; this terminal's own goes back, so the
		// socket and HC_TERMINAL_ID name the same core.
		if value := getenv(hcTerminalSocketEnv); validHcSocketPath(value) && !slices.ContainsFunc(out, func(e string) bool {
			k, _, _ := strings.Cut(e, "=")
			return k == hcTerminalSocketEnv
		}) {
			out = append(out, hcTerminalSocketEnv+"="+value)
		}
	}
	return out
}

// validHcSocketPath accepts a clean absolute path of printable ASCII, at
// most maxHcSocketPathLen bytes: enough for any unix socket path, and it
// keeps C1 controls, bidi marks and invalid UTF-8 out.
func validHcSocketPath(v string) bool {
	if v == "" || len(v) > maxHcSocketPathLen || !filepath.IsAbs(v) || filepath.Clean(v) != v {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// rexServerEnv are the REX_ variables a surface launch keeps: they name the
// Rex server and its bin directory, which the launcher and the new surface
// share. rexBlockEnv name the block a process runs in; a Rex launch puts the
// new block's own back from the trampoline's environment (paneIdentityEnv).
var (
	rexServerEnv = []string{"REX_SERVER", "REX_BIN_DIR"}
	rexBlockEnv  = []string{"REX_SESSION", "REX_BLOCK"}
)

// maxRexHandleLen bounds a Rex session or block id carried into a harness.
// Rex's ids are a short prefix and a UUID ("block:01a1db33-...").
const maxRexHandleLen = 128

// validRexHandle accepts a non-empty Rex id of at most maxRexHandleLen bytes
// from letters, digits and ":_.-". The ids' shape in a block's environment
// is not measured, so this is a character check, not a format check.
func validRexHandle(v string) bool {
	if v == "" || len(v) > maxRexHandleLen {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == ':', c == '_', c == '.', c == '-':
		default:
			return false
		}
	}
	return true
}

// hcSessionEnv selects an hc core. It crosses into an hc worker from the
// trampoline's own environment (paneIdentityEnv).
const hcSessionEnv = "HC_SESSION"

func validPaneIdentity(v string) bool {
	if v == "" || len(v) > maxPaneIdentityLen {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ':', r == '_', r == '-', r == '%':
		default:
			return false
		}
	}
	return true
}

// surfaceLaunchEnvironment removes the Claude marker that describes a child
// process of the current session. A newly created surface is an independently
// resumable workspace, so forwarding the marker would misclassify the harness
// and silently disable its transcript. This policy belongs at the surface
// boundary: ordinary in-place launches continue to inherit the marker.
//
// The pane-identity variables of every manager go for the same reason
// (exec.PaneIdentityEnv). They name the pane the LAUNCHER runs in, and the
// trampoline replaces the new pane's environment with this one, so a session
// started from a herdr, tmux or cmux pane would report its agent state, and
// receive anything addressed to "its" pane, on the launcher's pane. Every
// launch marks its invocation with its backend (markPane), and the trampoline
// puts back the new pane's own values for that backend (paneIdentityEnv).
//
// Every CLAUDE_ variable goes too, except the configuration ones
// (exec.ClaudeConfigEnv): the messaging socket and token are the launcher
// session's inbox, so a Codex or pi agent in the new surface would otherwise
// find the launcher's mail ledger and `surface send` as the coordinator, and
// the session id, pid, timeline path and bridge session id all describe the
// launcher. Dropping by prefix means a per-session name a later Claude Code
// adds is dropped without a change here. This narrows forgectl#363's "every
// other value stays" for the CLAUDE_ prefix; CLAUDECODE itself still stays.
//
// So does the pane focus herdr gives a custom command (exec.LauncherFocusEnv):
// a launch bound to a herdr key would otherwise hand the new surface the
// pane that had focus at the keypress as its default target.
//
// Rex's REX_ variables go too (exec.IsRexBlockKey, forgectl#1459), except
// the two that name the server and its binaries (rexServerEnv), which the
// launcher and the new surface share, as HERDR_SOCKET_PATH stays. REX_SESSION
// and REX_BLOCK name the launcher's block, so a worker would act on it; a
// Rex launch gets its new block's own back (paneIdentityEnv). An unknown REX_
// variable goes by default.
//
// exec.IsLaunchStripKey is the one list shared with hc calls. hc calls drop
// every REX_ variable too: through exec.UnsetRexHandles in the hc adapter,
// and through exec.RunStreamingScrubbed for the event stream. Only the
// launch keeps the two rexServerEnv names.
func surfaceLaunchEnvironment(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if exec.IsLaunchStripKey(key) || (exec.IsRexBlockKey(key) && !slices.Contains(rexServerEnv, key)) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// displayNameFor falls back to the target's own directory name, which is what
// an operator would have typed anyway and what the manager will show.
func displayNameFor(explicit, target string) string {
	if explicit != "" {
		return explicit
	}
	return filepath.Base(target)
}

// buildSurfaceLaunchInvocation builds a non-worker surface launch. A claude
// session aimed at a repository subfolder starts at the root, where its
// .claude settings live, and the surface is created there
// (cadence-ecosystem#608); here keeps it in the target. The move is said on
// stderr, like the backend warnings: the manager shows the root, not the
// directory that was named.
//
// A non-empty prompt makes it a handoff launch (launch.InvocationRequest
// Handoff): the same interactive invocation with the prompt as its first turn.
func buildSurfaceLaunchInvocation(cfg config.LaunchConfig, target string, injected map[string]string, unset []string, harness string, here bool, role string, allowUnsafePluginDisable, noDanger bool, prompt string, stderr io.Writer) (launch.BuiltInvocation, error) {
	req := surfaceInvocationRequest(cfg, target, injected, unset, harness)
	// --no-danger, or FORGECTL_LAUNCH_NO_DANGER, as for `forgectl launch`
	// (CAM-2422). A worker launch needs neither: its floor already clears
	// allow_danger and caps the mode at auto.
	envNoDanger, warn := noDangerFromEnv(os.LookupEnv)
	if warn != "" {
		_, _ = fmt.Fprintln(stderr, "forgectl: "+warn)
	}
	req.NoDanger = noDanger || envNoDanger
	req.StayInCWD = here
	req.Prompt = prompt
	req.Handoff = prompt != ""
	req.Role = role
	req.AllowUnsafePluginDisable = allowUnsafePluginDisable
	built, err := launch.BuildInvocation(req)
	if err != nil {
		return launch.BuiltInvocation{}, err
	}
	if dir := built.Invocation.CWD; dir != target {
		_, _ = fmt.Fprintln(stderr, settingsRootNotice(target, dir))
	}
	for _, n := range built.Notes {
		_, _ = fmt.Fprintln(stderr, "forgectl: note: "+termsafe.SafeLineMax(n, 300))
	}
	return built, nil
}

// surfaceInvocationRequest is the one place a surface launch, ordinary or
// worker, builds its invocation request, so an environment or resolver
// change cannot reach one kind of surface and not the other.
//
// The harness runs in a fresh terminal pane, so its stdout IS a terminal,
// and StdoutTerminal says so explicitly (#816): the zero value means "not a
// terminal", which lets `--output-format` alone select the print posture
// (forgectl#795). With no args that choice never arises today, but a later
// args field must not inherit a non-TTY default for a TTY pane.
func surfaceInvocationRequest(cfg config.LaunchConfig, cwd string, injected map[string]string, unset []string, harness string) launch.InvocationRequest {
	return launch.InvocationRequest{
		Config:         cfg,
		CWD:            cwd,
		Args:           nil,
		BaseEnv:        surfaceLaunchEnvironment(os.Environ()),
		InjectedEnv:    injected,
		UnsetEnv:       unset,
		Resolve:        launch.ResolveBinary,
		Harness:        harness,
		StdoutTerminal: true,
	}
}

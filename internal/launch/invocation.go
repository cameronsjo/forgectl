package launch

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// BinarySource names the configuration layer that selected a harness binary.
//
// The path alone is not enough for every caller. `forgectl surface` starts the
// harness inside a terminal manager the operator is not watching, so it treats
// an env var or a config key as a deliberate assertion ("run this wrapper") and
// a bare PATH hit as ambient — accepting the first two and requiring an opt-in
// for the third. That distinction has to survive resolution to be actionable,
// which is why this travels beside Path rather than being re-derived later.
//
// It is provenance, not authenticity: an explicitly selected wrapper is allowed
// precisely because the operator asked for it, and nothing here proves the file
// is an official harness build.
type BinarySource string

const (
	BinaryClaudeEnv    BinarySource = "claude-env"
	BinaryClaudeConfig BinarySource = "claude-config"
	BinaryCodexEnv     BinarySource = "codex-env"
	BinaryCodexConfig  BinarySource = "codex-config"
	BinaryPiEnv        BinarySource = "pi-env"
	BinaryPiConfig     BinarySource = "pi-config"
	BinaryAgyEnv       BinarySource = "agy-env"
	BinaryAgyConfig    BinarySource = "agy-config"
	// BinaryHarnessConfig is a [launch.harnesses.<name>] bin.
	BinaryHarnessConfig BinarySource = "harness-config"
	BinaryPATH          BinarySource = "path"
)

// ResolvedBinary is a harness binary plus the layer that chose it.
type ResolvedBinary struct {
	Path   string
	Source BinarySource
}

// Invocation is everything needed to start one harness process: which harness,
// which binary, the full argv after that binary, the complete environment, and
// the directory to run in.
//
// BuildInvocation clones every slice it is handed and every slice it returns,
// so a built Invocation shares no backing array with its caller's inputs. That
// bounds the aliasing that matters here — the surface coordinator holds an
// Invocation across a handshake and a cancellation window, and an argv that
// changed underneath it would be undetectable. It is not deep immutability: the
// fields are exported and a holder can still write to them.
type Invocation struct {
	Harness string
	Binary  ResolvedBinary
	Args    []string
	Env     []string
	CWD     string
}

// Posture names the argv shape BuildInvocation selected. It is returned rather
// than acted on because the two consumers want different things from it:
// `forgectl launch` banners the posture to stderr, and `forgectl surface`
// deliberately banners nothing, because its stderr belongs to whatever terminal
// manager is hosting the session.
type Posture string

const (
	PostureClaudeSession     Posture = "claude-session"
	PostureClaudeBuilder     Posture = "claude-builder"
	PostureClaudeAgents      Posture = "claude-agents"
	PostureAgentsPassthrough Posture = "agents-passthrough"
	PostureClaudePassthrough Posture = "claude-passthrough" //nolint:gosec // G101: a posture name ("passthrough"), not a credential
	PostureClaudePrint       Posture = "claude-print"
	PostureCodexSession      Posture = "codex-session"
	PostureCodexExec         Posture = "codex-exec"
	PosturePiSession         Posture = "pi-session"
	PosturePiArgs            Posture = "pi-args"
	PostureAgySession        Posture = "agy-session"
	PostureAgyArgs           Posture = "agy-args"
	PostureAgyPassthrough    Posture = "agy-passthrough" //nolint:gosec // G101: a posture name ("passthrough"), not a credential
	PostureAgyPrint          Posture = "agy-print"
	PostureCustomSession     Posture = "custom-session"
	PostureCustomPassthrough Posture = "custom-passthrough" //nolint:gosec // G101: a posture name ("passthrough"), not a credential
	PostureCustomPrint       Posture = "custom-print"
)

// BinaryResolver maps a harness name and its config defaults to a binary. The
// production implementation is ResolveBinary; the surface module wraps that one
// in its own policy, which is why the builder takes the function rather than
// calling ResolveBinary directly.
type BinaryResolver func(harness string, defaults config.LaunchDefaults) (ResolvedBinary, error)

// InvocationRequest is BuildInvocation's input: the effective post-migration
// launch config, the target directory, the operator's passthrough args, an
// environment snapshot, any injected environment to sit beneath the profile's,
// and the resolver to use.
type InvocationRequest struct {
	Config config.LaunchConfig
	// CWD is the directory whose profile applies AND, for every harness but
	// claude, the directory the harness runs in. There is deliberately no second
	// caller-set cwd: two of them would permit resolving one project's posture
	// and running it in another. A launch that starts a claude session runs in
	// SettingsRoot(CWD) instead (runDirectory), which only ever moves it up to
	// the root of the repository CWD is in, so the profile still comes from
	// where the operator stood; StayInCWD turns that off.
	CWD         string
	Args        []string
	BaseEnv     []string
	InjectedEnv map[string]string
	// UnsetEnv names variables to REMOVE from BaseEnv rather than override.
	// InjectedEnv cannot express removal, and setting a variable empty is not
	// the same as not setting it — see StripEnv. The profile's own Env still
	// wins over a removal, because it is the operator naming a value explicitly.
	UnsetEnv []string
	Resolve  BinaryResolver
	// Harness, when set, replaces the harness of the profile matched by CWD:
	// claude, codex, pi or a name declared in Config.Harnesses. The override
	// changes no posture field: the matched profile's permission mode,
	// allow_danger, approval policy and sandbox all stay. Pi takes none of them; a pi launch runs with pi's own config. Those fields are per harness, so a repo block that set only claude
	// fields gives a codex override the codex values from [launch.defaults];
	// the worker profile (T5) is what compares the two.
	Harness string
	// StayInCWD keeps a claude launch in CWD even when CWD is a subfolder of a
	// repository whose root carries the .claude settings (SettingsRoot). It is
	// the `--here` flag of `forgectl launch` and `forgectl surface launch`.
	StayInCWD bool
	// Worker marks a coordinator's worker launch. It applies a floor under
	// the resolved posture; see applyWorkerFloor.
	Worker bool
	// ReadOnly makes a claude worker one that can only read local files
	// (readonly.go): readOnlyTools, no MCP tool, and a permission mode no
	// looser than default. It is how a worker may run in the repository's own
	// checkout. Refused for a non-worker and for any other harness.
	ReadOnly bool
	// WorkerEnv is what the launcher tells a worker about itself (its mail
	// name and ledger). It is set after the worker allowlist and the
	// profile's env, so neither can drop or change it, and it cannot replace
	// DrainWorkerEnv. Ignored unless Worker is set.
	WorkerEnv map[string]string
	// CredentialEnv is the task credentials of `surface launch --env-file`.
	// They land over the allowlist, the profile's env and ConfigDir, and under
	// what forgectl sets itself. Only a worker that is not ReadOnly takes any,
	// and only names CheckCredentialEnvName accepts.
	CredentialEnv map[string]string
	// TurnHook, when set, is the shell command a claude worker runs at each
	// end of a turn (its Stop and UserPromptSubmit hooks), so forgectl learns
	// when the worker is busy or idle. The caller quotes it. Ignored unless
	// Worker is set, and for any harness but claude.
	TurnHook string
	// Prompt is a worker's first brief, or a handoff launch's. It goes last
	// in the argv, after a `--`, so the harness starts its first turn with it
	// and no keystroke is typed into its TUI. Only a worker or a handoff takes
	// one; the caller validates its text (worker.CheckBrief). A pi prompt may
	// not start with '@': pi reads an '@' argument as a file to attach, even
	// after `--`.
	Prompt string
	// Handoff marks an interactive, non-worker launch whose first prompt is
	// Prompt (`surface launch --brief` without `--worktree`, CAM-2556). It
	// lets a non-worker launch take a prompt, and refuses a resolved posture
	// looser than the worker caps (checkHandoffPosture), because that prompt
	// runs at once with nobody watching. Otherwise the posture, environment
	// and settings are the interactive launch's own, and none of the worker's
	// floor, allowlist, session id or name applies. A request may not be both
	// a worker and a handoff.
	Handoff bool
	// SessionID, when set, is passed to a claude worker as --session-id, so
	// the coordinator knows which transcript the worker writes. Only a claude
	// worker takes one; it must be a lowercase UUID.
	SessionID string
	// SessionName, when set, is passed to a claude worker as --name, so its
	// session (and a terminal manager's sidebar row) is titled by the worker
	// name instead of a title derived from the brief. Other harnesses have no
	// such flag and ignore it. It must pass ValidSessionName.
	SessionName string
	// Model, when set, replaces the matched profile's model for a worker
	// launch (`--model`), and effort is derived again from it, as a harness
	// override does. It must pass config.CheckModelName. Only a worker takes
	// one.
	Model string
	// ConfigDir, when set, is a claude worker's CLAUDE_CONFIG_DIR: the
	// [surface.profiles] entry it runs under, already resolved to an absolute
	// path. It is set last, over the inherited value and the profile's env.
	// Only a claude worker takes one.
	ConfigDir string
	// LauncherMode is the permission mode of the Claude Code session launching
	// this worker (`surface launch --inherit-mode`), or "" when not given. It
	// caps a claude worker's mode and never raises it. Only a worker takes
	// one; it must be a mode claudePermissionRank knows (CheckLauncherMode).
	LauncherMode string
	// StdoutTerminal reports whether the harness's stdout (forgectl's own,
	// since launch execs it) is a terminal. It decides whether
	// `--output-format` alone selects the print posture (IsClaudePrintMode,
	// forgectl#795). The zero value, not a terminal, keeps it print mode.
	// Off a terminal the session, agents, and builder postures also withhold
	// --allow-dangerously-skip-permissions (forgectl#812, #899).
	StdoutTerminal bool
	// Role selects a declarative [launch.roles.<name>] profile (#1515). When
	// set, BuildInvocation validates the role, exports FORGECTL_ROLE (and
	// FORGECTL_POSTURE when configured), and for Claude sessions applies the
	// role's charter file, fail-closed plugin disables, and CLAUDE.md excludes.
	Role string
	// AllowUnsafePluginDisable explicitly bypasses the fail-closed guard-hook
	// safety check for Role's disable_plugins. Default false.
	AllowUnsafePluginDisable bool
	// NoDanger forces allow_danger off for this one launch, whatever the
	// config says (`forgectl launch --no-danger`, or FORGECTL_LAUNCH_NO_DANGER;
	// CAM-2422). It only ever removes: a profile without allow_danger is
	// unchanged. See applyNoDanger for what else it refuses.
	NoDanger bool
	// Yolo elevates an interactive launch to full bypass for the resolved
	// harness (`--yolo`). Fails closed under NoDanger, allow_danger = false,
	// Worker, or Handoff (see applyYolo).
	Yolo bool
	// AgySkipPermissions enables --dangerously-skip-permissions alongside
	// --mode on interactive TTY agy launches (`--agy-skip-permissions`) when
	// config did not explicitly set agy_skip_permissions = false. Withheld
	// under NoDanger, allow_danger = false, non-TTY stdout, and print mode,
	// and refused on workers and handoffs.
	AgySkipPermissions bool
}

var (
	// ErrHarnessOverride reports a --harness value outside the overridable set.
	ErrHarnessOverride = errors.New("launch: harness override must be claude, codex, pi, or agy, or a name declared in [launch.harnesses]")
	// ErrWorkerPosture reports a resolved posture a worker may not start with.
	ErrWorkerPosture = errors.New("launch: this posture is not allowed for a worker")
	// ErrNoDanger reports a launch that asked for allow_danger off (NoDanger)
	// but would still reach bypassPermissions another way.
	ErrNoDanger = errors.New("launch: --no-danger refuses a launch that would still reach bypassPermissions")
	// ErrHandoffPosture reports a resolved posture a handoff may not start
	// with: its first turn runs at once in a pane nobody is watching.
	ErrHandoffPosture = errors.New("launch: this posture is not allowed for a handoff")
)

// Worker posture caps. A worker may take each cap or anything stricter (the
// rank tables in posture.go): a claude worker in auto mode, whose tool calls
// go to Claude Code's classifier (ADR-0010, 2026-10-07 amendment), and a codex
// worker that can write only its workspace and asks before anything else.
// dontAsk and bypassPermissions rank above auto and stay refused. A value the
// tables do not rank is refused, so a mode Claude Code or Codex adds later is
// refused until someone ranks it.
const (
	workerMaxPermissionMode = "auto"
	workerMaxSandbox        = "workspace-write"
	workerMaxApproval       = "on-request"
)

// allowedUpTo lists r's values no looser than limit, for an error message.
func allowedUpTo(r postureRank, limit string) string {
	var out []string
	for _, v := range r.known() {
		if r.atMost(v, limit) {
			out = append(out, v)
		}
	}
	return strings.Join(out, ", ")
}

// applyWorkerFloor caps a worker's posture after the worker profile
// (applyWorkerProfile) has set it.
//
// Workers run unattended in panes the operator is not watching. A posture
// outside the allowlists above is refused rather than quietly narrowed, so
// the operator sees the conflict. A pi worker has no posture flag to cap: it
// runs with pi's own config, as a full-harness claude worker runs with the
// operator's settings (ADR-0010, 2026-10-08 amendment). A harness this
// switch does not name is refused. allow_danger is turned
// off rather than refused: it is on by default, and refusing it would refuse
// every worker on a default config.
func applyWorkerFloor(p Profile) (Profile, error) {
	switch p.Harness {
	case "claude":
		if !claudePermissionRank.atMost(p.PermissionMode, workerMaxPermissionMode) {
			return Profile{}, fmt.Errorf("%w: permission_mode %q (workers allow %s)",
				ErrWorkerPosture, p.PermissionMode, allowedUpTo(claudePermissionRank, workerMaxPermissionMode))
		}
	case "pi":
		// No posture flag to cap; allow_danger and add_dir are cleared below.
	case "codex":
		if !codexSandboxRank.atMost(p.Sandbox, workerMaxSandbox) {
			return Profile{}, fmt.Errorf("%w: sandbox %q (workers allow %s)",
				ErrWorkerPosture, p.Sandbox, allowedUpTo(codexSandboxRank, workerMaxSandbox))
		}
		if !codexApprovalRank.atMost(p.ApprovalPolicy, workerMaxApproval) {
			return Profile{}, fmt.Errorf("%w: approval_policy %q (workers allow %s)",
				ErrWorkerPosture, p.ApprovalPolicy, allowedUpTo(codexApprovalRank, workerMaxApproval))
		}
	default:
		return Profile{}, fmt.Errorf("%w: harness %q has no worker floor (workers run claude, codex, or pi)", ErrWorkerPosture, p.Harness)
	}
	p.AllowDanger = false
	p.AgySkipPermissions = false
	// A worker edits its own worktree. Extra directories from the repo profile
	// would let acceptEdits or workspace-write reach past it, so they are dropped.
	p.AddDir = nil
	return p, nil
}

// bypassBoolFlags are the flag names (leading dashes stripped) that reach
// bypass permissions on their own across claude, agy, and codex. Go's flag
// package accepts both -flag and --flag as well as =true/1/t/T/TRUE/True.
var bypassBoolFlags = map[string]bool{
	"allow-dangerously-skip-permissions":       true,
	"dangerously-skip-permissions":             true,
	"dangerously-bypass-approvals-and-sandbox": true,
}

func isGoBoolTrue(v string) bool {
	switch v {
	case "", "1", "t", "T", "true", "TRUE", "True":
		return true
	}
	return false
}

// bypassArg returns the first argument that reaches bypassPermissions on its
// own, or "".
func bypassArg(args []string) string {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			continue
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-")
		name, val, hasVal := strings.Cut(trimmed, "=")
		if bypassBoolFlags[name] && (!hasVal || isGoBoolTrue(val)) {
			return a
		}
		if name == "permission-mode" {
			if hasVal && val == bypassMode {
				return a
			}
			if !hasVal && i+1 < len(args) && args[i+1] == bypassMode {
				return a
			}
		}
	}
	return ""
}

// ApplyNoDanger is applyNoDanger for a caller that builds its argv without
// BuildInvocation (`forgectl resume`). args are passthrough args to scan; pass
// nil when the caller takes none.
func ApplyNoDanger(p Profile, args []string) (Profile, string, error) {
	return applyNoDanger(p, args)
}

// applyNoDanger turns allow_danger off for one launch (CAM-2422) and fails
// closed on the other ways the same launch could still reach bypass: a
// profile whose permission_mode is bypassPermissions, and passthrough args
// that name a bypass flag. It refuses rather than rewrites those, because a
// silently edited posture is one the operator did not ask for either.
//
// The arg scan covers the whole argv, a prompt included, so a prompt that is
// exactly one of those tokens is refused too; `--` is the only escape that
// would not be, and it is not honored here on purpose.
//
// It never sets AllowDanger, so a profile without allow_danger is returned
// unchanged with no note.
func applyNoDanger(p Profile, args []string) (Profile, string, error) {
	if (p.Harness == "claude" || p.Harness == "agy" || p.Custom != nil) && p.PermissionMode == bypassMode {
		return Profile{}, "", fmt.Errorf("%w: the profile's permission_mode is bypassPermissions", ErrNoDanger)
	}
	if p.Harness == "codex" && (p.Sandbox == "danger-full-access" || p.ApprovalPolicy == "never") {
		return Profile{}, "", fmt.Errorf("%w: the codex profile enables danger-full-access or never approval_policy", ErrNoDanger)
	}
	if a := bypassArg(args); a != "" {
		return Profile{}, "", fmt.Errorf("%w: argument %s", ErrNoDanger, termsafe.QuoteArgMax(a, 0))
	}
	if p.Custom != nil && hasRun(args, p.Custom.PermissionModes[bypassMode]) {
		return Profile{}, "", fmt.Errorf("%w: the arguments hold [launch.harnesses.%s] permission_modes.%s", ErrNoDanger, p.Harness, bypassMode)
	}
	p.AgySkipPermissions = false
	if !p.AllowDanger {
		return p, "", nil
	}
	p.AllowDanger = false
	return p, "allow_danger is on in config; turned off for this launch (--no-danger or FORGECTL_LAUNCH_NO_DANGER)", nil
}

// checkHandoffPosture refuses a handoff whose resolved posture is looser than
// the worker caps: its brief starts a turn at once, in a background pane
// nobody watches, so a launch from a plan-mode agent must not reach
// bypassPermissions or a never-ask codex that way. It refuses rather than
// caps, so the session never runs under a posture the profile did not name.
// A field the profile leaves empty is the harness's own default and is not
// judged; allow_danger only lets a person switch modes, so it stays. Pi has
// no posture flag to judge.
func checkHandoffPosture(p Profile) error {
	switch p.Harness {
	case "claude":
		if p.PermissionMode != "" && !claudePermissionRank.atMost(p.PermissionMode, workerMaxPermissionMode) {
			return fmt.Errorf("%w: permission_mode %q (a handoff allows %s)",
				ErrHandoffPosture, p.PermissionMode, allowedUpTo(claudePermissionRank, workerMaxPermissionMode))
		}
	case "codex":
		if p.Sandbox != "" && !codexSandboxRank.atMost(p.Sandbox, workerMaxSandbox) {
			return fmt.Errorf("%w: sandbox %q (a handoff allows %s)",
				ErrHandoffPosture, p.Sandbox, allowedUpTo(codexSandboxRank, workerMaxSandbox))
		}
		if p.ApprovalPolicy != "" && !codexApprovalRank.atMost(p.ApprovalPolicy, workerMaxApproval) {
			return fmt.Errorf("%w: approval_policy %q (a handoff allows %s)",
				ErrHandoffPosture, p.ApprovalPolicy, allowedUpTo(codexApprovalRank, workerMaxApproval))
		}
	case "pi":
	default:
		return fmt.Errorf("%w: harness %q has no handoff posture (a handoff runs claude, codex, or pi)", ErrHandoffPosture, p.Harness)
	}
	return nil
}

// workerClaudeSettings is the inline settings JSON every claude worker gets.
//
// A worker is a full harness (ADR-0010, 2026-10-08 amendment): it loads the
// operator's own settings, plugins, skills, hooks, MCP servers, CLAUDE.md and
// project memory, as an ordinary session would. These settings only add to
// that.
//
// useAutoModeDuringPlan defaults to true: when auto mode is available, a
// plan-mode session sends shell commands to the auto-mode classifier instead
// of prompting. A worker runs where nobody watches the prompt, so the
// classifier would be the only check on its shell (forgectl#1060). Off, a
// plan-mode worker's commands prompt, and the prompt is a blocking screen the
// coordinator reports. This still holds for a worker an operator sets to
// plan.
//
// autoMode.classifyAllShell is on because workers default to auto (ADR-0010,
// 2026-12-18 amendment). In auto, an allow rule skips the classifier, and the
// operator's user allow rules load in every worker (Bash(git:*),
// Bash(bash:*), Bash(curl:*) and the like). With the key on, Claude Code drops
// every Bash allow rule in auto and sends each shell command to the
// classifier, so the classifier is a check on all of a worker's shell, not
// only on what the allow rules miss. The worker carries the key itself rather
// than relying on the operator's user settings, which a machine may not have
// yet. Measured on Claude Code 2.1.352: with an empty CLAUDE_CONFIG_DIR and
// --settings allowing Bash(ls:*), the debug log reads "Ignoring dangerous
// permission Bash(ls:*) ... (bypasses classifier)" only when this key is
// true in --settings; without it, or set false, the rule stays. A user or
// managed setting of true is not undone by a false here. Only auto was
// measured; every worker gets the key so the guarantee does not hang on which
// mode a worker resolves to.
//
// editorMode is pinned to "normal" so a worker's prompt is never in vim mode,
// where one Escape would switch it to NORMAL and the next typed text would be
// read as vim commands. `surface brief --surface hc` sends one Escape before
// it pastes, to close any dialog that is open; that is safe only at a
// non-vim prompt.
const workerClaudeSettings = `{"useAutoModeDuringPlan":false,"editorMode":"normal","autoMode":{"classifyAllShell":true}}`

// workerClaudeEditSettings is workerClaudeSettings plus an allow list, for an
// acceptEdits worker only. The list pre-approves the commands a worker runs on
// every task (atelier P2 autonomy decision, 2026-10-07), and a message to the
// session that launched it (2026-12-24 amendment). The operator's own
// allow rules load too, and usually reach further (ADR-0010, 2026-10-08).
const workerClaudeEditSettings = `{"useAutoModeDuringPlan":false,"editorMode":"normal","autoMode":{"classifyAllShell":true},"permissions":{` +
	`"allow":["Bash(go test *)","Bash(go build *)","Bash(make *)","Bash(git add *)","Bash(git commit *)","Bash(git push *)","Bash(gh pr create *)","Bash(gh pr view *)","Bash(forgectl surface send coordinator *)"]}}`

// withWorkerSettings inserts the worker settings right after the posture's
// leading --permission-mode pair:
// workerClaudeEditSettings for an acceptEdits worker, workerClaudeSettings for
// any other mode.
//
// A worker takes no harness args (BuildInvocation refuses them), so its
// posture is always the session posture, which starts with that pair. The
// anchor is therefore index 0 and nowhere else: matching the first
// --permission-mode anywhere could anchor on a user token in a passthrough
// argv. Any other shape means a posture builder changed, and the launch is
// refused rather than started without the setting.
//
// file is the operator's [launch.worker] settings file, already read and
// checked (nil for none); its keys are laid over the built-in settings by
// mergeWorkerSettings, which never lets it change one forgectl sets.
// mcpOff names the project MCP servers the worker starts with turned off
// (workermcp.go); none adds no key. turnHook is the command withTurnHook adds;
// empty adds none.
func withWorkerSettings(args []string, file *workerSettingsFile, mcpOff []string, turnHook string, role *ResolvedRole) ([]string, error) {
	if len(args) < 2 || args[0] != "--permission-mode" {
		return nil, fmt.Errorf("%w: worker argv %q does not start with --permission-mode, so --settings has no anchor",
			ErrWorkerPosture, args)
	}
	out := make([]string, 0, len(args)+8)
	out = append(out, args[:2]...)
	settings := workerClaudeSettings
	if args[1] == "acceptEdits" {
		settings = workerClaudeEditSettings
	}
	settings, err := mergeWorkerSettings(settings, file)
	if err != nil {
		return nil, err
	}
	if settings, err = withMCPOff(settings, mcpOff); err != nil {
		return nil, err
	}
	if settings, err = withTurnHook(settings, turnHook); err != nil {
		return nil, err
	}
	if role != nil {
		if settings, err = mergeRoleSettingsInto(settings, *role); err != nil {
			return nil, err
		}
	}
	out = append(out, "--settings", settings)
	return append(out, args[2:]...), nil
}

// workerEnvKeys are the inherited variables a worker keeps. Everything else
// in the launcher's environment is dropped: when the launcher is a Claude Code
// session, that environment carries its user settings' env block and its own
// handles (the cross-session messaging socket and token, the herdr and cmux
// sockets, a computer-use token file). Dropping them keeps a nested `claude`
// from inheriting the launcher's identity; it is hygiene, not containment,
// since a full-harness worker has SendMessage and herdr-bridge directly. The profile's own env and forgectl's injected
// values still apply on top, so a variable a worker needs goes in config, and
// a credential for one task goes in --env-file (CredentialEnv).
//
// SSH_AUTH_SOCK is a deliberate grant: the operator's remotes push over SSH,
// so without the agent a worker cannot push its branch. It signs for every
// host the operator's keys reach, and goes when ADR-0010's per-worker GitHub
// App token replaces the operator's identity. The CA and config-home paths
// carry no secret and keep TLS interception and tool config working.
var workerEnvKeys = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "COLORTERM",
	"LANG", "TZ", "TMPDIR", "CLAUDE_CONFIG_DIR", "SSH_AUTH_SOCK",
	"NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "CODEX_HOME", "PI_CODING_AGENT_DIR", "XDG_CONFIG_HOME",
}

// DrainWorkerEnv marks a worker's environment: BuildInvocation sets it to "1"
// on every worker launch (`surface launch --worktree`), after the allowlist
// and the profile's env, so the harness and the shells it starts inherit it.
// surface launch, brief, close and forget refuse to run when it is set, so a
// worker cannot start or drive another worker by accident. The name is from
// the removed work queue; the variable is not.
//
// It is a courtesy refusal, not a control: a worker runs as the operator and
// can unset it.
const DrainWorkerEnv = "FORGECTL_DRAIN_WORKER"

// QuestionAutoOpenEnv turns off the familiar mod's opening of a waiting
// question by itself (cameronsjo/cadence#2535). BuildInvocation sets it to "0"
// on every claude worker launch, alongside DrainWorkerEnv: another agent types
// into a worker's pane, and an Enter it sends would land on an auto-opened
// question dialog and answer it as the person. A person-facing launch leaves
// it alone. Asking on demand (`/familiar ask`) still works in a worker.
const QuestionAutoOpenEnv = "FAMILIAR_QUESTION_AUTO_OPEN"

// PromptSuggestionEnv turns off Claude Code's prompt suggestions: after a turn
// it draws a predicted next prompt, dim, in the empty input box.
// BuildInvocation sets it to "false" on every claude worker launch, alongside
// QuestionAutoOpenEnv. `hc read` returns text with no attributes, so a
// suggestion there reads as a draft someone is typing, and `surface brief`
// refuses the worker (forgectl#1471). Nobody is at a worker's prompt to take a
// suggestion. Measured on Claude Code 2.1.357: with "true" the box read
// "❯ yes, make the fix and add the test" after a second turn, with "false" it
// stayed empty, and one Escape clears neither a suggestion nor a draft, so
// brief's own Escape cannot tell them apart. The variable is used rather than
// the promptSuggestionEnabled setting because it takes precedence over it.
const PromptSuggestionEnv = "CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION"

// workerBaseEnv keeps the entries of env named in workerEnvKeys, and the
// LC_* locale variables.
func workerBaseEnv(env []string) []string {
	out := make([]string, 0, len(workerEnvKeys))
	for _, e := range env {
		key, _, _ := strings.Cut(e, "=")
		if slices.Contains(workerEnvKeys, key) || strings.HasPrefix(key, "LC_") {
			out = append(out, e)
		}
	}
	return out
}

// validSessionID reports whether id is a lowercase 8-4-4-4-12 hex UUID, the
// shape Claude Code's --session-id takes and its transcript file is named by.
func validSessionID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, r := range id {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
				return false
			}
		}
	}
	return true
}

// maxSessionNameLen is the worker-name limit (worker.ValidName).
const maxSessionNameLen = 48

// ValidSessionName reports whether name has a worker name's shape
// (worker.ValidName, which launch cannot import): 1-48 of a-z 0-9 -, not
// starting with '-', so it can never read as a flag in the argv.
func ValidSessionName(name string) bool {
	if name == "" || len(name) > maxSessionNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0:
		default:
			return false
		}
	}
	return true
}

// ResolveHarness is Resolve with a `--harness` override applied, for read-only
// previews (`forgectl launch which --harness`). It takes the same two steps as
// BuildInvocation, so a preview reports the posture a launch would start with.
// An empty harness is Resolve.
func ResolveHarness(lc config.LaunchConfig, cwd, harness string) (Profile, error) {
	p, proj, err := resolveMatched(lc, cwd, os.UserHomeDir)
	if err != nil {
		return Profile{}, err
	}
	return applyHarnessOverride(p, lc, proj, harness)
}

// applyYolo elevates an interactive launch to full bypass for the resolved
// harness, failing closed when combined with --no-danger, FORGECTL_LAUNCH_NO_DANGER,
// allow_danger = false, a worker launch, or a handoff launch.
func applyYolo(p Profile, req InvocationRequest) (Profile, error) {
	if req.Worker {
		return Profile{}, fmt.Errorf("%w: --yolo is not allowed for a worker", ErrWorkerPosture)
	}
	if req.Handoff {
		return Profile{}, fmt.Errorf("%w: --yolo is not allowed for a handoff", ErrHandoffPosture)
	}
	if req.NoDanger {
		return Profile{}, fmt.Errorf("%w: --yolo cannot be combined with --no-danger or FORGECTL_LAUNCH_NO_DANGER", ErrNoDanger)
	}
	if !req.StdoutTerminal {
		return Profile{}, fmt.Errorf("%w: --yolo is only allowed when stdout is a terminal", ErrNoDanger)
	}
	if !p.AllowDanger {
		return Profile{}, fmt.Errorf("%w: --yolo is refused because allow_danger is false for this profile", ErrNoDanger)
	}
	switch {
	case p.Custom != nil:
		p.PermissionMode = bypassMode
		if err := checkMode(p.Harness, p.PermissionMode, p.Custom); err != nil {
			return Profile{}, err
		}
	case p.Harness == "claude", p.Harness == "agy":
		p.PermissionMode = bypassMode
	case p.Harness == "codex":
		p.Sandbox = "danger-full-access"
		p.ApprovalPolicy = "never"
	case p.Harness == "pi":
		// Pi has no permission or sandbox flag to bypass.
	default:
		return Profile{}, fmt.Errorf("unsupported launch harness %s for --yolo", termsafe.QuoteArgMax(p.Harness, 0))
	}
	return p, nil
}

// applyHarnessOverride switches p to harness. proj is the project block p was
// resolved with, or nil.
//
// The posture is layered as resolveWithWin layers it: the top-level
// [launch.defaults] scalars, then the target's [launch.defaults.<harness>]
// block, then what proj sets itself. It starts from the top-level scalars and
// not from p, because p may carry the block of the harness being switched away
// from.
//
// The model is the one field that does not carry across: a model chosen for
// the profile's own harness means nothing (or the wrong thing) to another, so a
// switch takes the target harness's built-in model and re-derives effort from
// it. An override naming the profile's own harness changes nothing at all.
func applyHarnessOverride(p Profile, lc config.LaunchConfig, proj *config.LaunchProject, harness string) (Profile, error) {
	if harness == "" {
		return p, nil
	}
	custom := declaredHarness(lc, harness)
	if !isBuiltinHarness(harness) && custom == nil {
		return Profile{}, ErrHarnessOverride
	}
	if harness == p.Harness {
		return p, nil
	}
	p.Harness = harness
	p.Model = builtinModelForHarness(harness)
	top := defaultsProfile(lc.Defaults, "")
	p.Provider = top.Provider
	p.PermissionMode, p.AllowDanger = top.PermissionMode, top.AllowDanger
	p.ApprovalPolicy, p.Sandbox = top.ApprovalPolicy, top.Sandbox
	explicitEffort := ""
	if hd := lc.Defaults.HarnessDefaults(harness); hd != nil {
		p = overlayHarnessDefaults(p, hd)
		explicitEffort = hd.Effort
	}
	p = overlayProjectPosture(p, proj)
	p.SetEffort(explicitEffort)
	p.Custom = custom
	return p, nil
}

// BuiltInvocation is the invocation plus the two things the caller needs to
// finish the job: the profile it resolved from, and the posture it chose.
type BuiltInvocation struct {
	Invocation Invocation
	Profile    Profile
	Posture    Posture
	// SessionID is the --session-id the argv carries, or "".
	SessionID string
	// Worker reports that the request was a worker launch, so the worker
	// floor, the worker settings and the environment allowlist applied.
	// Only BuildInvocation sets it.
	Worker bool
	// ReadOnly reports that the argv was built read-only (readonly.go). Only
	// BuildInvocation sets it.
	ReadOnly bool
	// Notes are posture notices for the operator, one per line: today, an
	// explicit [launch.defaults] value a worker no longer reads.
	Notes []string
	// WorkerPosture is a worker's resolved posture, each field its harness
	// takes with its source. Empty for a non-worker launch.
	WorkerPosture []PostureValue
	// Role is the resolved [launch.roles.<name>] profile, or nil when no role
	// was requested.
	Role *ResolvedRole
}

// ErrNoBinaryResolver reports a request with no resolver. Refusing beats
// defaulting to ResolveBinary: a surface launch that silently lost its
// policy-wrapped resolver would run the harness anyway, and a launch that
// ignored the policy is indistinguishable from one that honored it.
var ErrNoBinaryResolver = errors.New("launch: invocation request has no binary resolver")

// BuildInvocation reduces the launch config against req.CWD, chooses the argv
// posture, resolves the binary, and merges the environment — returning data.
// It starts no process, prints nothing, and touches no terminal surface; those
// belong to its callers. It does read the filesystem: resolving the profile
// follows symlinks on req.CWD, a claude launch looks above req.CWD for the
// repository root's settings (runDirectory), and the default resolver stats the
// binary it selects.
//
// Every refusal runs before the resolver, so a rejected invocation never
// reports a binary-resolution problem it was not going to reach.
func BuildInvocation(req InvocationRequest) (BuiltInvocation, error) {
	if req.Resolve == nil {
		return BuiltInvocation{}, ErrNoBinaryResolver
	}

	profile, proj, err := resolveMatched(req.Config, req.CWD, os.UserHomeDir)
	var notes []string
	var workerPosture []PostureValue
	if err != nil {
		return BuiltInvocation{}, err
	}
	if profile, err = applyHarnessOverride(profile, req.Config, proj, req.Harness); err != nil {
		return BuiltInvocation{}, err
	}
	if req.Model != "" {
		if !req.Worker {
			return BuiltInvocation{}, errors.New("launch: only a worker launch takes a model override")
		}
		if err := config.CheckModelName(req.Model); err != nil {
			return BuiltInvocation{}, fmt.Errorf("launch: model %s: %w", termsafe.QuoteArgMax(req.Model, 0), err)
		}
		profile.Model = req.Model
		profile.SetEffort("")
	}
	if req.ConfigDir != "" && (!req.Worker || profile.Harness != "claude" || !filepath.IsAbs(req.ConfigDir)) {
		return BuiltInvocation{}, fmt.Errorf("launch: a config dir is for a claude worker only, as an absolute path (got %s for harness %s)",
			termsafe.QuoteArgMax(req.ConfigDir, 0), profile.Harness)
	}
	if h, ok := req.Config.Harnesses[profile.Harness]; ok && profile.Custom == nil {
		// A table under a built-in name would otherwise be ignored in silence.
		return BuiltInvocation{}, checkHarness(profile.Harness, h)
	}
	if err := profile.Validate(); err != nil {
		return BuiltInvocation{}, err
	}
	if req.AgySkipPermissions {
		if req.Worker {
			return BuiltInvocation{}, fmt.Errorf("%w: --agy-skip-permissions is not allowed for a worker", ErrWorkerPosture)
		}
		if req.Handoff {
			return BuiltInvocation{}, fmt.Errorf("%w: --agy-skip-permissions is not allowed for a handoff", ErrHandoffPosture)
		}
		if !profile.AgySkipPermissionsSet {
			profile.AgySkipPermissions = true
		}
	}
	if req.NoDanger {
		// Before selectPosture, the one place every argv builder (session,
		// builder, agents, print, codex, pi, agy) takes the profile from, so no
		// posture can carry the flag back in.
		var note string
		if profile, note, err = applyNoDanger(profile, req.Args); err != nil {
			return BuiltInvocation{}, err
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	if req.Yolo {
		if profile, err = applyYolo(profile, req); err != nil {
			return BuiltInvocation{}, err
		}
	}
	if req.ReadOnly {
		if err := checkReadOnlyRequest(req.Worker, profile.Harness); err != nil {
			return BuiltInvocation{}, err
		}
	}
	if req.Worker && req.Handoff {
		return BuiltInvocation{}, errors.New("launch: a launch is a worker or a handoff, not both")
	}
	if err := checkCredentialEnv(req); err != nil {
		return BuiltInvocation{}, err
	}
	if req.Prompt != "" && !req.Worker && !req.Handoff {
		return BuiltInvocation{}, errors.New("launch: only a worker or handoff launch takes a prompt")
	}
	if req.Handoff {
		if err := checkHandoffPosture(profile); err != nil {
			return BuiltInvocation{}, err
		}
	}
	if profile.Harness == "pi" && strings.HasPrefix(strings.TrimLeft(req.Prompt, " \t\n"), "@") {
		// Measured on Pi 1.0.4: `pi -- '@README.md say OK'` exits "File not
		// found: <cwd>/README.md say OK".
		return BuiltInvocation{}, errors.New("launch: a pi brief cannot start with '@': pi reads it as a file to attach")
	}
	if req.Worker {
		// A user arg lands after the posture, where Claude Code's last-flag-wins
		// parsing would let `--permission-mode` or `--settings` undo the floor.
		// The coordinator starts workers with no args, so refuse any.
		if len(req.Args) > 0 {
			return BuiltInvocation{}, fmt.Errorf("%w: workers take no harness args, got %q", ErrWorkerPosture, req.Args)
		}
		if profile, workerPosture, notes, err = applyWorkerProfile(profile, req.Config, proj, req.LauncherMode); err != nil {
			return BuiltInvocation{}, fmt.Errorf("%w: %w", ErrWorkerPosture, err)
		}
		if profile, err = applyWorkerFloor(profile); err != nil {
			return BuiltInvocation{}, err
		}
		if req.ReadOnly {
			if profile, workerPosture, err = capReadOnly(profile, workerPosture); err != nil {
				return BuiltInvocation{}, err
			}
		}
	}

	args := cloneStrings(req.Args)
	posture, harnessArgs, err := selectPosture(profile, args, req.StdoutTerminal)
	if err != nil {
		return BuiltInvocation{}, err
	}
	if req.Yolo {
		switch posture {
		case PostureClaudePrint, PostureAgyPrint, PostureCustomPrint, PostureCodexExec:
			return BuiltInvocation{}, fmt.Errorf("%w: --yolo is only allowed for interactive sessions", ErrNoDanger)
		}
	}
	dir := runDirectory(req, posture)
	env := buildEnv(req, profile)

	var resolvedRole *ResolvedRole
	if req.Role != "" {
		r, rerr := ResolveRole(req.Config, req.Role, profile.Harness, dir, env, req.AllowUnsafePluginDisable)
		if rerr != nil {
			return BuiltInvocation{}, rerr
		}
		resolvedRole = &r
		notes = append(notes, r.Notes...)
		roleEnv := map[string]string{RoleEnv: r.Name}
		if r.Posture != "" {
			roleEnv[PostureEnv] = r.Posture
		}
		env = MergeEnv(env, roleEnv)
	}

	if req.Worker && profile.Harness == "claude" {
		var file *workerSettingsFile
		if file, err = readWorkerSettingsFor(req.Config.Worker.Settings, os.UserHomeDir); err != nil {
			return BuiltInvocation{}, err
		}
		if req.ReadOnly {
			file = denyMCP(file)
		}
		// A worker runs in req.CWD (runDirectory), which is where Claude Code
		// starts looking for .mcp.json files and project settings.
		mcpOff, mcpLeft := pendingProjectMCPServers(projectMCPServerNames(req.CWD), projectMCPApproval(req.CWD, workerClaudeConfigDir(env)))
		if len(mcpOff) > 0 || mcpLeft > 0 {
			notes = append(notes, workerMCPOffNote(mcpOff, mcpLeft))
		}
		if harnessArgs, err = withWorkerSettings(harnessArgs, file, mcpOff, req.TurnHook, resolvedRole); err != nil {
			return BuiltInvocation{}, err
		}
		if resolvedRole != nil {
			if harnessArgs, err = withRoleArgs(harnessArgs, posture, *resolvedRole, true); err != nil {
				return BuiltInvocation{}, err
			}
		}
		tools, err := workerToolsArg(req.Config.Worker.Tools)
		if err != nil {
			return BuiltInvocation{}, err
		}
		if req.ReadOnly {
			readOnly, err := readOnlyArgs(req.Config.Worker.Tools)
			if err != nil {
				return BuiltInvocation{}, err
			}
			harnessArgs = append(harnessArgs, readOnly...)
		} else if tools != "" {
			harnessArgs = append(harnessArgs, "--tools", tools)
		}
	} else if resolvedRole != nil && profile.Harness == "claude" {
		if harnessArgs, err = withRoleArgs(harnessArgs, posture, *resolvedRole, false); err != nil {
			return BuiltInvocation{}, err
		}
	}
	if req.SessionID != "" {
		if !req.Worker || profile.Harness != "claude" {
			return BuiltInvocation{}, errors.New("launch: only a claude worker launch takes a session id")
		}
		if !validSessionID(req.SessionID) {
			return BuiltInvocation{}, fmt.Errorf("launch: session id %q is not a lowercase UUID", req.SessionID)
		}
		harnessArgs = append(harnessArgs, "--session-id", req.SessionID)
	}
	if req.SessionName != "" && req.Worker && profile.Harness == "claude" {
		if !ValidSessionName(req.SessionName) {
			return BuiltInvocation{}, fmt.Errorf("launch: session name %q is not 1-%d of a-z 0-9 - starting with a letter or digit", req.SessionName, maxSessionNameLen)
		}
		harnessArgs = append(harnessArgs, "--name", req.SessionName)
	}
	if req.Prompt != "" {
		// The `--` ends option parsing in every harness, so a prompt that
		// starts with '-' or names a subcommand (`mcp`, `update`) stays the
		// prompt. Measured: Claude Code 2.1.289 answered `-- mcp` as a prompt,
		// and Codex 0.160.0 and Pi 1.0.4 took `-- --help` as one.
		harnessArgs = append(harnessArgs, "--", req.Prompt)
	}

	binary, err := req.Resolve(profile.Harness, req.Config.Defaults)
	if err != nil {
		return BuiltInvocation{}, err
	}

	if dir != req.CWD {
		// The harness inherits PWD; left alone it would still name the
		// subfolder, and a shell the session starts trusts PWD when it names
		// the directory it is in.
		env = MergeEnv(env, map[string]string{"PWD": dir})
	}

	return BuiltInvocation{
		Invocation: Invocation{
			Harness: profile.Harness,
			Binary:  binary,
			Args:    harnessArgs,
			Env:     env,
			CWD:     dir,
		},
		Profile:       profile,
		Posture:       posture,
		SessionID:     req.SessionID,
		Worker:        req.Worker,
		ReadOnly:      req.ReadOnly,
		Notes:         notes,
		WorkerPosture: workerPosture,
		Role:          resolvedRole,
	}, nil
}

// buildEnv is the harness environment for req under the resolved profile,
// before any PWD fix-up for the run directory.
func buildEnv(req InvocationRequest, profile Profile) []string {
	// One merge, one place: the injected defaults sit under the profile's env,
	// and that single result overlays the process snapshot. Layering it anywhere
	// else too would let an injected value beat the profile value that exists to
	// override it.
	extra := LayerProfileEnv(req.InjectedEnv, profile.Env)
	// Removals apply to the inherited snapshot only, so a profile Env entry
	// naming the same variable still lands — the operator's explicit value
	// outranks an injected default's removal, exactly as it outranks its set.
	base := StripEnv(cloneStrings(req.BaseEnv), req.UnsetEnv)
	if req.Worker {
		base = workerBaseEnv(base)
	}

	env := MergeEnv(base, extra)
	if req.ConfigDir != "" {
		// The worker's named profile is the operator's choice for this one
		// launch, so it outranks the inherited value and the profile's env.
		env = MergeEnv(env, map[string]string{"CLAUDE_CONFIG_DIR": req.ConfigDir})
	}
	if req.Worker {
		env = MergeEnv(env, req.CredentialEnv)
		// Set last, so neither the inherited snapshot nor a profile's env
		// can remove or change it.
		workerEnv := map[string]string{DrainWorkerEnv: "1"}
		if profile.Harness == "claude" {
			workerEnv[QuestionAutoOpenEnv] = "0"
			workerEnv[PromptSuggestionEnv] = "false"
		}
		if req.ReadOnly {
			workerEnv[IDEAutoConnectEnv] = "false"
		}
		env = MergeEnv(env, MergeMaps(req.WorkerEnv, workerEnv))
	}
	return env
}

// LayerProfileEnv merges a profile's env over the injected defaults. A
// profile proxy value in one spelling replaces both injected spellings
// (forgectl#1701). Launch and resume both layer through it.
func LayerProfileEnv(injected, profile map[string]string) map[string]string {
	return MergeMaps(foldProxySpellings(injected, profile), profile)
}

// proxyVariables are the variables the proxy layer injects in both spellings
// (internal/proxy). Clients disagree about which spelling they read, and curl
// reads the lower-case one first.
var proxyVariables = []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"}

// foldProxySpellings returns injected with each proxy variable that profile
// sets in only one spelling carried over to the other spelling too, so the
// profile's value replaces both injected spellings (forgectl#1701). A merge
// by exact name would replace HTTPS_PROXY and leave the injected https_proxy
// in charge. A spelling the profile sets itself still wins in the merge that
// follows. injected is not modified.
func foldProxySpellings(injected, profile map[string]string) map[string]string {
	if len(injected) == 0 || len(profile) == 0 {
		return injected
	}
	var out map[string]string
	for _, upper := range proxyVariables {
		lower := strings.ToLower(upper)
		upperVal, hasUpper := profile[upper]
		lowerVal, hasLower := profile[lower]
		if hasUpper == hasLower {
			continue
		}
		val, other := upperVal, lower
		if hasLower {
			val, other = lowerVal, upper
		}
		if _, injectedOther := injected[other]; !injectedOther {
			continue
		}
		if out == nil {
			out = MergeMaps(injected, nil)
		}
		out[other] = val
	}
	if out == nil {
		return injected
	}
	return out
}

// runDirectory is the directory the harness runs in. Claude Code reads
// .claude/settings*.json only from its launch directory, so a claude launch
// from a repository subfolder moves to the repository root when the settings
// live there (SettingsRoot).
//
// Only the postures that start a claude session move. Codex and Pi do not read
// .claude. The two passthroughs (`claude mcp …`, `--help`, `agents --json`)
// stay, because forgectl promises them byte-clean with nothing added, and a
// subcommand such as `mcp add --scope project` writes into its cwd. A worker
// stays too: it already starts at its worktree's root.
//
// A launch that continues or resumes a session (resumeFlags) never moves. Claude Code keeps
// sessions per project directory, so `-c` from a subfolder run at the root
// would silently pick up the root's latest session instead of the subfolder's.
func runDirectory(req InvocationRequest, posture Posture) string {
	if req.Worker || req.StayInCWD || resumesSession(req.Args) {
		return req.CWD
	}
	switch posture {
	case PostureClaudeSession, PostureClaudeBuilder, PostureClaudePrint, PostureClaudeAgents:
		return SettingsRoot(req.CWD)
	default:
		return req.CWD
	}
}

// resumeFlags are the claude flags that pick up an existing session rather
// than start one: -c/--continue, -r/--resume, --from-pr (a session linked to a
// PR), and --teleport (a cloud session). Read from `claude --help` on 2.1.292.
var resumeFlags = []string{"-c", "--continue", "-r", "--resume", "--from-pr", "--teleport"}

// resumesSession reports whether args continue or resume a claude session,
// in any position before claude's own `--`. A token after `--` is a prompt.
func resumesSession(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		name, _, _ := strings.Cut(a, "=")
		if slices.Contains(resumeFlags, name) {
			return true
		}
	}
	return false
}

// selectPosture routes args to the builder that owns them and reports which one
// ran. args is already a private copy, so the passthrough branch can return it
// without aliasing the caller. stdoutTerminal is InvocationRequest's.
func selectPosture(p Profile, args []string, stdoutTerminal bool) (Posture, []string, error) {
	if p.Custom != nil {
		posture, out := selectCustomPosture(p, args)
		return posture, out, nil
	}
	if p.Harness == "agy" {
		if !stdoutTerminal {
			p.AllowDanger = false
			p.AgySkipPermissions = false
		}
		switch {
		case len(args) == 0:
			return PostureAgySession, AgySessionArgs(p, nil), nil
		case IsAgySubcommandCall(args):
			return PostureAgyPassthrough, args, nil
		case IsAgyPrintMode(args):
			return PostureAgyPrint, AgyPrintArgs(p, args), nil
		case IsAgyHelpOrVersion(args):
			return PostureAgyPassthrough, args, nil
		default:
			return PostureAgyArgs, AgySessionArgs(p, args), nil
		}
	}
	if p.Harness == "pi" {
		if len(args) > 0 && args[0] == "agents" {
			return "", nil, fmt.Errorf(
				"`launch agents` is Claude-only and has no Pi adapter; invoke Pi directly or switch this launch profile to Claude",
			)
		}
		if len(args) == 0 {
			return PosturePiSession, PiArgs(p, nil), nil
		}
		return PosturePiArgs, PiArgs(p, args), nil
	}
	if p.Harness == "codex" {
		if len(args) > 0 && args[0] == "agents" {
			return "", nil, fmt.Errorf(
				"`launch agents` is Claude-only and has no Codex adapter; invoke Codex directly or switch this launch profile to Claude",
			)
		}
		if len(args) == 0 {
			return PostureCodexSession, CodexSessionArgs(p), nil
		}
		return PostureCodexExec, CodexExecArgs(p, args), nil
	}

	// Off a terminal claude runs as if given --print, with no prompt argument
	// too: a bare `claude < /dev/null | cat` exits "Input must be provided
	// either through stdin or as a prompt argument when using --print"
	// (Claude Code 2.1.285), and a piped stdin becomes the prompt. So every
	// Claude posture forgectl injects into (session, agents, builder)
	// withholds the one flag PrintArgs withholds for safety, and allow_danger
	// never makes bypass reachable in an unattended run. The permission mode, model,
	// effort, and add-dirs all stay (forgectl#812, #899). A flag the user types
	// into args is theirs and still passes. p is a copy, so
	// BuiltInvocation.Profile still reports the profile as resolved.
	if !stdoutTerminal {
		p.AllowDanger = false
	}
	switch {
	case len(args) == 0:
		return PostureClaudeSession, SessionArgs(p), nil
	case args[0] == "agents":
		if IsAgentsPassthrough(args) {
			return PostureAgentsPassthrough, args, nil
		}
		return PostureClaudeAgents, AgentsArgs(p, args), nil
	// A subcommand in the first slot can never be a flag's value, so it goes
	// first. Print mode goes before help/version as defence in depth. Help and
	// version only count at args[0], so a later help token cannot reach the
	// passthrough on its own. The order still means that if that check ever
	// widens to scan argv, `-p x --help` keeps its permission mode. A run that
	// selects both, such as `-v -p hi`, gets the print posture.
	case IsClaudeSubcommandCall(args):
		return PostureClaudePassthrough, args, nil
	case IsClaudePrintMode(args, stdoutTerminal):
		return PostureClaudePrint, PrintArgs(p, args), nil
	case IsClaudeHelpOrVersion(args):
		return PostureClaudePassthrough, args, nil
	default:
		return PostureClaudeBuilder, BuilderArgs(p, args), nil
	}
}

// EmitBanner writes the informational launch line for b's posture. Always to
// the caller's writer — `forgectl launch` passes stderr, so a piped stdout
// stays byte-clean.
//
// Codex gets a banner for the same reason Claude does, through a different
// writer: it has no equivalent of the Claude agents banner, so without this a
// Codex launch would leave no record of the argv it ran with — including the
// approval and sandbox posture, which is the part worth auditing.
//
// The builder and print paths stay silent because an operator scripts against
// them, and the passthroughs (agents scripting, subcommands, help, version)
// because they must reach the harness byte-clean with no injection and no
// banner.
// An unrecognised posture banners rather than falling through silently. A
// posture added to selectPosture but forgotten here would otherwise suppress
// the only pre-session record of the argv — including
// --allow-dangerously-skip-permissions — and suppression is invisible, whereas
// an unwanted banner on stderr is obvious the first time anyone runs it.
// Failing toward visibility keeps the omission loud and costs nothing on
// stdout. allPostures pins the known set, so the default should stay dead.
func EmitBanner(w io.Writer, b BuiltInvocation) {
	switch b.Posture {
	case PostureClaudeBuilder, PostureAgentsPassthrough, PostureClaudePassthrough, PostureClaudePrint, PostureAgyPassthrough, PostureAgyPrint, PostureCustomPassthrough, PostureCustomPrint:
	case PostureClaudeSession, PostureClaudeAgents:
		Banner(w, b.Invocation.Args)
	case PostureCodexSession, PostureCodexExec, PosturePiSession, PosturePiArgs, PostureAgySession, PostureAgyArgs, PostureCustomSession:
		HarnessBanner(w, b.Invocation.Harness, b.Invocation.Args)
	default:
		HarnessBanner(w, b.Invocation.Harness, b.Invocation.Args)
	}
}

// allPostures is every posture selectPosture can return. It exists so a test
// can prove EmitBanner classifies each one explicitly — adding a Posture
// constant without adding it here fails that test rather than silently landing
// in EmitBanner's default.
var allPostures = []Posture{
	PostureClaudeSession,
	PostureClaudeBuilder,
	PostureClaudeAgents,
	PostureAgentsPassthrough,
	PostureClaudePassthrough,
	PostureClaudePrint,
	PostureCodexSession,
	PostureCodexExec,
	PosturePiSession,
	PosturePiArgs,
	PostureAgySession,
	PostureAgyArgs,
	PostureAgyPassthrough,
	PostureAgyPrint,
	PostureCustomSession,
	PostureCustomPassthrough,
	PostureCustomPrint,
}

// ResolveBinary resolves a harness binary and reports which layer chose it, in
// the same env-over-config-over-PATH order — and with the same validation and
// error text — as the path-only wrappers below, which delegate here.
// One resolution path is the point: ten call sites across the repo resolve a
// harness binary, and a second implementation that drifted would leave two of
// them running different binaries with no error anywhere.
// An unknown harness is refused rather than falling through to the Claude
// ladder. A silent fallback would read the Claude env var and config key for a
// harness nobody asked for and stamp a claude-* provenance on the result — a
// Source that agrees with how Path was chosen while disagreeing with what was
// requested, which is precisely the lie the surface policy would then gate on.
// Unreachable through BuildInvocation (Profile.Validate refuses first), but this
// is exported for a second consumer whose own policy wrapper calls it directly.
func ResolveBinary(harness string, defaults config.LaunchDefaults) (ResolvedBinary, error) {
	switch harness {
	case "claude":
		return resolveLayered(layered{
			envKey:      "FORGECTL_CLAUDE_BIN",
			envSource:   BinaryClaudeEnv,
			configPath:  defaults.BinaryPath,
			configTrust: defaults.BinaryFileError("claude"),
			configLabel: "[launch.defaults] binary_path",
			configSrc:   BinaryClaudeConfig,
			name:        "claude",
		})
	case "codex":
		return resolveLayered(layered{
			envKey:      "FORGECTL_CODEX_BIN",
			envSource:   BinaryCodexEnv,
			configPath:  defaults.CodexBinaryPath,
			configTrust: defaults.BinaryFileError("codex"),
			configLabel: "[launch.defaults] codex_binary_path",
			configSrc:   BinaryCodexConfig,
			name:        "codex",
		})
	case "pi":
		return resolveLayered(layered{
			envKey:      "FORGECTL_PI_BIN",
			envSource:   BinaryPiEnv,
			configPath:  defaults.PiBinaryPath,
			configTrust: defaults.BinaryFileError("pi"),
			configLabel: "[launch.defaults] pi_binary_path",
			configSrc:   BinaryPiConfig,
			name:        "pi",
		})
	case "agy":
		return resolveLayered(layered{
			envKey:      "FORGECTL_AGY_BIN",
			envSource:   BinaryAgyEnv,
			configPath:  defaults.AgyBinaryPath,
			configTrust: defaults.BinaryFileError("agy"),
			configLabel: "[launch.defaults] agy_binary_path",
			configSrc:   BinaryAgyConfig,
			name:        "agy",
		})
	default:
		return ResolvedBinary{}, fmt.Errorf("unsupported launch harness %s: want claude, codex, pi, or agy", termsafe.QuoteArgMax(harness, 0))
	}
}

// cloneStrings returns a copy with no shared backing array, and nil for an
// empty input so a built invocation does not carry an empty-but-non-nil slice
// where the old code carried nil.
func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}

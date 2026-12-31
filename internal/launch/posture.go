package launch

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Posture strictness, as data (forgectl#1043). Each table lists a field's
// known values strictest first; values on one line of a table are equally
// strict. A value missing from its table is unknown: Profile.Validate refuses
// it, and nothing here ranks it.

// postureRank is one field's strictness order.
type postureRank struct {
	field  string
	levels [][]string
}

var (
	// claudePermissionRank is Claude Code's --permission-mode, measured on
	// 2.1.289: its help lists acceptEdits, auto, bypassPermissions, manual,
	// dontAsk and plan; `default` is still accepted, and both it and `manual`
	// start the session in default mode.
	claudePermissionRank = postureRank{"permission_mode", [][]string{
		{"plan"},
		{"default", "manual"},
		{"acceptEdits"},
		{"auto"},
		{"dontAsk"},
		{"bypassPermissions"},
	}}
	// codexSandboxRank is Codex's --sandbox.
	codexSandboxRank = postureRank{"Codex sandbox", [][]string{
		{"read-only"},
		{"workspace-write"},
		{"danger-full-access"},
	}}
	// codexApprovalRank is Codex's --ask-for-approval. Codex 0.160.0 accepts
	// only on-request and never; untrusted is kept for older releases, which
	// accepted it, and a newer Codex refuses it at launch.
	codexApprovalRank = postureRank{"Codex approval_policy", [][]string{
		{"untrusted"},
		{"on-request"},
		{"never"},
	}}
)

// level returns v's rank, 0 the strictest, and whether v is known.
func (r postureRank) level(v string) (int, bool) {
	for i, vs := range r.levels {
		if slices.Contains(vs, v) {
			return i, true
		}
	}
	return 0, false
}

// known lists every value r ranks, strictest first.
func (r postureRank) known() []string {
	var out []string
	for _, vs := range r.levels {
		out = append(out, vs...)
	}
	return out
}

// check refuses a value r does not rank.
func (r postureRank) check(v string) error {
	if _, ok := r.level(v); !ok {
		return fmt.Errorf("unsupported %s %s: want one of %s", r.field, termsafe.QuoteArgMax(v, 0), strings.Join(r.known(), ", "))
	}
	return nil
}

// atMost reports whether v is known and no looser than limit.
func (r postureRank) atMost(v, limit string) bool {
	lv, ok := r.level(v)
	ll, lok := r.level(limit)
	return ok && lok && lv <= ll
}

// stricter returns the stricter of a and b. When either is unranked it
// returns "" with an error naming it, so the result is unusable without the
// error: an unranked value can never win, and neither can its partner by
// default.
func (r postureRank) stricter(a, b string) (string, error) {
	if err := r.check(a); err != nil {
		return "", err
	}
	if err := r.check(b); err != nil {
		return "", err
	}
	la, _ := r.level(a)
	lb, _ := r.level(b)
	if lb < la {
		return b, nil
	}
	return a, nil
}

// The built-in worker posture. A claude worker runs in auto: its tool calls
// go to Claude Code's classifier instead of a prompt nobody watches, and its
// --settings carry autoMode.classifyAllShell so every shell command does,
// the operator's allow rules included (workerClaudeSettings; ADR-0010,
// 2026-12-18 amendment). Separate from the floor caps in invocation.go, which
// they must never exceed (TestWorkerDefaultsWithinCaps).
const (
	workerDefaultPermissionMode = "auto"
	workerDefaultSandbox        = "workspace-write"
	workerDefaultApproval       = "on-request"
)

// Sources of a worker posture value, as the --dry-run preview names them.
const (
	// PostureFromDefault is the built-in worker value ([launch.worker] unset).
	PostureFromDefault = "default"
	// PostureFromWorker is the [launch.worker] value.
	PostureFromWorker = "launch.worker"
	// PostureFromRepo is the matched project block's value, which won because
	// it is stricter.
	PostureFromRepo = "repo-profile"
	// PostureFromLauncher is the launching session's permission mode
	// (--inherit-mode): it capped the value from every other source, or, with
	// [launch.worker] inherit_launcher_mode, replaced the built-in value.
	PostureFromLauncher = "launcher"
	// PostureFromReadOnly is the read-only launch's cap (`surface launch
	// --read-only`), which lowered the value from every other source.
	PostureFromReadOnly = "read-only"
)

// launcherModeCap is the loosest mode a launcher's mode passes to a worker.
// A launcher in dontAsk or bypassPermissions launches auto workers: the
// worker floor refuses anything looser (applyWorkerFloor), and inheriting a
// mode must never be the way past it.
const launcherModeCap = "auto"

// ErrInheritConflict refuses [launch.worker] with both inherit_launcher_mode
// and permission_mode: a worker takes its mode from one of them. The text
// names the fix, because an operator who already had permission_mode and
// added the opt-in has every worker launch refused until they pick one.
var ErrInheritConflict = errors.New("[launch.worker] sets both inherit_launcher_mode and permission_mode: remove permission_mode (the worker then takes the launcher's mode, up to auto), or set inherit_launcher_mode = false")

// CheckLauncherMode refuses a launcher mode Claude Code does not have.
func CheckLauncherMode(mode string) error {
	return claudePermissionRank.check(mode)
}

// inheritedMode is the mode a launcher in mode passes on: itself, capped at
// launcherModeCap.
func inheritedMode(mode string) (string, error) {
	return claudePermissionRank.stricter(mode, launcherModeCap)
}

// PostureValue is one resolved worker posture field and where it came from.
type PostureValue struct {
	Field  string
	Value  string
	Source string
}

// applyWorkerProfile sets p's posture to the worker's: for each field, the
// worker profile's value ([launch.worker], else the built-in worker value),
// or the stricter of that and the matched project block's own value when the
// block sets one. [launch.defaults] does not bind a worker: it is the
// operator's interactive posture, and its built-in plan would leave every
// worker unable to write. The worker floor caps the result afterwards.
//
// Every [launch.worker] field is checked whatever the harness, so a typo in
// one fails now rather than when the harness flips. A project block's field
// is read only for the harness that takes it, so a codex value in a claude
// repo's block cannot refuse a claude worker.
//
// The notes name each explicit [launch.defaults] value stricter than what the
// worker gets: an operator who set defaults to plan expecting read-only
// workers is told, at launch, that workers no longer read it.
//
// The returned values name each field the harness takes, with its source. The
// floor afterwards refuses rather than lowers, so they are the final posture.
//
// launcherMode, when set, is the launching session's permission mode. A
// claude worker's mode, whatever its source, is capped at it: a launcher in
// plan never starts a worker looser than plan, even under an explicit
// [launch.worker] value. By default it only tightens. The value is the
// caller's claim, and nothing can check it (Claude Code exposes no live
// mode), so a claim raises a worker only when the operator opted in with
// [launch.worker] inherit_launcher_mode = true: the worker then takes the
// launcher's mode, capped at auto, in place of the built-in value. A codex or
// pi worker ignores it, with a note.
func applyWorkerProfile(p Profile, lc config.LaunchConfig, proj *config.LaunchProject, launcherMode string) (Profile, []PostureValue, []string, error) {
	w := lc.Worker
	if w.InheritLauncherMode && w.PermissionMode != "" {
		return Profile{}, nil, nil, ErrInheritConflict
	}
	wpm := firstNonEmpty(w.PermissionMode, workerDefaultPermissionMode)
	var inherited string
	if launcherMode != "" && p.Harness == "claude" {
		var err error
		if inherited, err = inheritedMode(launcherMode); err != nil {
			return Profile{}, nil, nil, fmt.Errorf("launcher mode: %w", err)
		}
		if w.InheritLauncherMode {
			wpm = inherited
		}
	}
	wsb := firstNonEmpty(w.Sandbox, workerDefaultSandbox)
	wap := firstNonEmpty(w.ApprovalPolicy, workerDefaultApproval)
	for _, c := range []struct {
		r postureRank
		v string
	}{{claudePermissionRank, wpm}, {codexSandboxRank, wsb}, {codexApprovalRank, wap}} {
		if err := c.r.check(c.v); err != nil {
			return Profile{}, nil, nil, fmt.Errorf("[launch.worker]: %w", err)
		}
	}
	var pm, sb, ap string
	if proj != nil {
		pm, sb, ap = proj.PermissionMode, proj.Sandbox, proj.ApprovalPolicy
	}
	var values []PostureValue
	// pick takes the stricter of the worker and project values. On a tie the
	// worker side wins, as stricter returns its first argument.
	pick := func(r postureRank, field, set, worker, project string) (string, error) {
		got, err := r.stricter(worker, firstNonEmpty(project, worker))
		if err != nil {
			return "", err
		}
		source := PostureFromDefault
		switch {
		case set != "":
			source = PostureFromWorker
		case field == "permission_mode" && inherited != "" && w.InheritLauncherMode:
			source = PostureFromLauncher
		}
		if project != "" && got == project && got != worker {
			source = PostureFromRepo
		}
		// The launcher's mode is a ceiling over every source, the repo's
		// included. On a tie the value already chosen keeps its source.
		if inherited != "" && field == "permission_mode" {
			capped, err := r.stricter(got, inherited)
			if err != nil {
				return "", err
			}
			if capped != got {
				got, source = capped, PostureFromLauncher
			}
		}
		values = append(values, PostureValue{Field: field, Value: got, Source: source})
		return got, nil
	}
	var notes []string
	if launcherMode != "" && p.Harness != "claude" {
		notes = append(notes, fmt.Sprintf("--inherit-mode applies to claude workers only; this %s worker keeps its own posture", p.Harness))
	}
	// The opt-in does nothing without the flag, and nothing else would say
	// so: a coordinator that never passes --inherit-mode gets the built-in
	// value. With the opt-in on, any caller that passes --inherit-mode auto
	// gets an auto worker, a sub-worker launched by a worker included.
	if launcherMode == "" && w.InheritLauncherMode && p.Harness == "claude" {
		notes = append(notes, "[launch.worker] inherit_launcher_mode is on, but no --inherit-mode was given, so this worker gets the built-in "+
			workerDefaultPermissionMode+"; a launch passing --inherit-mode <mode> gets that mode, up to auto")
	}
	note := func(r postureRank, field, defaults, got string) {
		if defaults == "" {
			return
		}
		// Strictly stricter by rank: default and manual share a level, and a
		// tie is no change for the operator to hear about.
		if r.atMost(defaults, got) && !r.atMost(got, defaults) {
			notes = append(notes, fmt.Sprintf("[launch.defaults] %s = %q is stricter than the worker's %q, and does not bind workers; set [launch.worker] %s to keep it",
				field, defaults, got, field))
		}
	}
	var err error
	switch p.Harness {
	case "claude":
		if p.PermissionMode, err = pick(claudePermissionRank, "permission_mode", w.PermissionMode, wpm, pm); err == nil {
			note(claudePermissionRank, "permission_mode", lc.Defaults.PermissionMode, p.PermissionMode)
		}
	case "codex":
		if p.Sandbox, err = pick(codexSandboxRank, "sandbox", w.Sandbox, wsb, sb); err == nil {
			p.ApprovalPolicy, err = pick(codexApprovalRank, "approval_policy", w.ApprovalPolicy, wap, ap)
		}
		if err == nil {
			note(codexSandboxRank, "sandbox", lc.Defaults.Sandbox, p.Sandbox)
			note(codexApprovalRank, "approval_policy", lc.Defaults.ApprovalPolicy, p.ApprovalPolicy)
		}
	}
	if err != nil {
		return Profile{}, nil, nil, fmt.Errorf("worker profile: %w", err)
	}
	return p, values, notes, nil
}

// WorkerPosture is the posture a worker launched in a directory gets, for
// display by `forgectl launch which` (forgectl#1125).
type WorkerPosture struct {
	// Harness is the worker's harness: the launch profile's, as no --harness
	// override is known here.
	Harness string
	// Values names each posture field the harness takes, with its source. A pi
	// worker has none.
	Values []PostureValue
	// Notes are the [launch.defaults] values that no longer bind a worker.
	Notes []string
	// Refused is the worker floor's (or the worker profile's) refusal, or ""
	// when a worker may start with this posture.
	Refused string
	// Settings is the [launch.worker] settings file a claude worker merges
	// into its --settings, as configured, or "" for none. A file the launch
	// would refuse is reported in Refused.
	Settings string
	// Tools is the [launch.worker] tools allowlist a claude worker gets as
	// --tools, as configured, or nil for every built-in tool. A list the
	// launch would refuse is reported in Refused.
	Tools []string
}

// ResolveWorkerPosture resolves the worker posture for cwd through the same
// path a worker launch takes: the matched profile, then applyWorkerProfile,
// then applyWorkerFloor. A posture the floor refuses is reported in Refused,
// not as an error, so a display surface can still show it; the error is only
// a profile that cannot resolve at all (ErrHomeUnresolved).
func ResolveWorkerPosture(lc config.LaunchConfig, cwd string) (WorkerPosture, error) {
	p, proj, err := resolveMatched(lc, cwd, os.UserHomeDir)
	if err != nil {
		return WorkerPosture{}, err
	}
	return workerPosture(p, lc, proj), nil
}

// DefaultWorkerPosture is the worker posture with no project block matched,
// for `forgectl config`, which shows no directory's profile. Home is not
// needed: no posture field is a path.
func DefaultWorkerPosture(lc config.LaunchConfig) WorkerPosture {
	return workerPosture(defaultsProfile(lc.Defaults, ""), lc, nil)
}

func workerPosture(p Profile, lc config.LaunchConfig, proj *config.LaunchProject) WorkerPosture {
	w := WorkerPosture{Harness: p.Harness}
	orig := p
	p, values, notes, err := applyWorkerProfile(p, lc, proj, "")
	if errors.Is(err, ErrInheritConflict) {
		// Still show what the worker would get from permission_mode, so the
		// preview stays readable while it names the conflict to fix.
		w.Refused = err.Error()
		alt := lc
		alt.Worker.InheritLauncherMode = false
		if _, values, notes, aerr := applyWorkerProfile(orig, alt, proj, ""); aerr == nil {
			w.Values, w.Notes = values, notes
		}
		return w
	}
	if err != nil {
		w.Refused = err.Error()
		return w
	}
	w.Values, w.Notes = values, notes
	if _, err := applyWorkerFloor(p); err != nil {
		w.Refused = err.Error()
		return w
	}
	if p.Harness == "claude" && lc.Worker.Settings != "" {
		w.Settings = lc.Worker.Settings
		if _, err := readWorkerSettingsFor(lc.Worker.Settings, os.UserHomeDir); err != nil {
			w.Refused = err.Error()
		}
	}
	if p.Harness == "claude" && lc.Worker.Tools != nil {
		w.Tools = lc.Worker.Tools
		if _, err := workerToolsArg(lc.Worker.Tools); err != nil && w.Refused == "" {
			w.Refused = err.Error()
		}
	}
	return w
}

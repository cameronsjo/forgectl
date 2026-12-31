package cli

import (
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/bless"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/quarantine"
	"github.com/cameronsjo/forgectl/internal/step"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/workflow"
)

// verifierFactory builds the Verifier the run and verify paths consult. It is a
// package-level var purely as a TEST SEAM — tests swap it for a spy or a fake;
// it is never user-configurable (the trust it roots on is the compiled-in
// anchor). Production always returns the real user-presence verifier.
var verifierFactory = func() workflow.Verifier { return bless.NewVerifier() }

// workflowAliases maps each canonical workflow subcommand to its accepted
// aliases — migrated here from forgive.WorkflowAliases at conversion. The
// `flow` group shorthand is a GroupAlias on the manifest. Separate var for
// the same initialization-cycle reason as yAliases.
var workflowAliases = map[string][]string{
	"run": {"r"},
}

// workflowModule declares the workflow engine core module (ADR-0005): owns
// the [workflow] config section. It contributes no Steps itself — the engine
// owns the builtins directly; modules contribute through NewRegistry. A
// constructor rather than a var: its run command aggregates every module's
// Steps via allModules(), and a package-level var would close that loop into
// an initialization cycle (var → constructor → stepContributions →
// allModules → var); a function-only cycle is legal.
func workflowModule() module.Manifest {
	return module.Manifest{
		Name:         "workflow",
		Tier:         module.TierCore,
		ConfigKey:    "workflow",
		GroupAliases: []string{"flow"},
		SubAliases:   workflowAliases,
		New:          newWorkflowCmd,
		Steps: func(deps module.Deps) step.Registry {
			return quarantine.Steps(deps.Cfg.Workflow.StripGlobs)
		},
	}
}

// stepContributions aggregates every module's data-plane step contribution
// for workflow.NewRegistry. Each module's registry is passed separately so
// NewRegistry can name cross-module collisions, never last-wins them.
func stepContributions(deps module.Deps) []step.Registry {
	var out []step.Registry
	for _, m := range allModules() {
		if m.Steps != nil {
			out = append(out, m.Steps(deps))
		}
	}
	return out
}

// newWorkflowCmd builds the `workflow` parent command (alias `flow`). Verbs
// are attached as subcommands: `run` executes a workflow file, `list` shows
// the built-in names only (not user workflows). Mirrors newLaunchCmd's
// parent/subcommand shape.
func newWorkflowCmd(deps module.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "workflow",
		Aliases: []string{"flow"},
		Short:   "Run declarative workflows composing forgectl's other verbs",
		Long: `workflow parses a TOML step list and executes it against the local
toolset (git, claude, herdr-core) — orchestration as data, not one-off scripts.

  forgectl workflow run <name>              run a workflow by name
  forgectl workflow run <name> --dry-run    print the resolved plan, run nothing
  forgectl workflow run <name> --resume     resume the last run from its first
                                            incomplete step
  forgectl workflow status <name>           show the last run's checkpoint state
  forgectl workflow list                    show the built-in workflow names

Workflow files live in <config-dir>/workflows/<name>.workflow.toml — the same
base as config.toml (macOS: ~/Library/Application Support/forgectl, Linux:
$XDG_CONFIG_HOME/forgectl, which defaults to ~/.config/forgectl) — or fall
back to a shipped built-in of the same name.

--dry-run prints every step's fields in full, a run step's args included: it
is the review of a file you are about to trust, so it hides nothing the file
would run. A real run's logs and errors show a run step's args as flag names
only. Keep credentials out of a workflow's args, and out of a dry run's
captured output.`,
	}
	cmd.AddCommand(
		newWorkflowRunCmd(deps),
		newWorkflowStatusCmd(),
		newWorkflowListCmd(),
		newWorkflowBlessCmd(deps),
		newWorkflowVerifyCmd(),
		newWorkflowTrustCmd(deps),
	)
	applyAliases(cmd, workflowAliases)
	return cmd
}

// newWorkflowRunCmd builds `forgectl workflow run <name> [--dry-run]
// [--param k=v]...`.
func newWorkflowRunCmd(deps module.Deps) *cobra.Command {
	var dryRun bool
	var resume bool
	var rawParams []string

	cmd := &cobra.Command{
		Use:   "run <name>",
		Short: "Run a workflow by name",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			var runErr error // read by the deferred OSC 7501 outcome report

			if dryRun && resume {
				return fmt.Errorf("--dry-run and --resume are mutually exclusive: dry-run plans without running, resume continues a real run")
			}

			params, err := parseParams(rawParams)
			if err != nil {
				return err
			}

			// Read the workflow bytes exactly ONCE, verify that buffer, and
			// parse the SAME buffer — no re-read between check and use closes
			// TOCTOU by construction (ADR-0006). Built-ins are compiled into
			// the trust surface and dry-run executes nothing, so both skip the
			// blessing gate deliberately.
			src, err := workflow.Load(name)
			if err != nil {
				return err
			}
			if !src.Builtin && !dryRun {
				if err := verifierFactory().Verify(src.Path, src.Data); err != nil {
					return fmt.Errorf("workflow %q: %w", name, err)
				}
			}
			wf, err := workflow.Parse(src.Data)
			if err != nil {
				return err
			}

			// One merged registry serves BOTH BuildPlan and the Executor —
			// the plan-time deferral of a module verb's exports (launch's
			// ${review}) and run-time dispatch can't drift (ADR-0005).
			registry, err := workflow.NewRegistry(stepContributions(deps)...)
			if err != nil {
				return err
			}

			plan, err := workflow.BuildPlan(wf, params, registry)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if dryRun {
				printPlan(out, plan)
				return nil
			}

			// Serialize concurrent runs of the SAME workflow: the run-state
			// sidecar is a single file rewritten in full after each step, so two
			// overlapping runs would clobber each other's checkpoints (run B's
			// step-0 write landing after run A's step-2 regresses the file, so a
			// later --resume silently re-executes steps A already ran). An advisory
			// lock held for the whole run makes a second concurrent invocation fail
			// fast rather than interleave. dry-run took its early return above, so
			// it never contends. Acquired before any state read/write.
			slog.Debug("Preparing to acquire workflow execution lock.", "workflow", name)
			lock, err := workflow.AcquireRunLock(name)
			if err != nil {
				return err
			}
			defer lock.Release()

			wctx := workflow.NewContext(nil)
			for k, v := range params {
				wctx.Set(k, v)
			}

			opts, err := resumeOptions(out, name, src.Data, plan, registry, resume)
			if err != nil {
				return err
			}
			if opts == nil {
				// A no-op resume of an already-complete run: nothing to execute.
				return nil
			}

			// Report progress over OSC 7501 (a no-op unless stderr is a terminal
			// and this is not a worker pane). The deferred mapping reads the
			// returned error, so Done is decided only after ClearState returns.
			status := newProgramStatus()
			stopSignals := reportOnSignal(status, plan.Name)
			defer stopSignals()
			finished := false // false at the deferred report means a panic is unwinding
			defer func() { reportOutcome(status, plan.Name, runErr, finished) }()
			opts = append(opts, workflow.WithProgress(func(i, n int, uses string) {
				status.Working(fmt.Sprintf("%s %d/%d %s", plan.Name, i, n, uses), 100*(i-1)/n)
			}))

			exe := workflow.NewExecutor(deps.Runner, registry, opts...)
			if runErr = exe.Run(cmd.Context(), plan, wctx); runErr != nil {
				return runErr
			}

			// A fully successful run needs no checkpoint — clear it so the next
			// run starts clean and `status` reflects reality.
			if runErr = workflow.ClearState(name); runErr != nil {
				return runErr
			}
			fmt.Fprintf(out, "workflow %q completed\n", plan.Name)
			finished = true
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the resolved plan without running any step")
	cmd.Flags().BoolVar(&resume, "resume", false, "resume the last run from its first incomplete step")
	cmd.Flags().StringArrayVar(&rawParams, "param", nil, "workflow param as key=value (repeatable)")
	return cmd
}

// resumeOptions decides how a run is executed and returns the Executor options
// that carry that decision. For a fresh run it returns a WithRecorder that
// checkpoints every step. For a resume it validates the saved state (present,
// same definition, no checkpointed-export dependency) and returns
// WithResumeFrom + a resume Recorder. A nil slice with a nil error is the
// deliberate "already complete — nothing to do" signal the caller returns on.
func resumeOptions(out io.Writer, name string, data []byte, plan workflow.Plan, registry step.Registry, resume bool) ([]workflow.Option, error) {
	now := time.Now()
	defHash := workflow.DefinitionHash(data)

	if !resume {
		slog.Debug("Preparing fresh workflow run (no resume).", "workflow", name)
		// Clear any prior run's sidecar before this fresh run begins. The recorder
		// does not persist until a step succeeds, so without this a fresh run that
		// fails at step 0 would leave the PREVIOUS run's checkpoints in place and a
		// later --resume could skip steps that never ran this time. Safe here: the
		// caller holds the run lock before calling resumeOptions.
		if err := workflow.ClearState(name); err != nil {
			return nil, err
		}
		recorder := workflow.NewStateRecorder(name, workflow.NewRunID(now), defHash, now)
		return []workflow.Option{workflow.WithRecorder(recorder)}, nil
	}

	slog.Debug("Preparing to resume workflow run.", "workflow", name)
	prior, ok, err := workflow.LoadState(name)
	if err != nil {
		return nil, err
	}
	if !ok {
		slog.Warn("Resume requested but no saved run state found.", "workflow", name)
		return nil, fmt.Errorf("workflow %q has no saved run state to resume — run it without --resume first", name)
	}
	if prior.DefinitionHash != defHash {
		slog.Warn("Resume refused due to definition change.", "workflow", name, "priorHash", prior.DefinitionHash, "currentHash", defHash)
		return nil, fmt.Errorf("workflow %q changed since its checkpointed run — run it fresh (without --resume); a resume never replays across an edited definition", name)
	}
	slog.Debug("Definition hash validation passed.", "workflow", name, "hash", defHash)

	resumeFrom := workflow.ResumeFrom(prior, plan)
	if resumeFrom >= len(plan.Steps) {
		slog.Debug("All steps already complete; clearing state.", "workflow", name, "stepsCompleted", len(prior.Steps))
		if err := workflow.ClearState(name); err != nil {
			return nil, err
		}
		fmt.Fprintf(out, "workflow %q is already complete — nothing to resume\n", name)
		return nil, nil
	}

	// Refuse rather than reconstruct a checkpointed step's ephemeral export from
	// the unsigned sidecar — that would let an attacker-writable state file feed
	// a blessing-guarded field. The user runs fresh instead (which is also the
	// only correct thing when the export was a torn-down sandbox).
	if exp, idx, missing := workflow.MissingResumeExport(plan, resumeFrom, registry); missing {
		slog.Warn("Resume refused due to missing export dependency.", "workflow", name, "export", exp, "stepIndex", idx+1)
		return nil, fmt.Errorf("workflow %q cannot be resumed: step %d needs ${%s} from an earlier checkpointed step, and a step's outputs cannot be reconstructed on resume — run it fresh (without --resume)", name, idx+1, exp)
	}
	slog.Debug("Export validation passed.", "workflow", name, "resumeFrom", resumeFrom)

	recorder := workflow.NewResumeRecorder(prior, resumeFrom, now)
	slog.Info("Resume checkpoint validation complete.", "workflow", name, "resumingFromStep", resumeFrom+1, "totalSteps", len(plan.Steps))
	fmt.Fprintf(out, "resuming workflow %q from step %d of %d\n", name, resumeFrom+1, len(plan.Steps))
	return []workflow.Option{workflow.WithResumeFrom(resumeFrom), workflow.WithRecorder(recorder)}, nil
}

// newWorkflowListCmd builds `forgectl workflow list` — a stub that shows the
// embedded built-in workflow names. Listing user-directory workflows is a
// follow-on (the spike ships one built-in, clean-room-review).
// workflowListRowJSON is the --json wire shape for one `workflow list` row —
// one field, matching the one name the human table prints per line.
type workflowListRowJSON struct {
	Name string `json:"name"`
}

// buildWorkflowListJSON converts sorted workflow names into the --json row
// shape. Never returns nil: an empty slice in produces an empty (non-nil)
// slice out, so the encoder emits [] rather than null.
func buildWorkflowListJSON(names []string) []workflowListRowJSON {
	rows := make([]workflowListRowJSON, 0, len(names))
	for _, n := range names {
		rows = append(rows, workflowListRowJSON{Name: n})
	}
	return rows
}

func newWorkflowListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the built-in workflow names",
		RunE: func(cmd *cobra.Command, _ []string) error {
			names, err := workflow.ListBuiltins()
			if err != nil {
				return err
			}
			sort.Strings(names)
			out := cmd.OutOrStdout()
			if asJSON {
				enc := termsafe.JSONEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(buildWorkflowListJSON(names))
			}
			if len(names) == 0 {
				fmt.Fprintln(out, "no built-in workflows")
				return nil
			}
			for _, n := range names {
				fmt.Fprintln(out, n)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `emit [{"name":...}] to stdout`)
	return cmd
}

// workflowStatusStepJSON is the --json wire shape for one checkpointed step.
type workflowStatusStepJSON struct {
	Index       int    `json:"index"`
	Uses        string `json:"uses"`
	CompletedAt string `json:"completed_at"`
}

// workflowStatusJSON is the --json wire shape for `workflow status`. HasState
// distinguishes "no saved run" from a zero-value run — the same information
// the human path's early-return sentence carries. Steps is never nil, so an
// empty run encodes [] rather than null; Note carries the definition-changed
// or load-error sentence when one applies, "" otherwise (present unconditionally
// so the key set never depends on which branch ran).
type workflowStatusJSON struct {
	Name      string                   `json:"name"`
	HasState  bool                     `json:"has_state"`
	RunID     string                   `json:"run_id"`
	StartedAt string                   `json:"started_at"`
	UpdatedAt string                   `json:"updated_at"`
	Steps     []workflowStatusStepJSON `json:"steps"`
	Note      string                   `json:"note"`
}

// newWorkflowStatusCmd builds `forgectl workflow status <name>`: a read-only
// view of the last run's per-step checkpoint state (what `--resume` would skip).
// It touches no trust chain and prompts for nothing — it only reads the local
// run-state sidecar.
func newWorkflowStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status <name>",
		Short: "Show the last run's per-step checkpoint state",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Every value this report interpolates is untrusted, and the sidecar
			// is the sharper half: ADR-0006/0007's threat model treats it as
			// attacker-writable (resumeOptions refuses to reconstruct an export
			// from it for exactly that reason), so its workflow name, run id,
			// timestamps and step verbs are third-party strings printed to a
			// terminal. The argv name goes through the same boundary rather than
			// being trusted for being typed — one rule for the whole renderer is
			// what keeps the next field added here from being the exception.
			// Under --json the termsafe seam is termsafe.JSONEncoder instead, so
			// the raw (unescaped) strings go straight into the payload built below.
			name := safeLabel(args[0])
			out := cmd.OutOrStdout()

			state, ok, err := workflow.LoadState(args[0])
			if err != nil {
				return err
			}
			if !ok {
				if asJSON {
					enc := termsafe.JSONEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(workflowStatusJSON{Name: args[0], Steps: []workflowStatusStepJSON{}})
				}
				fmt.Fprintf(out, "%s: no saved run state (never run, or last run completed cleanly)\n", name)
				return nil
			}

			note := workflowStatusNote(args[0], name, state)

			if asJSON {
				steps := make([]workflowStatusStepJSON, 0, len(state.Steps))
				for _, s := range state.Steps {
					steps = append(steps, workflowStatusStepJSON{Index: s.Index, Uses: s.Uses, CompletedAt: s.CompletedAt})
				}
				enc := termsafe.JSONEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(workflowStatusJSON{
					Name:      state.Workflow,
					HasState:  true,
					RunID:     state.RunID,
					StartedAt: state.StartedAt,
					UpdatedAt: state.UpdatedAt,
					Steps:     steps,
					Note:      note,
				})
			}

			_, _ = fmt.Fprintf(out, "%s — run %s\n", safeLabel(state.Workflow), safeLabel(state.RunID))
			_, _ = fmt.Fprintf(out, "  started: %s\n", safeLabel(state.StartedAt))
			_, _ = fmt.Fprintf(out, "  updated: %s\n", safeLabel(state.UpdatedAt))
			if len(state.Steps) == 0 {
				fmt.Fprintln(out, "  no steps checkpointed complete")
			} else {
				fmt.Fprintf(out, "  %d step(s) complete:\n", len(state.Steps))
				for _, s := range state.Steps {
					_, _ = fmt.Fprintf(out, "    %d. %-10s done %s\n", s.Index+1, termsafe.SafeLineMax(s.Uses, termsafe.ArgEchoMaxRunes), safeLabel(s.CompletedAt))
				}
			}

			// The note line below is note-shaped output that deliberately does
			// NOT route through renderDegradationNotes (#291). That sink writes
			// to stderr, because its callers all have a --json stdout to keep
			// clean; this is body text of the human report and belongs on
			// stdout with the rest of it. What it must share with the shared
			// sink is the termsafe boundary, and it does.
			if note != "" {
				_, _ = fmt.Fprintf(out, "  note: %s\n", safeText(note))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false,
		`emit {"name":...,"has_state":...,"run_id":...,"started_at":...,"updated_at":...,"steps":[...],"note":...} to stdout`)
	return cmd
}

// workflowStatusNote computes the drifted-definition or load-error sentence
// `workflow status` appends after the checkpoint list, shared by the human
// and --json renderings so the two surfaces cannot drift on when a note
// applies. Returns "" when neither condition holds.
//
// If the definition changed since this run, --resume will refuse it (a
// resume never replays across an edited file) — say so up front. The hash
// covers the WHOLE file, so any byte change invalidates every checkpoint,
// not just the edited step.
func workflowStatusNote(rawName, safeName string, state workflow.RunState) string {
	src, err := workflow.Load(rawName)
	if err != nil {
		// The current definition is missing or unreadable — --resume can't
		// proceed without it, so say so rather than silently dropping the
		// error and implying a clean resume is available. The error text is
		// escaped through termsafe.Error rather than SafeLine so that a
		// wrapped *os.PathError cannot reinsert the raw path its own Error
		// method would print. The result is already terminal-safe, so both
		// the human and --json callers use it as-is with no further escaping.
		return fmt.Sprintf("could not load the current definition of %s (%s) — resume is unavailable until it loads", safeName, safeText(termsafe.Error(err).Error()))
	}
	if workflow.DefinitionHash(src.Data) != state.DefinitionHash {
		return fmt.Sprintf("%s has changed since this run (any edit to the file invalidates every checkpoint) — resume will be refused; run it fresh", safeName)
	}
	return ""
}

// parseParams turns repeatable --param key=value flags into a map. A
// malformed entry (no "=") is a usage error, not a silent skip.
func parseParams(raw []string) (map[string]string, error) {
	out := make(map[string]string, len(raw))
	for _, p := range raw {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid --param %q: want key=value", p)
		}
		out[k] = v
	}
	return out, nil
}

// printPlan renders a resolved Plan for --dry-run: the step sequence a user
// reviews before trusting a workflow, with zero side effects.
//
// A run step's args print in full, unlike every Runner rendering, which shows
// them as flag names only (exec.WithOpaqueArgs, #749). That is deliberate
// (#782): this is the review that decides whether to bless the file, so
// withholding args here would let a hostile file hide exactly the argv it
// is asking to be trusted with. The output goes to the invoking user's
// stdout and to no log. The command help says so.
//
// Every field here comes from the workflow file, which ADR-0006/0007 treat as
// attacker-writable — and this is the surface where that matters most, because
// --dry-run is the review a user performs to decide whether to bless the file,
// and it deliberately skips the blessing gate to do so. TOML forbids raw control
// bytes in the file, but a \u escape decodes to a real one, so an unblessed
// definition could otherwise rewrite the very lines describing it.
func printPlan(out io.Writer, plan workflow.Plan) {
	fmt.Fprintf(out, "workflow %s@%s — %d step(s):\n",
		termsafe.SafeLine(plan.Name), termsafe.SafeLine(plan.Version), len(plan.Steps))
	for i, s := range plan.Steps {
		// Capped (#778): --dry-run skips the registry check, so uses is
		// unvetted file text of any length; a verb name never needs more.
		_, _ = fmt.Fprintf(out, "  %d. %s\n", i+1, termsafe.SafeLineMax(s.Uses, termsafe.ArgEchoMaxRunes))
		printField(out, "repo", s.Repo)
		printField(out, "ref", s.Ref)
		if len(s.Globs) > 0 {
			_, _ = fmt.Fprintf(out, "     globs: %s\n", strings.Join(quoteEach(s.Globs), ", "))
		}
		printField(out, "skill", s.Skill)
		printField(out, "posture", s.Posture)
		printField(out, "mode", s.Mode)
		printField(out, "from", s.From)
		printField(out, "to", s.To)
		printField(out, "cmd", s.Cmd)
		if len(s.Args) > 0 {
			_, _ = fmt.Fprintf(out, "     args: %s\n", strings.Join(quoteEach(s.Args), " "))
		}
	}
}

// quoteEach quotes every element of a list field for the --dry-run review
// (#816): args, joined with spaces, and globs, joined with ", ". Joining the
// raw elements made ["a b"] and ["a","b"] print identically (and ["a, b"]
// and ["a","b"] for globs), so a hostile file could show the reviewer a
// different split from the one it runs. Each element is quoted with
// QuoteText, which also escapes every control and format rune, and is NOT
// capped: the review prints the file in full (#782), and a cut would hide
// exactly the tail of what the file asks to be trusted with.
func quoteEach(items []string) []string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = termsafe.QuoteText(item)
	}
	return quoted
}

// printField writes one non-empty plan-step field as an indented line. The
// escaping lives here rather than at each call site so a field added to
// printPlan's list cannot be the one that ships raw. It is escaped and NOT
// capped (#782, #927 review): the dry run is the review of a file about to
// be trusted, and a cut would let a hostile file push the tail of a cmd,
// repo or ref behind the truncation marker.
func printField(out io.Writer, name, value string) {
	if value == "" {
		return
	}
	_, _ = fmt.Fprintf(out, "     %s: %s\n", name, termsafe.SafeLine(value))
}

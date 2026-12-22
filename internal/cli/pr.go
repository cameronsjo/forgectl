package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubauth"
	"github.com/cameronsjo/forgectl/internal/module"
	netpkg "github.com/cameronsjo/forgectl/internal/net"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// prAgentEnv is the environment override for the review agent, honored when
// --agent is not passed. Mirrors FORGECTL_CLAUDE_BIN's env-over-config posture.
const prAgentEnv = "FORGECTL_PR_AGENT"

// prModule declares the clean-room PR review core module (ADR-0005): owns
// the [pr] section (the bulk-launch concurrency cap), and separately reads
// [net] for the reachability probe (net owns that section). No alias
// surface.
var prModule = module.Manifest{
	Name:      "pr",
	Tier:      module.TierCore,
	ConfigKey: "pr",
	New:       newPrCmd,
}

// newPrCmd builds `forgectl pr` over the registry Deps — the clean-room PR
// review command group, building its own pr/net clients from deps.Runner.
func newPrCmd(deps module.Deps) *cobra.Command {
	cfg := deps.Cfg
	// The window-env resolver runs at dispatch, not here — a bad [proxy]
	// launch_profile must not make `pr list` or `pr teardown` fail on a config
	// neither one reads. injectedWindowEnv is the same composer the launch,
	// resume, and surface-launch paths use.
	client := newPrClient(deps.Runner,
		pr.WithApprovalTheme(deps.Theme),
		pr.WithWindowEnv(func() ([]string, error) { return injectedWindowEnv(cfg) }),
		// Every PR-scoped gh call names its host explicitly and runs pinned
		// to it (#413): the @me searches on the configured [github] host, and
		// view/clone/post on the PR's own host (the configured one unless a
		// URL or the checkout's remote named another). An invalid configured
		// host is passed through unresolved: pr validates it at each use and
		// fails that call categorically, and githubauth.Runner fails closed,
		// so verbs that never reach gh keep working.
		prGitHubHostOption(deps.Runner, cfg.Github.Host),
	)
	netClient := netpkg.New(deps.Runner, netpkg.WithNetConfig(cfg.Net))
	// err discarded: a failed config-dir lookup yields "", which LoadReviewed
	// reads as an empty store and persist() rejects loudly — never a silent bad write.
	reviewedPath, _ := config.PrReviewedPath()
	return newPrCmdForClient(cfg, client, netClient, reviewedPath, deps.Theme)
}

// prGitHubHostOption wires the pr client's host pin: the configured [github]
// host, and githubauth.Runner as the per-host pin. An invalid configured value
// is passed through raw, never replaced by github.com, so pr's own validation
// refuses it at each use.
func prGitHubHostOption(run exec.Runner, raw string) pr.Option {
	host, err := githubauth.ResolveHost(raw)
	if err != nil {
		host = raw
	}
	return pr.WithGitHubHost(host, func(h string) exec.Runner { return githubauth.Runner(run, h) })
}

func newPrCmdForClient(cfg config.Config, client *pr.Client, netClient *netpkg.Client, reviewedPath string, th theme.Theme) *cobra.Command {

	var (
		agent    string
		headless bool
		dryRun   bool
		noVerify bool
	)

	cmd := &cobra.Command{
		Use:   "pr <ref>",
		Short: "Clean-room review of a pull request",
		Long: `pr sets up an isolated, deny-by-default clean room for reviewing a pull
request: it sandboxes the PR head into a throwaway workspace, quarantines any
AI-instruction files, writes a read-only agent allowlist, and dispatches a
review agent in a herdr-core (hc) terminal. Nothing is ever posted without passing a
human approval gate.

  forgectl pr owner/repo#42        prepare + launch a review
  forgectl pr 42                   same, resolving owner/repo from origin
  forgectl pr <ref> --dry-run      resolve + print the plan, create nothing
  forgectl pr local                offline review of local committed changes
  forgectl pr list                 list active review sessions
  forgectl pr attach <breadcrumb>  show a review in this terminal
  forgectl pr open <breadcrumb>    open a shell in the clean room
  forgectl pr teardown <breadcrumb>  discard a session
  forgectl pr repair               settle sessions whose record and reality disagree
  forgectl pr cleanup <YYYY-MM-DD>   discard all sessions from a day
  forgectl pr findings list|cleanup  reclaim durable local-review findings
  forgectl pr keys                 cheatsheet for driving a review

The <ref> is validated by an anchored regex: owner/repo#N (on [github] host),
an https PR URL (on the URL's host), or a bare number (on the checkout
remote's host). Fetched PR content is treated as hostile input.

The concurrency cap ([pr] max_concurrent in config.toml) governs every launch
path — this command, 'pr local', and 'pr pick' alike. At the cap this command
refuses with nothing prepared.

Reviews need herdr-core: with no hc on PATH, a launch refuses before anything
is cloned or recorded. A review an older forgectl started in tmux still lists,
and 'pr teardown' ends it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			ref, err := client.ResolveRef(ctx, args[0])
			if err != nil {
				return err
			}

			// Warn (don't fail) when off-network before a gh round-trip.
			if reachable, err := netClient.Reachable(ctx); err == nil && !reachable {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: network unreachable; the gh round-trip may fail")
			}

			// A named PR ref is a third party's content by construction,
			// whatever the owner spells and whoever opened it. There is no
			// flag to override this and there must not be one: an operator
			// reviewing their OWN branch locally uses `pr local
			// --operator-authored`, which reviews the tree in front of them
			// rather than a fetched head.
			prepOpts := pr.PrepareOpts{
				Agent:      resolveAgent(agent),
				DryRun:     dryRun,
				Headless:   headless,
				Provenance: pr.ReviewProvenanceThirdParty,
			}

			// Every pure policy refusal runs HERE, before either branch below,
			// because none of them needs I/O to decide it and both owe the same
			// answer. Ahead of Reserve it keeps the promise this command's own
			// Long text makes — at the cap it "refuses with nothing prepared",
			// and a refusal after Reserve would leave a `preparing` record
			// holding a slot. Prepare and Launch both re-check; these are the
			// fast fail, not the authoritative gate.
			if err := pr.CheckAgentForReview(prepOpts.Agent, pr.EffectiveProvenance(ref, prepOpts.Provenance)); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if dryRun {
				sess, err := client.Prepare(ctx, ref, prepOpts)
				if err != nil {
					return err
				}
				displayAgent := agentDisplayLabel(resolveAgent(agent))
				fmt.Fprintf(out, "plan: review %s\n", sess.Ref.String())
				fmt.Fprintf(out, "  head: %s @ %s (%s)\n", sess.HeadRef, sess.HeadOid, sess.HeadRepo)
				fmt.Fprintf(out, "  agent: %s\n", displayAgent)
				_, _ = fmt.Fprintln(out, "  (dry-run: no workspace, terminal, or breadcrumb created)")
				return nil
			}

			if err := client.CheckDispatchCapability(ctx); err != nil {
				return err
			}

			recordPath, err := client.Reserve(ctx, ref, cfg.Pr.MaxConcurrent, prepOpts)
			if err != nil {
				if maxN, liveN, ok := pr.ReviewCapReached(err); ok {
					return reviewCapRefusal(maxN, liveN)
				}
				return err
			}
			prepOpts.RecordPath = recordPath

			sess, err := client.Prepare(ctx, ref, prepOpts)
			if err != nil {
				return parkReservation(ctx, client, recordPath, ref.String(), err)
			}

			dispatch, err := client.Launch(ctx, sess, cfg)
			if err != nil {
				return err
			}
			if err := dispatchVerificationError(verifyReviewDispatches(ctx, client, []pr.Dispatch{dispatch}, noVerify)); err != nil {
				return err
			}
			// CLI-layer courtesy note: an explicitly named ref is always a
			// deliberate launch (never skipped — that's the picker's job), but
			// flag it if we've marked it reviewed before. No session.go change.
			if at, ok := pr.LoadReviewed(reviewedPath, pr.WithDefaultHost(client.GitHubHost())).ReviewedAt(ref); ok {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: previously marked reviewed (%s ago)\n",
					time.Since(at).Round(time.Minute))
			}
			fmt.Fprintf(out, "prepared clean-room review of %s\n", sess.Ref.String())
			fmt.Fprintf(out, "  workspace: %s\n", sess.Workspace)
			fmt.Fprintf(out, "  breadcrumb: %s\n", sess.Path)
			return nil
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "", "review agent (env "+prAgentEnv+"; default: claude; codex is refused for PR heads)")
	cmd.Flags().BoolVar(&headless, "headless", false, "stage only; never show the interactive approval gate or auto-post")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "resolve and print the plan without creating anything")
	cmd.Flags().BoolVar(&noVerify, "no-verify", false, "skip the delayed post-dispatch check")

	cmd.AddCommand(
		newPrLocalCmd(client, cfg),
		newPrListCmd(client),
		newPrAttachCmd(client),
		newPrOpenCmd(client),
		newPrTeardownCmd(client),
		newPrRepairCmd(client),
		newPrHistoryCmd(client),
		newPrCleanupCmd(client),
		newPrFindingsCmd(client, th),
		newPrKeysCmd(),
		newPrPrsCmd(client, th),
		newPrDashCmd(client, th),
		newPrPickCmd(client, cfg, th),
		newPrReviewedCmd(client),
	)
	return cmd
}

// resolveAgent applies the --agent flag, falling back to the env override.
func resolveAgent(flag string) string {
	if flag != "" {
		return flag
	}
	return os.Getenv(prAgentEnv)
}

// agentDisplayLabel renders agent for dry-run plan output, substituting a
// descriptive default when it's empty — shared by `pr <ref>` and `pr local`
// so the two dry-run plans can't silently diverge on this label.
func agentDisplayLabel(agent string) string {
	if agent == "" {
		return "claude (default, inline-seeded)"
	}
	return agent
}

// reviewCapRefusal is the admission refusal `pr <ref>` and `pr local` return
// at the cap: what's running, and how to raise the cap.
func reviewCapRefusal(maxN, liveN int) error {
	return fmt.Errorf("review cap reached (max %d, %d running) — nothing prepared.\n"+
		"  see them:   forgectl pr list\n"+
		"  raise it:   [pr] max_concurrent in config.toml",
		maxN, liveN)
}

// parkReservation settles a reservation whose prepare failed AFTER the slot
// was claimed, then returns the original prepare error unchanged — the single
// -ref launch paths' equivalent of PrepareMany's inline park (internal/pr's
// discover.go), so the two admission routes leak nothing on the same failure.
//
// Without the park, a failed prepare leaves a `preparing` record with no clean
// room behind it: it counts against the cap forever and blocks every retry of
// the same ref, so four transient `gh` failures would exhaust a default cap of
// four and refuse every later launch. A park makes the cost of a transient
// failure one retry.
//
// The prepare error is what the operator sees. A failure to park is logged and
// swallowed rather than returned, because replacing the real diagnosis with a
// bookkeeping error would hide why the review did not start.
func parkReservation(ctx context.Context, client *pr.Client, recordPath, ref string, cause error) error {
	if err := client.ParkFailedReservation(ctx, recordPath, "prepare failed: "+cause.Error()); err != nil {
		slog.Error("Failed to park a reservation whose prepare failed; its slot stays reserved.",
			"ref", ref, "path", recordPath, "error", err)
	}
	return cause
}

// workspaceMissingStatus is the `pr list` / `pr dash` label for a review whose
// recorded workspace has been deleted. Presentation policy lives here, in the
// CLI: internal/pr models the state as a private enum with no labels, so this
// wording can change without touching that contract.
const workspaceMissingStatus = "workspace missing"

// workspaceUnclassifiedStatus is what BOTH human sinks say about a summary for
// which neither predicate holds. It is unreachable through List, which emits
// only live or missing summaries, so seeing it means a summary was constructed
// outside the loader.
//
// It is an internal-error string rather than a label because inventing a human
// wording for an unclassified state is how a fail-closed enum quietly becomes
// fail-open — and staying silent is worse still: an unmarked row reads as an
// ordinary LIVE review, which is the one thing this state cannot promise.
const workspaceUnclassifiedStatus = "internal error: unclassified workspace state"

// sessionStatus renders one summary's status field for `pr list`.
//
// A record whose workspace is gone reports that and nothing else, and is never
// included in the liveness read at all. For a live record it is what the host
// says, and it FAILS SOFT per review: one that could not be read is "?" and
// leaves the others alone.
//
// The final branch is unreachable through List; see workspaceUnclassifiedStatus
// for why it is an internal error rather than a label.
func sessionStatus(s pr.SessionSummary, live prListReviews) string {
	switch {
	case s.IsWorkspaceNone():
		// A queued, preparing, or needs-repair record may have no workspace; its phase
		// IS its status, and rendering "workspace missing" — the word for
		// damage — over a healthy intended state would send a user to teardown.
		return string(s.Phase())
	case s.IsWorkspaceMissing():
		return workspaceMissingStatus
	case s.IsWorkspaceLive():
		return reviewStatus(s, live)
	default:
		return workspaceUnclassifiedStatus
	}
}

// phaseLabel renders the recorded phase for the human table: the phase
// itself, or "-" for a legacy record that predates phases. Quiet ground —
// absence is the signal, not a glyph.
func phaseLabel(s pr.SessionSummary) string {
	if s.Phase() == "" {
		return "-"
	}
	return string(s.Phase())
}

// unreadableRecordsNote is what `pr list` prints on stderr when List skipped
// records it could not decode. It exists because the slog warning that also
// fires lands in a handler a default install discards, and an older binary
// reading newer records would otherwise show fewer rows, exit 0, and say
// nothing.
func unreadableRecordsNote(n int) string {
	return fmt.Sprintf("%d record(s) could not be read — they are not listed; an older forgectl cannot read records a newer one wrote", n)
}

// prListReviews is what `pr list` read about its reviews.
type prListReviews struct {
	// states is keyed by record path, so two records of one PR each show their own.
	states map[string]pr.ReviewState
	// noTmuxServer: tmux has exited and left its socket behind
	// (tmux.ErrServerExited). No window is live, but the strict reads refuse to
	// call any of them gone on that evidence (#746, #765), so the row says what
	// was actually seen rather than "window gone", which sends an operator to
	// teardown (forgectl#805).
	noTmuxServer bool
}

// noTmuxServerStatus is an older review's status when noTmuxServer.
const noTmuxServerStatus = "no tmux server"

// olderReviewNote marks a review an earlier version started in tmux.
const olderReviewNote = "started by an older forgectl"

// reviewStatus renders one session's review state.
func reviewStatus(s pr.SessionSummary, live prListReviews) string {
	switch live.states[s.Path()] {
	case pr.StateLive:
		return "live"
	case pr.StateFinished:
		return "finished"
	case pr.StateGone:
	default:
		return "?"
	}
	switch {
	case !s.StartedByOlderForgectl():
		return "terminal gone"
	case live.noTmuxServer:
		return noTmuxServerStatus
	}
	return "window gone"
}

// reviewNote is `pr list`'s last field: empty for every review this version
// started.
func reviewNote(s pr.SessionSummary) string {
	if s.StartedByOlderForgectl() {
		return olderReviewNote
	}
	return ""
}

// prListRowJSON is the --json wire shape for one `pr list` row — the same
// fields as the human table's tab-separated columns, in the same order.
// phase and repair_reason were added last (ADR-0008: additive only); phase is ""
// on a legacy record. repair_reason matches `pr dash`: always present, the same
// capped text the human sinks show, "" unless the record is needs-repair.
type prListRowJSON struct {
	Ref       string `json:"ref"`
	CreatedAt string `json:"created_at"`
	Path      string `json:"path"`
	Status    string `json:"status"`
	Phase     string `json:"phase"`
	// RepairReason has no omitempty, like prDashReviewJSON's, so a script reads
	// both surfaces the same way. It is capped by repairReasonLine;
	// `pr repair --json` carries the full value.
	RepairReason string `json:"repair_reason"`
	// Note is olderReviewNote, or "".
	Note string `json:"note"`
	// Address is the review's hc terminal, the operand `hc read` takes, or "".
	Address string `json:"address"`
}

func newPrListCmd(client *pr.Client) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List active clean-room review sessions",
		Long: `list prints one tab-separated row per recorded review session:

  REF   CREATED   PATH   STATUS   PHASE   REASON   NOTE   ADDRESS

STATUS is what herdr-core reports RIGHT NOW — live, finished, terminal gone,
or ? when it could not tell about that review, such as when no herdr-core is
running. list never starts one. PHASE is what the record SAYS about how far
the session got. The two are separate on purpose: a record reading 'launching'
beside 'terminal gone' is a session that died between the two, and 'forgectl pr repair' is what settles that
disagreement. PHASE is '-' on a record written before phases existed.

Fields are append-only: PATH is field 3 and stays there, because it is the
operand 'forgectl pr teardown' takes.

REASON is field 6, appended like the others: why a needs-repair session needs
repair, capped as 'forgectl pr dash' caps it, and empty on every other row.
--json carries it as repair_reason ("" on every other row).

NOTE is field 7: 'started by an older forgectl' on a review an earlier version
started in tmux, and empty otherwise. Its status is what tmux reports (live,
window gone, no tmux server, or ?), and teardown ends it like any other.

ADDRESS is field 8: the review's hc terminal, such as t7, and empty when the
record holds none. 'hc read --lines ` + hcadapter.HistoryLines + ` <address>' prints the whole
review, as 'forgectl pr attach' does once the review has finished.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			summaries, unreadable, err := client.List(cmd.Context())
			if err != nil {
				return err
			}
			if unreadable > 0 {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), unreadableRecordsNote(unreadable))
			}
			out := cmd.OutOrStdout()
			// A breadcrumb only proves a review was DISPATCHED, never that it
			// survived. Cross-check each session against its host so a dead review
			// stops reading as "still thinking".
			//
			// Only LIVE rows go into that read, so a list of nothing but stale
			// records asks no host anything.
			live := prListLiveness(cmd.Context(), client, summaries)
			if asJSON {
				return writePrListJSON(out, summaries, live)
			}
			if len(summaries) == 0 {
				_, _ = fmt.Fprintln(out, "no active review sessions")
				return nil
			}
			for _, s := range summaries {
				// Status and phase are APPENDED, never inserted. The breadcrumb
				// path is field 3 and README documents it as what `pr teardown`
				// is fed, so a script cutting field 3 keeps working; shifting it
				// would hand those callers a timestamp. Phase is field 5:
				// status (field 4) is what the host OBSERVES right now, phase is
				// what the record SAYS, and a disagreement between the two is
				// what `pr repair` settles.
				//
				// The path is a FILENAME chosen on disk, so it is the one field
				// here that can carry ANSI or bidi controls; Ref is
				// charset-constrained by ParseRef and the timestamp is
				// formatted. This row is BOTH rendered to a terminal and
				// parsed by scripts, so the escaping is conditional: an
				// ordinary path prints verbatim and field 3 stays exactly
				// what teardown is fed, while a control-bearing one prints
				// as a quoted literal instead of driving the terminal.
				//
				// REASON is a sixth column, appended (#542): empty on every
				// row that is not needs-repair, and the same capped text
				// `pr dash` shows (repairReasonLine, which also strips tabs and
				// newlines, so it cannot add or split a column).
				_, _ = fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					s.Ref().String(), s.CreatedAt().Format(time.RFC3339),
					termsafe.QuotePathIfUnsafe(s.Path()),
					sessionStatus(s, live),
					phaseLabel(s), repairReasonLine(s.RepairReason()), reviewNote(s), s.TerminalAddress())
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `emit [{"ref":...,"created_at":...,"path":...,"status":...,"phase":...,"repair_reason":...,"note":...,"address":...}] to stdout`)
	return cmd
}

// prListLiveness asks the hosts about each live-workspace summary, once per
// host, for both the human table and the --json rows. A stale-only list asks
// nothing.
func prListLiveness(ctx context.Context, client *pr.Client, summaries []pr.SessionSummary) prListReviews {
	asked := make([]pr.SessionSummary, 0, len(summaries))
	for _, s := range summaries {
		if s.IsWorkspaceLive() {
			asked = append(asked, s)
		}
	}
	if len(asked) == 0 {
		return prListReviews{}
	}
	states, noServer := client.WindowsLiveForListing(ctx, asked)
	return prListReviews{states: states, noTmuxServer: noServer}
}

// writePrListJSON encodes the active review sessions as a JSON array through
// the sanctioned termsafe seam. An empty result encodes [], never null: the
// path is the one field here that can carry attacker-controlled bytes (a
// FILENAME chosen on disk), and the encoder's own escaping is what makes it
// terminal-safe on the way out — no QuotePathIfUnsafe pass is needed here.
func writePrListJSON(out io.Writer, summaries []pr.SessionSummary, live prListReviews) error {
	rows := make([]prListRowJSON, 0, len(summaries))
	for _, s := range summaries {
		rows = append(rows, prListRowJSON{
			Ref:       s.Ref().String(),
			CreatedAt: s.CreatedAt().Format(time.RFC3339),
			Path:      s.Path(),
			Status:    sessionStatus(s, live),
			Phase:     string(s.Phase()),

			RepairReason: repairReasonLine(s.RepairReason()),
			Note:         reviewNote(s),
			Address:      s.TerminalAddress(),
		})
	}
	enc := termsafe.JSONEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}

func newPrAttachCmd(client *pr.Client) *cobra.Command {
	return &cobra.Command{
		Use:   "attach <breadcrumb>",
		Short: "Show a review in this terminal",
		Long: `attach runs hc attach on the review's terminal, in this terminal. A review an
older forgectl started in tmux has its window selected instead.

Once the review has finished there is nothing left to attach to, so attach
prints everything it wrote, and needs no terminal to do it. This is what it runs,
with the address 'forgectl pr list' shows:

  hc read --lines ` + hcadapter.HistoryLines + ` <address>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return client.Attach(cmd.Context(), args[0])
		},
	}
}

func newPrOpenCmd(client *pr.Client) *cobra.Command {
	return &cobra.Command{
		Use:   "open <breadcrumb>",
		Short: "Open a shell in the clean-room workspace",
		Long: `open starts a shell in the clean room, in an hc terminal of its own, and
attaches this terminal to it. It needs a terminal. The shell takes no review
slot, and stays in hc if this terminal goes away.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return client.Open(cmd.Context(), args[0])
		},
	}
}

// windowKillTimeoutNote is what teardown and cleanup print on stderr when tmux
// or herdr-core did not answer in time, so the review's state is unknown. It exists
// for the same reason as unreadableRecordsNote: the slog warning that also
// fires lands in a handler a default install discards, and the command's exit
// would otherwise read as an ordinary failure with nothing removed and nothing
// explained. parked says whether the record really was parked in needs-repair;
// a failed park write leaves it as it was, and claiming otherwise would send
// the operator looking for a state that was never written.
func windowKillTimeoutNote(target string, parked, onHC bool) string {
	host, noun := "tmux", "window"
	if onHC {
		host, noun = "herdr-core", "terminal"
	}
	where := "a session"
	if target != "" {
		where = safePath(target)
	}
	state := "the record is parked as needs-repair"
	if !parked {
		state = "the record could not be parked as needs-repair and was left as it was"
	}
	return fmt.Sprintf("%[1]s did not answer in time, so the review %[2]s for %[3]s may still be running: "+
		"nothing was removed and %[4]s. "+
		"Once %[1]s responds, run 'forgectl pr teardown' again, or see 'forgectl pr repair'", host, noun, where, state)
}

// noteTeardownRefusal prints, for a single `pr teardown`, the same
// per-session note `pr cleanup` prints when a teardown failed closed — a
// timeout, an unreadable window state, or a duplicate window name — so the
// operator learns whether the record is now needs-repair. Other failures get
// no note; the returned error already says everything.
//
// The note leaves the cause out: the command returns err, and execute.go
// prints it on the next line, so embedding it here printed it twice
// (forgectl#746). `pr cleanup` keeps it, because its returned error is a tally
// that names no single failure.
func noteTeardownRefusal(cmd *cobra.Command, err error, target string) {
	if errors.Is(err, pr.ErrWindowKillTimedOut) || errors.Is(err, pr.ErrWindowStateUnreadable) ||
		errors.Is(err, pr.ErrReviewAmbiguous) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), refusalLine(pr.CleanupFailure{Path: target, Err: err}, false))
	}
}

func newPrTeardownCmd(client *pr.Client) *cobra.Command {
	// Deliberately no "close" alias: it collides with Bash(gh pr close:*)
	// in the reviewer allowlist (internal/pr/allowlist.go) closely enough
	// to read as the same verb, even though forgectl pr close and gh pr
	// close are unrelated commands (forgectl#190). Do not re-add it.
	return &cobra.Command{
		Use:   "teardown <breadcrumb>",
		Short: "Discard a review session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := client.Teardown(cmd.Context(), args[0]); err != nil {
				noteTeardownRefusal(cmd, err, args[0])
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "torn down %s\n", args[0])
			return nil
		},
	}
}

func newPrCleanupCmd(client *pr.Client) *cobra.Command {
	return &cobra.Command{
		Use:   "cleanup <YYYY-MM-DD>",
		Short: "Discard every review session created on a given day",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := time.Parse("2006-01-02", args[0]); err != nil {
				return fmt.Errorf("invalid date %q: want YYYY-MM-DD", args[0])
			}
			report, err := client.Cleanup(cmd.Context(), args[0])
			if err != nil {
				if len(report.Failed) == 0 {
					return err
				}
				for _, f := range report.Failed {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), cleanupFailureLine(f))
				}
				return &cleanupIncompleteError{date: args[0], report: report, first: err}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "cleaned up sessions from %s\n", args[0])
			return nil
		},
	}
}

// cleanupFailureLine describes ONE session a cleanup sweep did not discard,
// worded for that session's own outcome (forgectl#666). The sweep carries on
// past a failure, so a single note describing only the first — and claiming
// "nothing was removed" for a sweep that removed plenty — misled.
func cleanupFailureLine(f pr.CleanupFailure) string {
	return refusalLine(f, true)
}

// refusalLine is cleanupFailureLine's body. withCause embeds f.Err's text
// where a line would otherwise not say what tmux answered; a caller whose
// returned error prints that text anyway passes false.
func refusalLine(f pr.CleanupFailure, withCause bool) string {
	onHC := pr.UnsettledOnHerdrCore(f.Err)
	host, noun := "tmux", "tmux window"
	if onHC {
		host, noun = "herdr-core", "herdr-core terminal"
	}
	switch {
	case errors.Is(f.Err, pr.ErrTmuxBudgetSpent):
		return fmt.Sprintf("skipped %s: the terminal host stopped answering earlier in this sweep, so it was not attempted and "+
			"nothing of it was touched. Once it responds, run 'forgectl pr cleanup' again",
			safePath(f.Path))
	case errors.Is(f.Err, pr.ErrWindowKillTimedOut):
		return windowKillTimeoutNote(f.Path, !errors.Is(f.Err, pr.ErrRecordNotParked), onHC)
	case errors.Is(f.Err, pr.ErrReviewAmbiguous):
		state := "the record is parked as needs-repair"
		if errors.Is(f.Err, pr.ErrRecordNotParked) {
			state = "the record could not be parked as needs-repair and was left as it was"
		}
		return fmt.Sprintf("refused %s: more than one %s carries its review's name, so none was killed: "+
			"nothing was removed and %s. Close the ones that are not the review, then run 'forgectl pr teardown' "+
			"again, or see 'forgectl pr repair'", safePath(f.Path), noun, state)
	case errors.Is(f.Err, pr.ErrWindowStateUnreadable):
		state := "the record is parked as needs-repair"
		if errors.Is(f.Err, pr.ErrRecordNotParked) {
			state = "the record could not be parked as needs-repair and was left as it was"
		}
		cause := ""
		if withCause {
			cause = " (" + safeText(f.Err.Error()) + ")"
		}
		return fmt.Sprintf("refused %[1]s: %[4]s could not say whether its review still exists, so it was not "+
			"treated as gone: nothing was removed and %[2]s%[3]s. Once %[4]s reads cleanly, run 'forgectl pr teardown' "+
			"again, or see 'forgectl pr repair'", safePath(f.Path), state, cause, host)
	default:
		return fmt.Sprintf("failed %s: %s", safePath(f.Path), safeText(f.Err.Error()))
	}
}

// cleanupIncompleteError is what `pr cleanup` returns when any session was not
// discarded. Each one has already been named on stderr, so the message is the
// tally rather than a repeat of the first failure; Unwrap keeps that first
// failure reachable, and the exit stays 1 as it always was.
type cleanupIncompleteError struct {
	date   string
	report pr.CleanupReport
	first  error
}

func (e *cleanupIncompleteError) Error() string {
	return fmt.Sprintf("cleanup of %s: %d session(s) not cleaned up (named above), %d cleaned up",
		e.date, len(e.report.Failed), e.report.Discarded)
}

func (e *cleanupIncompleteError) Unwrap() error { return e.first }

func newPrKeysCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "keys",
		Short: "cheatsheet for driving a clean-room review",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprint(cmd.OutOrStdout(), prKeysText)
			return nil
		},
	}
}

// prKeysText is the static review cheatsheet: the commands that matter when
// driving a review.
const prKeysText = `clean-room review — commands that matter

  forgectl pr
    pr list         sessions, with each breadcrumb and its status
    pr attach <b>   show a running review here, or print a finished one
    pr open <b>     open a shell in the clean-room workspace
    pr teardown <b> end the review and discard the session
    pr repair       settle a session whose record and reality disagree

  herdr-core
    hc ls --all     every terminal, finished ones included
    hc read --lines ` + hcadapter.HistoryLines + ` <t7>
                    a whole review, without attaching; without --lines, only
                    the last screen (pr list shows the address)

Nothing is posted to the PR without passing forgectl's approval gate.
`

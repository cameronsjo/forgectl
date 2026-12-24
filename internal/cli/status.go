package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/bench"
	cleanpkg "github.com/cameronsjo/forgectl/internal/clean"
	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/projects"
	"github.com/cameronsjo/forgectl/internal/status"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// statusModule declares the read-only cross-project overview (forgectl#13,
// lane 1). It owns no config section: it reads the ones its sources' own
// modules own ([github], [clean], [bench]).
var statusModule = module.Manifest{
	Name: "status",
	Tier: module.TierExtension,
	New:  newStatusCmd,
}

// statusDefaultTimeout is each section's default deadline. It bounds the
// `pr dash` gh searches, the clean walk and the bench probes alike, so one
// stalled source cannot hold the other three.
const statusDefaultTimeout = 20 * time.Second

// Human-view caps. The JSON report carries every row; the text view is an
// overview, so each list stops at a fixed count and says how many it hid.
const (
	statusProjectRowsMax = 10
	statusPRRowsMax      = 5
	statusNameMaxRunes   = 80
	statusTitleMaxRunes  = 72
	statusReasonMaxRunes = 120
)

// statusSources are the four read paths the overview composes. The command
// builder wires the shipped ones; tests inject fakes through
// newStatusCmdForSources.
type statusSources struct {
	Git   status.Source[statusGitJSON]
	PRs   status.Source[prDashJSON]
	Clean status.Source[statusCleanJSON]
	Bench status.Source[bench.Report]

	// PRsRefresh is PRs asking GitHub now rather than reusing a recent saved
	// result: --refresh, and the cockpit's r and R. Nil means PRs.
	PRsRefresh status.Source[prDashJSON]
}

// refreshPRs is the source for a prs read the operator asked to be current.
func (s statusSources) refreshPRs() status.Source[prDashJSON] {
	if s.PRsRefresh != nil {
		return s.PRsRefresh
	}
	return s.PRs
}

// statusReportJSON is the `status --json` wire shape: one status.Section per
// source, each always present. See docs/commands/status.md.
type statusReportJSON struct {
	// Bound is present only under --limit: which lists were cut and by how
	// much. It is a new top-level key, so the default document is unchanged
	// (ADR-0008 rule 2: additive only). It comes first so a head -c read sees
	// the cut before the lists.
	Bound *statusBoundJSON `json:"bound,omitempty"`

	Git   status.Section[statusGitJSON]   `json:"git"`
	PRs   status.Section[prDashJSON]      `json:"prs"`
	Clean status.Section[statusCleanJSON] `json:"clean"`
	Bench status.Section[bench.Report]    `json:"bench"`
}

// statusBoundJSON reports what --limit cut. Cut holds one entry per list that
// has more rows than the limit; a list at or under the limit is not named.
type statusBoundJSON struct {
	Limit     int             `json:"limit"`
	Truncated bool            `json:"truncated"`
	Cut       []statusListCut `json:"cut"`
	Hint      string          `json:"hint,omitempty"`
}

// statusListCut names one truncated list by its JSON path and how many rows it
// had and kept.
type statusListCut struct {
	List  string `json:"list"`
	Total int    `json:"total"`
	Shown int    `json:"shown"`
}

// statusProjectRank orders git.projects for a cut: 0 for a project the text
// view lists (dirty, ahead, or unreadable), 1 for a clean tree, 2 for a plain
// directory. It mirrors the skips in renderStatusGit.
func statusProjectRank(p statusProjectJSON) int {
	switch p.Status.State {
	case projects.StatusNotRepo:
		return 2
	case projects.StatusOK:
		if p.Status.Label() == "[clean]" {
			return 1
		}
	}
	return 0
}

// applyLimit keeps at most limit rows of each unbounded list in the report
// (git.projects and the three prs lists) and records what it cut. The rows
// kept are the first ones in the report's own order, except git.projects: it is
// sorted attention-first (statusProjectRank, stable) so the text and JSON views
// keep the same projects. The git section's totals (total, clean, dirty, ...)
// still count every project. limit 0 cuts nothing but still writes "bound".
func (r *statusReportJSON) applyLimit(limit int) {
	b := &statusBoundJSON{Limit: limit, Cut: []statusListCut{}}
	cut := func(list string, total int) bool {
		if limit == 0 || total <= limit {
			return false
		}
		b.Truncated = true
		b.Cut = append(b.Cut, statusListCut{List: list, Total: total, Shown: limit})
		return true
	}
	if g := r.Git.Data; g != nil {
		// Attention rows first, as the text view lists them, so a cut keeps the
		// projects that need a look and drops the clean ones.
		if limit > 0 {
			slices.SortStableFunc(g.Projects, func(a, b statusProjectJSON) int {
				return statusProjectRank(a) - statusProjectRank(b)
			})
		}
		if cut("git.projects", len(g.Projects)) {
			g.Projects = g.Projects[:limit]
		}
	}
	if d := r.PRs.Data; d != nil {
		if cut("prs.active_reviews", len(d.ActiveReviews)) {
			d.ActiveReviews = d.ActiveReviews[:limit]
		}
		if cut("prs.awaiting_you", len(d.AwaitingYou)) {
			d.AwaitingYou = d.AwaitingYou[:limit]
		}
		if cut("prs.your_open", len(d.YourOpen)) {
			d.YourOpen = d.YourOpen[:limit]
		}
	}
	if b.Truncated {
		b.Hint = "cut to --limit rows; raise --limit (0 = every row), or read one list at a time: projects list --json, pr dash --json"
	}
	r.Bound = b
}

// statusGitJSON is the git section: every local project under the projects
// root with its working-tree state, plus the counts the human line prints.
// Dirty and ahead overlap (a tree can be both); clean + dirty-or-ahead +
// unknown + not_a_repo covers every row.
type statusGitJSON struct {
	Root     string              `json:"root"`
	Total    int                 `json:"total"`
	Clean    int                 `json:"clean"`
	Dirty    int                 `json:"dirty"`
	Ahead    int                 `json:"ahead"`
	Unknown  int                 `json:"unknown"`
	NotARepo int                 `json:"not_a_repo"`
	Projects []statusProjectJSON `json:"projects"`
}

// statusProjectJSON is one local project. Status is the same object
// `projects list --json` carries per cloned repo.
type statusProjectJSON struct {
	Name   string             `json:"name"`
	Path   string             `json:"path"`
	Status projects.GitStatus `json:"status"`
}

// statusCleanJSON is the clean section: the `clean --json` dry-run totals
// without the per-target rows (`clean --json` lists those).
type statusCleanJSON struct {
	Root                  string `json:"root"`
	TotalReclaimableBytes int64  `json:"total_reclaimable_bytes"`
	Reclaimable           int    `json:"reclaimable"`
	Skipped               int    `json:"skipped"`
}

// newStatusCmd builds `forgectl status` over the shipped read paths.
func newStatusCmd(deps module.Deps) *cobra.Command {
	return newStatusCmdWith(defaultStatusSources(deps), deps.Theme, productionStatusTUIRuntime())
}

// defaultStatusSources wires each section to the read path its own verb
// uses, so the overview reports what the individual commands report.
func defaultStatusSources(deps module.Deps) statusSources {
	prs := func(load func(*pr.Client, context.Context) (pr.Dashboard, []string, error)) status.Source[prDashJSON] {
		return func(ctx context.Context) (prDashJSON, []string, error) {
			client := newPrClient(deps.Runner, prGitHubHostOption(deps.Runner, deps.Cfg.Github.Host), pr.WithDashCache(ghcache.Default()))
			dash, notes, err := load(client, ctx)
			if err != nil {
				return prDashJSON{}, nil, err
			}
			// err discarded: "" degrades to an empty store on read, as in pr dash.
			reviewedPath, _ := config.PrReviewedPath()
			store := pr.LoadReviewed(reviewedPath, pr.WithDefaultHost(client.GitHubHost()))
			return buildPrDashJSON(dash, store, client.GitHubHost()), notes, nil
		}
	}
	return statusSources{
		Git: func(ctx context.Context) (statusGitJSON, []string, error) {
			client := projects.New(deps.Runner)
			found, err := client.Discover(ctx)
			if err != nil {
				return statusGitJSON{}, nil, withMissingFolderCause(client.ProjectsDir(), err)
			}
			return newStatusGit(client.ProjectsDir(), found), nil, nil
		},
		PRs:        prs((*pr.Client).Dash),
		PRsRefresh: prs((*pr.Client).RefreshedDash),
		Clean: func(ctx context.Context) (statusCleanJSON, []string, error) {
			client := cleanpkg.New(deps.Runner, cleanpkg.WithCleanConfig(deps.Cfg.Clean))
			// Preview is the scan-and-classify pair `clean --json` runs, behind
			// an API with no apply parameter: this section cannot delete by
			// construction, not by a literal someone could flip.
			root, preview, err := client.Preview(ctx)
			if err != nil {
				return statusCleanJSON{}, nil, withMissingFolderCause(client.Root(), err)
			}
			return newStatusClean(root, preview), nil, nil
		},
		Bench: func(ctx context.Context) (bench.Report, []string, error) {
			return bench.Status(ctx, deps.Cfg, deps.Runner, bench.NewHTTPProber()), nil, nil
		},
	}
}

// newStatusCmdForSources is the test seam for the report paths. --tui runs
// through the production terminal checks, which refuse under go test.
func newStatusCmdForSources(src statusSources, th theme.Theme) *cobra.Command {
	return newStatusCmdWith(src, th, productionStatusTUIRuntime())
}

// newStatusCmdWith builds the command over src and the cockpit runtime rt.
func newStatusCmdWith(src statusSources, th theme.Theme, rt statusTUIRuntime) *cobra.Command {
	var (
		asJSON  bool
		strict  bool
		refresh bool
		asTUI   bool
		timeout time.Duration
		limit   int
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Read-only overview: git state, PRs, reclaimable space, bench",
		Long: `status composes four read paths that already ship into one overview:

  git    working-tree state of every local project (as projects discovery sees it)
  prs    the pr dash sections: active reviews, PRs awaiting you, your open PRs
  clean  the clean dry-run total: reclaimable dep/build directories
  bench  the bench status health card: hearth and chronicle

It changes nothing. The sections run concurrently, each under its own
--timeout. A section whose source fails, panics or runs out of time is
reported as failed, and the rest still report: a failed section never fails
the command. --strict exits 1 after the report when any section is not ok.

  forgectl status                  the overview
  forgectl status --json           every section, every row, for scripts
  forgectl status --json --strict  same, but exit 1 when a section degraded or failed
  forgectl status --json --limit 20  each list cut to 20 rows; "bound" says what was cut
  forgectl status --limit 30       the text view lists up to 30 rows per list, not 10 and 5
  forgectl status --timeout 5s     give each section five seconds
  forgectl status --refresh        ask GitHub now, not a result up to a minute old
  forgectl status --tui            the cockpit: the same sections, refreshing in place

--tui needs a terminal on stdin and stdout. git refreshes itself every
minute; prs, clean and bench refresh when you press r or R.`,
		Args: cobra.NoArgs,
		// Mirrors projects list: --strict fails AFTER the report is written,
		// and cobra's usage text must never follow it onto stdout.
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Checked here, not with cobra's flag groups: a flag-group error is
			// raised outside the sites the --json stderr contract wraps.
			if asTUI && (asJSON || strict) {
				return usageFailure(cmd, errors.New("--tui is the interactive cockpit; it cannot be combined with --json or --strict"), asJSON)
			}
			if timeout <= 0 {
				return usageFailure(cmd, errors.New("invalid --timeout: must be greater than zero"), asJSON)
			}
			limitSet := cmd.Flags().Changed("limit")
			if limit < 0 {
				return usageFailure(cmd, fmt.Errorf("invalid --limit %d: use a positive row count, or 0 for every row", limit), asJSON)
			}
			if asTUI && limitSet {
				return usageFailure(cmd, errors.New("--limit sizes the JSON lists and the text view; the --tui cockpit has its own layout, so drop --limit"), asJSON)
			}
			if refresh {
				src.PRs = src.refreshPRs()
			}
			if asTUI {
				return runStatusCockpit(cmd, src, th, rt, timeout)
			}
			report := collectStatus(cmd.Context(), src, timeout)
			if asJSON && limitSet {
				report.applyLimit(limit)
			}
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), report); err != nil {
					return err
				}
			} else {
				out := th.Writer(cmd.OutOrStdout(), os.Environ())
				projectCap, prCap := statusProjectRowsMax, statusPRRowsMax
				if limitSet {
					projectCap, prCap = limit, limit
				}
				renderStatusCapped(out, report, th.Marks(), projectCap, prCap)
			}
			if n := report.notOK(); strict && n > 0 {
				return jsonVerdict(WithExitCode(fmt.Errorf("%d section(s) degraded or failed (--strict)", n), 1), asJSON)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false,
		`emit {"git":S,"prs":S,"clean":S,"bench":S} to stdout, each S {"state":"ok|degraded|failed","error":...,"notes":[...],"data":...}; data is null only when state is failed; --limit adds a top-level "bound"`)
	cmd.Flags().IntVar(&limit, "limit", 0, `keep at most N rows of each list. With --json: git.projects, prs.active_reviews, prs.awaiting_you and prs.your_open are cut, and a top-level "bound":{limit,truncated,cut:[{list,total,shown}],hint} says what was cut. Without --json: replaces the text view's 10-project and 5-PR caps. 0 = every row, and with --json "bound" is still written (limit 0, truncated false), so a call that passes --limit always gets one shape. git.projects is sorted attention-first when --limit is given. --fields exists only on review and projects list. Not valid with --tui`)
	cmd.Flags().BoolVar(&strict, "strict", false, "exit 1 when any section is degraded or failed (the report is still written)")
	cmd.Flags().DurationVar(&timeout, "timeout", statusDefaultTimeout, "deadline for each section; a section that misses it is reported as failed")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "prs: "+refreshFlagUsage)
	cmd.Flags().BoolVar(&asTUI, "tui", false, "open the cockpit: the sections on one screen, refreshing in place (needs a terminal)")
	return cmd
}

// collectStatus runs the four sources concurrently, each under timeout.
func collectStatus(ctx context.Context, src statusSources, timeout time.Duration) statusReportJSON {
	var r statusReportJSON
	var wg sync.WaitGroup
	wg.Go(func() { r.Git = status.Collect(ctx, timeout, src.Git) })
	wg.Go(func() { r.PRs = status.Collect(ctx, timeout, src.PRs) })
	wg.Go(func() { r.Clean = status.Collect(ctx, timeout, src.Clean) })
	wg.Go(func() { r.Bench = status.Collect(ctx, timeout, src.Bench) })
	wg.Wait()
	return r
}

// notOK counts the sections that are not StateOK.
func (r statusReportJSON) notOK() int {
	n := 0
	for _, s := range []status.State{r.Git.State, r.PRs.State, r.Clean.State, r.Bench.State} {
		if s != status.StateOK {
			n++
		}
	}
	return n
}

// newStatusGit folds a discovery result into the git section.
func newStatusGit(root string, found []projects.Project) statusGitJSON {
	g := statusGitJSON{Root: root, Total: len(found), Projects: make([]statusProjectJSON, 0, len(found))}
	for _, p := range found {
		g.Projects = append(g.Projects, statusProjectJSON{Name: p.Name, Path: p.Dir, Status: p.Status})
		switch p.Status.State {
		case projects.StatusNotRepo:
			g.NotARepo++
		case projects.StatusOK:
			dirty := p.Status.Modified > 0 || p.Status.Untracked > 0
			if dirty {
				g.Dirty++
			}
			if p.Status.Ahead > 0 {
				g.Ahead++
			}
			if !dirty && p.Status.Ahead == 0 {
				g.Clean++
			}
		default:
			g.Unknown++
		}
	}
	return g
}

// newStatusClean folds a clean dry-run preview into the clean section.
func newStatusClean(root string, preview cleanpkg.Result) statusCleanJSON {
	reclaimable := countReclaimable(preview.Items)
	return statusCleanJSON{
		Root:                  root,
		TotalReclaimableBytes: preview.TotalReclaimable,
		Reclaimable:           reclaimable,
		Skipped:               len(preview.Items) - reclaimable,
	}
}

// statusSectionView is one section as both human views show it: the text
// overview (renderStatus) and the cockpit (status --tui). Headline is the
// sentence after the label, computed once here so the two views cannot drift
// apart; it is "failed: <error>" for a section with no data.
type statusSectionView struct {
	Label    string
	State    status.State
	Error    string
	Notes    []string
	HasData  bool
	Headline string
	// Cause is the section's categorical failure cause (status.Section.Cause),
	// for the verdict line; never rendered.
	Cause string
	// Unset marks a section whose components are all not configured. It is
	// not a failure, and it is not healthy either, so the line renderer
	// draws the neutral skip glyph rather than ✓ (forgectl#1149).
	Unset bool
}

// The four sections in report order, as indexes into statusSectionViews.
const (
	statusIdxGit = iota
	statusIdxPRs
	statusIdxClean
	statusIdxBench
	statusSectionCount
)

// statusSectionLabels names the sections in report order. The cockpit labels
// its sections from here before any of them has loaded.
var statusSectionLabels = [statusSectionCount]string{
	statusIdxGit:   "git",
	statusIdxPRs:   "prs",
	statusIdxClean: "clean",
	statusIdxBench: "bench",
}

// statusSectionViews folds the report into its four section views, in the
// order both human views print them. A section with no data is failed
// whatever its state says.
func statusSectionViews(r statusReportJSON) [statusSectionCount]statusSectionView {
	views := [statusSectionCount]statusSectionView{
		statusIdxGit:   statusView(statusSectionLabels[statusIdxGit], r.Git.State, r.Git.Error, r.Git.Notes, r.Git.Data != nil),
		statusIdxPRs:   statusView(statusSectionLabels[statusIdxPRs], r.PRs.State, r.PRs.Error, r.PRs.Notes, r.PRs.Data != nil),
		statusIdxClean: statusView(statusSectionLabels[statusIdxClean], r.Clean.State, r.Clean.Error, r.Clean.Notes, r.Clean.Data != nil),
		statusIdxBench: statusView(statusSectionLabels[statusIdxBench], r.Bench.State, r.Bench.Error, r.Bench.Notes, r.Bench.Data != nil),
	}
	views[statusIdxGit].Cause = r.Git.Cause
	views[statusIdxPRs].Cause = r.PRs.Cause
	views[statusIdxClean].Cause = r.Clean.Cause
	views[statusIdxBench].Cause = r.Bench.Cause
	if r.Git.Data != nil {
		views[statusIdxGit].Headline = statusGitHeadline(*r.Git.Data)
	}
	if r.PRs.Data != nil {
		views[statusIdxPRs].Headline = statusPRsHeadline(*r.PRs.Data)
	}
	if r.Clean.Data != nil {
		views[statusIdxClean].Headline = statusCleanHeadline(*r.Clean.Data)
	}
	if r.Bench.Data != nil {
		views[statusIdxBench].Headline = statusBenchHeadline(*r.Bench.Data)
		if benchUnset(*r.Bench.Data) {
			views[statusIdxBench].Unset = true
			views[statusIdxBench].Headline = "not set up (optional)"
		}
	}
	return views
}

// statusView builds one section view without its headline; a failed one gets
// its "failed: <error>" headline here.
func statusView(label string, state status.State, errText string, notes []string, hasData bool) statusSectionView {
	v := statusSectionView{Label: label, State: state, Error: errText, Notes: notes, HasData: hasData}
	if !hasData || (state != status.StateOK && state != status.StateDegraded) {
		v.State = status.StateFailed
		v.HasData = false
		v.Headline = "failed: " + errText
	}
	return v
}

// renderStatus writes the human overview: one glyph-led headline per
// section, then a few indented detail rows. Every value that came from a
// filesystem, a subprocess or a server is escaped and capped here; notes and
// errors were escaped and capped by status.Collect.
func renderStatus(out io.Writer, r statusReportJSON, marks theme.Marks) {
	renderStatusCapped(out, r, marks, statusProjectRowsMax, statusPRRowsMax)
}

// renderStatusCapped is renderStatus with explicit row caps for the git and
// prs lists. A cap of 0 lists every row.
func renderStatusCapped(out io.Writer, r statusReportJSON, marks theme.Marks, projectCap, prCap int) {
	views := statusSectionViews(r)
	_, _ = fmt.Fprintf(out, "%s\n\n", statusVerdict(views))
	renderStatusSection(out, marks, views[statusIdxGit], func() { renderStatusGit(out, *r.Git.Data, projectCap) })
	renderStatusSection(out, marks, views[statusIdxPRs], func() { renderStatusPRs(out, *r.PRs.Data, prCap) })
	renderStatusSection(out, marks, views[statusIdxClean], func() {})
	renderStatusSection(out, marks, views[statusIdxBench], func() { renderStatusBench(out, *r.Bench.Data, marks) })
}

// statusVerdict is the text view's first line (forgectl#1151): which sections
// need the operator and why, so nobody reads all four to learn whether
// anything does. A degraded or failed section needs them; a section that is
// only not set up (Unset) does not. The count is of problems, one per cause:
// sections with the same cause share one reason ("git, clean (no projects
// folder)"), because a missing projects folder fails both and is one thing to
// fix. Causes are matched on the sections' Cause field, never on their
// capped error text.
func statusVerdict(views [statusSectionCount]statusSectionView) string {
	projectsMissing := ""
	if v := views[statusIdxGit]; strings.HasPrefix(v.Cause, statusCauseMissingFolder) {
		projectsMissing = v.Cause
	}
	var reasons []string
	labels := map[string][]string{}
	for _, v := range views {
		if v.Unset || v.State == status.StateOK {
			continue
		}
		r := statusReason(v, projectsMissing)
		if _, seen := labels[r]; !seen {
			reasons = append(reasons, r)
		}
		labels[r] = append(labels[r], v.Label)
	}
	if len(reasons) == 0 {
		return "nothing needs you"
	}
	parts := make([]string, 0, len(reasons))
	for _, r := range reasons {
		parts = append(parts, strings.Join(labels[r], ", ")+" ("+r+")")
	}
	noun := "problems"
	if len(reasons) == 1 {
		noun = "problem"
	}
	return fmt.Sprintf("%d %s: %s", len(reasons), noun, strings.Join(parts, "; "))
}

// statusCauseMissingFolder prefixes a section's Cause when its source failed
// because a folder it reads does not exist; the folder's absolute path
// follows. The path is compared, never rendered.
const statusCauseMissingFolder = "missing-folder:"

// withMissingFolderCause tags err with statusCauseMissingFolder when dir, the
// folder the source reads, does not exist. Any other err is returned as is.
func withMissingFolderCause(dir string, err error) error {
	if dir == "" {
		return err
	}
	abs, absErr := filepath.Abs(dir)
	if absErr != nil {
		return err
	}
	if _, statErr := os.Stat(abs); !errors.Is(statErr, fs.ErrNotExist) {
		return err
	}
	return status.WithCause(statusCauseMissingFolder+abs, err)
}

// statusVerdictReasonMaxRunes caps one reason in the verdict line; the
// section's own line below carries the whole text.
const statusVerdictReasonMaxRunes = 60

// statusReason is a short cause for one section that needs the operator, from
// its Cause (failed), its error, or its notes (degraded). projectsMissing is
// the git section's missing-folder Cause, if any, so a scan of that same
// folder reads as the same cause. Texts were escaped and capped by
// status.Collect.
func statusReason(v statusSectionView, projectsMissing string) string {
	if v.State != status.StateDegraded {
		switch e := v.Error; {
		case projectsMissing != "" && v.Cause == projectsMissing:
			return "no projects folder"
		case strings.HasPrefix(v.Cause, statusCauseMissingFolder):
			return "folder not found"
		case strings.Contains(e, "timed out"):
			return "timed out"
		case e == "":
			return "failed"
		default:
			return termsafe.SafeLineMax(e, statusVerdictReasonMaxRunes)
		}
	}
	var out []string
	for _, note := range v.Notes {
		r := noteReason(note)
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return "degraded"
	}
	return termsafe.SafeLineMax(strings.Join(out, ", "), statusVerdictReasonMaxRunes)
}

// noteReason shortens a degradation note. A gh query note,
// "<label>: query failed (<reason>; <fix>)", becomes its reason without the
// fix; the generic "run forgectl doctor" reason becomes "query failed". Any
// other note is kept up to its first ";".
func noteReason(note string) string {
	if _, rest, ok := strings.Cut(note, ": query failed ("); ok {
		reason := strings.TrimSuffix(rest, ")")
		reason, _, _ = strings.Cut(reason, ";")
		if strings.HasPrefix(reason, "run forgectl doctor") {
			return "query failed"
		}
		return reason
	}
	// ghfail.StaleNote: "<label>: refresh failed (<reason>; <fix>); showing …".
	if _, rest, ok := strings.Cut(note, ": refresh failed ("); ok {
		reason, _, _ := strings.Cut(rest, ";")
		reason = strings.TrimSuffix(reason, ")")
		if strings.HasPrefix(reason, "run forgectl doctor") {
			return "refresh failed"
		}
		return reason
	}
	if strings.HasSuffix(note, ": query failed") {
		return "query failed"
	}
	reason, _, _ := strings.Cut(note, ";")
	return reason
}

// renderStatusSection prints a section's glyph, label and headline, then
// either nothing more (a failed section) or its detail rows followed by its
// degradation notes. rows is only called when the section has data, so it may
// dereference Data.
func renderStatusSection(out io.Writer, marks theme.Marks, v statusSectionView, rows func()) {
	var glyph string
	switch {
	case v.Unset:
		glyph = marks.Skip
	case v.State == status.StateOK:
		glyph = marks.OK
	case v.State == status.StateDegraded:
		glyph = marks.Warn
	default:
		glyph = marks.Fail
	}
	_, _ = fmt.Fprintf(out, "%s %-5s  %s\n", glyph, v.Label, v.Headline)
	if !v.HasData {
		return
	}
	rows()
	for _, n := range v.Notes {
		_, _ = fmt.Fprintf(out, "    note: %s\n", n)
	}
}

// statusGitHeadline is the git section's headline: the project counts.
func statusGitHeadline(g statusGitJSON) string {
	return fmt.Sprintf("%d project(s) under %s: %d clean, %d dirty, %d ahead, %d unknown",
		g.Total, termsafe.QuotePath(g.Root), g.Clean, g.Dirty, g.Ahead, g.Unknown)
}

// statusPRsHeadline is the prs section's headline: the three dash counts,
// and how old the GitHub ones are.
func statusPRsHeadline(d prDashJSON) string {
	// A list that never loaded has no count: 0 would read as an empty inbox.
	count := func(n int, f ghFreshnessJSON, what string) string {
		if f.FetchedAt == nil && f.LastError != nil {
			return what + " not loaded"
		}
		return fmt.Sprintf("%d %s", n, what)
	}
	s := fmt.Sprintf("%d active review(s), %s, %s", len(d.ActiveReviews),
		count(len(d.AwaitingYou), d.Freshness.AwaitingYou, "awaiting you"),
		count(len(d.YourOpen), d.Freshness.YourOpen, "open by you"))
	if age := asOf(d.Freshness.AwaitingYou, d.Freshness.YourOpen); age != "" {
		s += " (" + age + ")"
	}
	return s
}

// statusCleanHeadline is the clean section's headline: the dry-run total.
func statusCleanHeadline(c statusCleanJSON) string {
	return fmt.Sprintf("%s reclaimable across %d target(s), %d skipped, under %s",
		formatBytes(c.TotalReclaimableBytes), c.Reclaimable, c.Skipped, termsafe.QuotePath(c.Root))
}

// benchUnset reports whether no bench component is configured at all.
func benchUnset(b bench.Report) bool {
	return b.Hearth.State == bench.StateNotConfigured && b.Chronicle.State == bench.StateNotConfigured
}

// statusBenchHeadline is the bench section's headline: each component's
// state.
func statusBenchHeadline(b bench.Report) string {
	parts := make([]string, 0, 2)
	for _, c := range []bench.Component{b.Hearth, b.Chronicle} {
		parts = append(parts, termsafe.SafeLineMax(c.Name, statusNameMaxRunes)+" "+termsafe.SafeLineMax(string(c.State), statusNameMaxRunes))
	}
	return strings.Join(parts, ", ")
}

// renderStatusGit prints, under the counts headline, the projects that need
// attention: dirty, ahead, or unreadable. Clean trees and plain directories
// are counted, not listed.
func renderStatusGit(out io.Writer, g statusGitJSON, rowCap int) {
	shown, hidden := 0, 0
	for _, p := range g.Projects {
		label := ""
		switch p.Status.State {
		case projects.StatusNotRepo:
			continue
		case projects.StatusOK:
			label = p.Status.Label()
			if label == "[clean]" {
				continue
			}
		default:
			label = "[status unknown]"
		}
		if rowCap > 0 && shown == rowCap {
			hidden++
			continue
		}
		shown++
		_, _ = fmt.Fprintf(out, "    %s  %s\n", termsafe.QuotePathMax(p.Name, statusNameMaxRunes), label)
	}
	if hidden > 0 {
		_, _ = fmt.Fprintf(out, "    … %d more (status --json lists every project)\n", hidden)
	}
}

// renderStatusPRs prints the PRs awaiting you under the prs headline.
func renderStatusPRs(out io.Writer, d prDashJSON, rowCap int) {
	for i, p := range d.AwaitingYou {
		if rowCap > 0 && i == rowCap {
			_, _ = fmt.Fprintf(out, "    … %d more (pr dash)\n", len(d.AwaitingYou)-i)
			break
		}
		_, _ = fmt.Fprintf(out, "    %s  %s\n",
			termsafe.SafeLineMax(p.Ref, statusNameMaxRunes), termsafe.SafeLineMax(p.Title, statusTitleMaxRunes))
	}
}

// renderStatusBench prints a reason line for each component that is not ok,
// under the headline that names every component's state, with the glyph
// vocabulary `bench status` uses. Probe details stay in bench status.
func renderStatusBench(out io.Writer, b bench.Report, marks theme.Marks) {
	for _, c := range []bench.Component{b.Hearth, b.Chronicle} {
		if c.State == bench.StateOK {
			continue
		}
		_, _ = fmt.Fprintf(out, "    %s %s — %s\n", benchGlyph(c.State, marks),
			termsafe.SafeLineMax(c.Name, statusNameMaxRunes), termsafe.SafeLineMax(c.Reason, statusReasonMaxRunes))
	}
}

// benchGlyph maps a component State onto the launch_doctor glyph vocabulary:
// ✓ healthy, ! needs attention (degraded or not-yet-configured), ✗ down.
func benchGlyph(s bench.State, marks theme.Marks) string {
	switch s {
	case bench.StateOK:
		return marks.OK
	case bench.StateUnavailable:
		return marks.Fail
	default: // degraded, not-configured
		return marks.Warn
	}
}

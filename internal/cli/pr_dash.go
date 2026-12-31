package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// errPRQueriesFailedShowingEarlier is pr dash's exit 1 when no gh query
// answered but an earlier result was shown.
var errPRQueriesFailedShowingEarlier = errors.New("every gh query failed, so the rows shown are from an earlier run; the notes say why")

// newPrDashCmd builds `forgectl pr dash`.
func newPrDashCmd(client *pr.Client, th theme.Theme) *cobra.Command {
	// err discarded: "" degrades to an empty store on read (LoadReviewed).
	reviewedPath, _ := config.PrReviewedPath()
	return newPrDashCmdForClient(client, reviewedPath, th)
}

// newPrDashCmdForClient is the test seam (mirrors newNetCmdForClient).
func newPrDashCmdForClient(client *pr.Client, reviewedPath string, th theme.Theme) *cobra.Command {
	var asJSON, refresh bool
	cmd := &cobra.Command{
		Use:   "dash",
		Short: "Dashboard: active reviews, PRs awaiting you, and your open PRs",
		Long: `dash shows three sections: the clean-room reviews you have in flight
locally, the open PRs whose review is requested of you, and your own open PRs.
Rows you've marked reviewed are dimmed (new activity auto-un-dims them).

When both gh queries fail, dash still shows the active reviews (and --json
still writes the document) and then exits 1, so empty PR sections never read
as an empty inbox; the notes on stderr say why.

A result up to a minute old is reused ([github_cache] in config.toml changes
that). Each heading says "as of HH:MM", and --refresh asks GitHub now. When a
query fails and an earlier result exists, dash shows that one, marked stale,
with a note naming the cause; when both fail it still exits 1.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			load := client.Dash
			if refresh {
				load = client.RefreshedDash
			}
			dash, notes, err := load(cmd.Context())
			if err != nil {
				return err
			}
			// Notes stay on stderr under --json too: stdout carries only the
			// document, and a degraded leg still shows as an empty array.
			renderDegradationNotes(cmd, notes)

			// Both gh sections failed: the document is still written (the
			// local active reviews are real), then the exit is 1, so empty
			// PR sections never read as an empty inbox (forgectl#1150).
			var verdict error
			// Earlier rows do not change that: GitHub answered nothing now.
			if dash.AwaitingYouFresh.LastError != nil && dash.YourOpenFresh.LastError != nil {
				verdict = errEveryPRQueryFailed
				if failedQueries(notes, "awaiting-you", "your-open") < 2 {
					verdict = errPRQueriesFailedShowingEarlier
				}
			}
			store := pr.LoadReviewed(reviewedPath, pr.WithDefaultHost(client.GitHubHost()))
			if asJSON {
				if err := writePrDashJSON(cmd.OutOrStdout(), dash, store, client.GitHubHost()); err != nil {
					return err
				}
				return jsonVerdict(verdict, true)
			}
			out := th.Writer(cmd.OutOrStdout(), os.Environ())
			errOut := cmd.ErrOrStderr()
			styles := th.Styles()

			_, _ = fmt.Fprintln(out, styles.Accent.Render("active reviews"))
			renderSessions(out, dash.ActiveReviews)
			_, _ = fmt.Fprintln(out)

			heading := func(title string, f ghcache.Freshness) {
				line := styles.Accent.Render(title)
				if s := asOf(newGhFreshnessJSON(f, client.GitHubHost())); s != "" {
					line += styles.Muted.Render(" (" + s + ")")
				}
				_, _ = fmt.Fprintln(out, line)
			}
			heading("awaiting your review", dash.AwaitingYouFresh)
			if err := renderPRTable(out, errOut, dash.AwaitingYou, store, styles.Muted, failedQueries(notes, "awaiting-you"), 1); err != nil {
				return err
			}
			_, _ = fmt.Fprintln(out)

			heading("your open PRs", dash.YourOpenFresh)
			if err := renderPRTable(out, errOut, dash.YourOpen, store, styles.Muted, failedQueries(notes, "your-open"), 1); err != nil {
				return err
			}
			return verdict
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false,
		`emit {"active_reviews":[{"ref":...,"created_at":...,"path":...,"workspace":...,"phase":...,"repair_reason":...}],"awaiting_you":[...],"your_open":[...],"freshness":{"awaiting_you":F,"your_open":F}} to stdout, each F {"fetched_at","stale","last_error"}; PR rows match pr prs --json`)
	cmd.Flags().BoolVar(&refresh, "refresh", false, refreshFlagUsage)
	return cmd
}

// prDashJSON is the --json wire shape for `pr dash`: the three sections the
// human view prints, in the same order. The two PR sections reuse the
// `pr prs --json` row so a script reads one PR shape everywhere.
type prDashJSON struct {
	ActiveReviews []prDashReviewJSON `json:"active_reviews"`
	AwaitingYou   []prRowJSON        `json:"awaiting_you"`
	YourOpen      []prRowJSON        `json:"your_open"`
	// Freshness says how old the two gh sections are (forgectl#1299).
	Freshness prDashFreshnessJSON `json:"freshness"`
}

type prDashFreshnessJSON struct {
	AwaitingYou ghFreshnessJSON `json:"awaiting_you"`
	YourOpen    ghFreshnessJSON `json:"your_open"`
}

// prDashReviewJSON is one active-review row. Workspace names the same
// three-way state renderSessions marks — "live", "missing", "none" (queued,
// preparing, or needs-repair) — plus "unclassified", which the human view prints as an
// internal error rather than letting it read as healthy.
type prDashReviewJSON struct {
	Ref          string `json:"ref"`
	CreatedAt    string `json:"created_at"`
	Path         string `json:"path"`
	Workspace    string `json:"workspace"`
	Phase        string `json:"phase"`
	RepairReason string `json:"repair_reason"`
}

// writePrDashJSON encodes the dashboard through the sanctioned termsafe seam.
// Every section encodes [] when empty, never null. The repair reason carries
// the same cap the human row applies, so a runaway reason cannot flood a
// transcript through the machine path either.
func writePrDashJSON(w io.Writer, dash pr.Dashboard, store *pr.ReviewedStore, host string) error {
	enc := termsafe.JSONEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(buildPrDashJSON(dash, store, host))
}

// buildPrDashJSON builds the `pr dash --json` document. `status --json`
// embeds the same value as its prs section, so the two cannot drift. host is
// the configured [github] host, which a last_error message names.
func buildPrDashJSON(dash pr.Dashboard, store *pr.ReviewedStore, host string) prDashJSON {
	reviews := make([]prDashReviewJSON, 0, len(dash.ActiveReviews))
	for _, s := range dash.ActiveReviews {
		reviews = append(reviews, prDashReviewJSON{
			Ref:          s.Ref().String(),
			CreatedAt:    s.CreatedAt().Format(time.RFC3339),
			Path:         s.Path(),
			Workspace:    workspaceState(s),
			Phase:        string(s.Phase()),
			RepairReason: repairReasonLine(s.RepairReason()),
		})
	}
	return prDashJSON{
		ActiveReviews: reviews,
		AwaitingYou:   prRowsJSON(dash.AwaitingYou, store),
		YourOpen:      prRowsJSON(dash.YourOpen, store),
		Freshness: prDashFreshnessJSON{
			AwaitingYou: newGhFreshnessJSON(dash.AwaitingYouFresh, host),
			YourOpen:    newGhFreshnessJSON(dash.YourOpenFresh, host),
		},
	}
}

// workspaceState names a summary's workspace availability for the JSON row,
// on the same fail-closed switch renderSessions uses.
func workspaceState(s pr.SessionSummary) string {
	switch {
	case s.IsWorkspaceNone():
		return "none"
	case s.IsWorkspaceMissing():
		return "missing"
	case s.IsWorkspaceLive():
		return "live"
	default:
		return "unclassified"
	}
}

// renderSessions prints the local active-review breadcrumbs, or "(none)".
// A record whose workspace has been deleted is shown with a trailing marker
// rather than hidden — the dashboard is where a user notices the leftover, and
// the row carries the breadcrumb path teardown takes.
//
// Only a LIVE row goes unmarked. Marking is a three-way decision on the same
// fail-closed enum `pr list` reads, not a missing/not-missing flag: an
// unclassified summary marked as nothing renders identically to a healthy
// review, which is exactly the claim it cannot make.
func renderSessions(out io.Writer, summaries []pr.SessionSummary) {
	if len(summaries) == 0 {
		_, _ = fmt.Fprintln(out, "  (none)")
		return
	}
	for _, s := range summaries {
		age := time.Since(s.CreatedAt()).Round(time.Second)
		suffix := ""
		switch {
		case s.IsWorkspaceNone():
			// queued, preparing, or needs-repair: no workspace by design. The phase note below
			// carries it; "workspace missing" is the word for damage.
		case s.IsWorkspaceMissing():
			suffix = "  (" + workspaceMissingStatus + ")"
		case s.IsWorkspaceLive():
		default:
			suffix = "  (" + workspaceUnclassifiedStatus + ")"
		}
		// The path is a FILENAME chosen on disk, so it is the one field here
		// that can carry ANSI or bidi controls; Ref is charset-constrained by
		// ParseRef. Quote it, as every other human sink in the CLI does.
		_, _ = fmt.Fprintf(out, "  %s  (%s ago)  %s%s%s\n",
			s.Ref().String(), age, termsafe.QuotePath(s.Path()), suffix, phaseNote(s))
	}
}

// phaseNote annotates a dash row with what the record SAYS about itself.
// Active is the unmarked baseline and a legacy record has no phase to
// report, so those two are the only silent cases: anything else — including
// a phase a later build adds — renders by name rather than reading as a
// healthy review.
func phaseNote(s pr.SessionSummary) string {
	switch s.Phase() {
	case "", pr.PhaseActive:
		return ""
	case pr.PhaseNeedsRepair:
		reason := repairReasonLine(s.RepairReason())
		if reason == "" {
			reason = "no reason recorded"
		}
		return "  [needs-repair: " + reason + "]"
	default:
		return "  [" + string(s.Phase()) + "]"
	}
}

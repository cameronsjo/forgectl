package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/ghfail"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// newPrPrsCmd builds `forgectl pr prs` over a freshly constructed client
// (mirrors newNetCmd). The reviewed-store path is resolved here so the command
// dims rows a prior review touched.
func newPrPrsCmd(client *pr.Client, th theme.Theme) *cobra.Command {
	// err discarded: "" degrades to an empty store on read (LoadReviewed).
	reviewedPath, _ := config.PrReviewedPath()
	return newPrPrsCmdForClient(client, reviewedPath, th)
}

// newPrPrsCmdForClient builds the command over an already-constructed client
// and an explicit reviewed-store path — the test seam (mirrors
// newNetCmdForClient) so a fake-wired *pr.Client and a temp store can be
// injected without touching the cfg-based constructor.
func newPrPrsCmdForClient(client *pr.Client, reviewedPath string, th theme.Theme) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "prs",
		Short: "List open PRs across your repos (authored, assigned, review-requested)",
		Long: `prs lists every open pull request you authored, are assigned, or have been
asked to review — a union of three gh searches. Rows you've already marked
reviewed are dimmed; new activity on the PR auto-un-dims them.

  forgectl pr prs          human table (REPO / # / TITLE / STATE)
  forgectl pr prs --json   machine-readable output for scripting

When every query fails (gh not signed in, the host unreachable) prs exits 1
rather than show an empty list; under --json the failure object's error names
each query's cause and fix.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			prs, notes, cause, err := client.PRsWithCause(cmd.Context())
			if err != nil {
				return err
			}
			// Every query failed: there is no list, and an empty one would read
			// as inbox zero (ADR-0008 rule 3, forgectl#1150). Under --json the
			// notes, which carry each query's cause and fix, go inside the one
			// failure object.
			allFailed := failedQueries(notes) == prQueryCount
			if allFailed && asJSON {
				return failureWithNotes(ghfail.WithCause(errEveryPRQueryFailed, cause), notes)
			}
			// Per-query degradation notes are diagnostics → stderr, never stdout,
			// and escaped on the way.
			renderDegradationNotes(cmd, notes)

			store := pr.LoadReviewed(reviewedPath, pr.WithDefaultHost(client.GitHubHost()))
			if asJSON {
				return emitPRsJSON(cmd.OutOrStdout(), prs, store)
			}
			out := th.Writer(cmd.OutOrStdout(), os.Environ())
			if err := renderPRTable(out, cmd.ErrOrStderr(), prs, store, th.Styles().Muted, failedQueries(notes), prQueryCount); err != nil {
				return err
			}
			if allFailed {
				return errEveryPRQueryFailed
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `emit [{"ref","repo","number","title","state","author","isDraft","updatedAt","url","reviewed"}] to stdout (an empty list is [])`)
	return cmd
}

// prRowJSON is the --json wire shape for one PR row, including the resolved
// reviewed verdict so a script needn't recompute it.
type prRowJSON struct {
	Ref       string    `json:"ref"`
	Repo      string    `json:"repo"`
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Author    string    `json:"author"`
	IsDraft   bool      `json:"isDraft"`
	UpdatedAt time.Time `json:"updatedAt"`
	URL       string    `json:"url"`
	Reviewed  bool      `json:"reviewed"`
}

// emitPRsJSON writes the PR rows as an indented JSON array to out. An empty
// result emits [] (never null), matching the projects --json contract.
func emitPRsJSON(out io.Writer, prs []pr.PR, store *pr.ReviewedStore) error {
	enc := termsafe.JSONEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(prRowsJSON(prs, store))
}

// prRowsJSON builds the PR rows `pr prs --json` and `pr dash --json` share.
// An empty input yields an empty slice, so it encodes [] rather than null.
func prRowsJSON(prs []pr.PR, store *pr.ReviewedStore) []prRowJSON {
	rows := make([]prRowJSON, 0, len(prs))
	for _, p := range prs {
		rows = append(rows, prRowJSON{
			Ref:       p.Ref.String(),
			Repo:      p.Ref.Slug(),
			Number:    p.Ref.Number,
			Title:     p.Title,
			State:     p.State,
			Author:    p.Author,
			IsDraft:   p.IsDraft,
			UpdatedAt: p.UpdatedAt,
			URL:       p.URL,
			Reviewed:  pr.Dimmed(p, store),
		})
	}
	return rows
}

// renderPRTable writes a grep-friendly REPO/#/TITLE/STATE table to out and a
// one-line count summary to errOut. failed is how many of the total queries
// behind prs failed: the count line then says nothing loaded, or that the
// list is incomplete, so a bare "0 open PRs" never reads as inbox zero when a
// query failed (forgectl#1149). Dimmed (reviewed) rows are styled per whole
// line AFTER the tabwriter flush — laying the columns out in plain text first
// so ANSI escape bytes never enter the width measurement.
func renderPRTable(out, errOut io.Writer, prs []pr.PR, store *pr.ReviewedStore, dimStyle lipgloss.Style, failed, total int) error {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "REPO\t#\tTITLE\tSTATE"); err != nil {
		return err
	}
	for _, p := range prs {
		if _, err := fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n",
			p.Ref.Slug(), p.Ref.Number, safeTitle(p.Title), prStateLabel(p)); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	// lines[0] is the header; lines[i+1] aligns to prs[i].
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if _, err := fmt.Fprintln(out, lines[0]); err != nil {
		return err
	}
	reviewed := 0
	for i, p := range prs {
		line := lines[i+1]
		if pr.Dimmed(p, store) {
			reviewed++
			line = dimStyle.Render(line)
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	switch {
	case failed == 0:
		_, _ = fmt.Fprintf(errOut, "%d open PRs (%d reviewed)\n", len(prs), reviewed)
	case failed >= total:
		_, _ = fmt.Fprintln(errOut, "PRs not loaded: the query failed (see the note above)")
	default:
		_, _ = fmt.Fprintf(errOut, "%d open PRs (%d reviewed), incomplete: %d of %d queries failed (see the notes above)\n", len(prs), reviewed, failed, total)
	}
	return nil
}

// errEveryPRQueryFailed is pr prs and pr dash's exit 1 when no gh query
// answered, so nothing was listed.
var errEveryPRQueryFailed = errors.New("every gh query failed, so nothing was listed; the notes say why")

// prQueryCount is how many gh searches pr prs unions: authored, assigned and
// review-requested (pr.Client.PRs).
const prQueryCount = 3

// failedQueries counts the notes that report a failed query for one of
// labels, or for any query when labels is empty. Notes are built by
// ghfail.Note, which starts every failure with "<label>: query failed".
func failedQueries(notes []string, labels ...string) int {
	n := 0
	for _, note := range notes {
		label, rest, ok := strings.Cut(note, ": ")
		if !ok || !strings.HasPrefix(rest, "query failed") {
			continue
		}
		if len(labels) == 0 || slices.Contains(labels, label) {
			n++
		}
	}
	return n
}

// prStateLabel renders a PR's display state: "draft" for a draft, else the
// lowercased gh state ("open"). Deliberately not SafeLine-wrapped, unlike
// reviewStateLabel: p.State comes only from GitHub's API, which constrains PR
// state to an enum — reviewStateLabel additionally ingests free-text Gitea state.
func prStateLabel(p pr.PR) string {
	if p.IsDraft {
		return "draft"
	}
	return strings.ToLower(p.State)
}

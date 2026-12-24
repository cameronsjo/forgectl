package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/githubauth"
	"github.com/cameronsjo/forgectl/internal/projects"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// newProjectsListCmd builds `forgectl projects list [query]` — the scriptable,
// no-TTY-required inventory of every project across local clones, GitHub, and
// Gitea. This is the Claude-callable contract: `--json` emits the raw record
// list to stdout; per-host degradation notes and the human summary go to
// stderr, so a `--json` pipe is never polluted by progress chatter.
func newProjectsListCmd(client *projects.Client) *cobra.Command {
	var asJSON, strict, refresh bool
	var host string
	var bound listBound
	cmd := &cobra.Command{
		Use:   "list [query]",
		Short: "List projects across local, GitHub, and Gitea (cloned + uncloned)",
		Long: "List every project across local clones, the configured GitHub host,\n" +
			"and the Gitea instance tea is logged into, marking which are checked\n" +
			"out. Each row's host is its full hostname; Gitea rows take theirs from\n" +
			"the repo's own clone URL, so no Gitea host is configured anywhere.\n\n" +
			"GitHub scope comes from [projects] owners in config.toml; leave it unset\n" +
			"and forgectl lists the repos of whoever gh is authenticated as. Every gh\n" +
			"call is pinned to the deployment's [github] host (default github.com) —\n" +
			"an ambient GH_HOST is overridden, and a non-default host requires a\n" +
			"stored `gh auth login --hostname <host>` credential.\n\n" +
			"A GitHub listing up to five minutes old is reused ([github_cache] in\n" +
			"config.toml changes that); --refresh asks GitHub now. When GitHub fails\n" +
			"and an earlier listing exists, its rows are shown with a note naming the\n" +
			"cause and their age.\n\n" +
			"Examples:\n" +
			"  forgectl projects list                         # human table, all hosts\n" +
			"  forgectl projects list --json                  # machine-readable, for scripts\n" +
			"  forgectl projects list --json --strict         # same, but exit 1 if any host degraded\n" +
			"  forgectl projects list --json --limit 50       # first 50 rows plus total and truncated\n" +
			"  forgectl projects list --json --fields host,owner,name   # only those row fields\n" +
			"  forgectl projects list --host git.example.com  # only that host's repos\n" +
			"  forgectl projects find homeclaw                # 'find' alias + a name filter",
		Args: cobra.MaximumNArgs(1),
		// Mirrors doctor: --strict can fail AFTER the --json payload is
		// written, and cobra's usage text must never follow it onto stdout.
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if err := bound.resolve(cmd); err != nil {
				return usageFailure(cmd, err, asJSON)
			}
			fields, err := bound.fieldList(projectsJSONKeys)
			if err != nil {
				return usageFailure(cmd, err, asJSON)
			}
			if fields != nil && !asJSON {
				return usageFailure(cmd, errors.New("--fields shapes the JSON rows; add --json"), asJSON)
			}

			// One stderr line names a non-default GitHub host, so a surprising
			// inventory is never silently attributable to the wrong forge. The
			// value is ResolveHost-validated at construction; termsafe guards
			// the render anyway. Stderr only — a --json pipe stays clean.
			//
			// Under --json every stderr line waits until the rows are in hand: a
			// failure's stderr is one JSON object, so the lines go inside it
			// (forgectl#1150).
			hostLine := ""
			if gh := client.GitHubHost(); gh != githubauth.DefaultHost {
				hostLine = "github host: " + safeTitle(gh)
			}
			printHostLine := func() {
				if hostLine != "" {
					// Best-effort diagnostic write, same as every stderr note here.
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), hostLine)
				}
			}
			if !asJSON {
				printHostLine()
			}

			// The bare array has no room to say its rows are stale.
			bareJSON := asJSON && !bound.set
			repos, notes, fresh, err := client.CachedInventory(ctx, refresh, bareJSON)
			// Per-host degradation notes are diagnostics → stderr, never stdout,
			// and escaped on the way: a note can carry a filesystem path or a
			// host label built from low-trust config. They render BEFORE the
			// error return for the same reason `review` does it — an
			// all-hosts failure is exactly when the per-host notes matter most.
			if !asJSON {
				renderDegradationNotes(cmd, notes)
			}
			fail := func(err error) error {
				if !asJSON {
					return err
				}
				if hostLine != "" {
					notes = append([]string{hostLine}, notes...)
				}
				return failureWithNotes(err, notes)
			}
			if err != nil {
				return fail(err)
			}

			// --host is a CLOSED allowlist over the hosts this deployment can
			// actually produce, not a free-text match: the configured GitHub
			// host, "local" for repos with no parseable origin, or any host
			// the current inventory carries. Anything else is a typo that
			// would otherwise return a confident empty list — the same shape
			// as a real "no repos there" answer.
			//
			// The allowlist is checked AFTER the inventory is built, since the
			// Gitea hosts are discovered from the rows themselves rather than
			// configured. Rejecting is worth the wait: an empty result the
			// operator reads as fact is the failure being prevented.
			if host != "" {
				known := knownHosts(repos)
				known[client.GitHubHost()] = true // valid even when it returned no rows
				if !known[strings.ToLower(host)] {
					// The operator typed this, so echoing it back (capped, #562)
					// is the whole diagnostic; the suggestion list is derived
					// from server-supplied hostnames, so it goes through termsafe.
					return fail(fmt.Errorf("unknown --host %s; this inventory has: %s",
						termsafe.QuoteArgMax(host, termsafe.ArgEchoMaxRunes), safeText(strings.Join(slices.Sorted(maps.Keys(known)), ", "))))
				}
			}
			if asJSON {
				printHostLine()
				renderDegradationNotes(cmd, notes)
			}

			github := newGhFreshnessJSON(fresh, client.GitHubHost())
			query := ""
			if len(args) == 1 {
				query = args[0]
			}
			repos = filterRepos(repos, host, query)

			if asJSON {
				if repos == nil {
					repos = []projects.Repo{}
				}
				w := window(len(repos), 0)
				if bound.set {
					w = window(len(repos), bound.limit)
				}
				kept := projectRowsJSON(repos[:w.Shown])
				var rows any = kept
				if fields != nil {
					projected, err := projectRows(kept, fields)
					if err != nil {
						return err
					}
					rows = projected
				}
				if err := emitListJSON(cmd.OutOrStdout(), rows, &bound, w, projectsNarrowFlags, notes, &github); err != nil {
					return err
				}
			} else {
				w := window(len(repos), bound.tableCap())
				if err := renderRepoTable(cmd.OutOrStdout(), cmd.ErrOrStderr(), repos[:w.Shown]); err != nil {
					return err
				}
				if s := asOf(github); s != "" {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "GitHub rows "+s)
				}
				if w.Truncated {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "note: "+w.narrowHint(projectsNarrowFlags))
				}
			}

			// --strict turns a partial inventory into a non-zero exit, so a
			// script can tell a degraded host from a small account without
			// parsing stderr (#413). The output above is still written first:
			// what did load stays usable. It judges the whole inventory, not
			// the --host/query slice, because a filtered view cannot prove the
			// failed host held nothing it would have matched. Opt-in because
			// the default stays exit 0 on a partial result, matching `review`;
			// ADR-0008 rule 3 argues for flipping both defaults together.
			if strict && len(notes) > 0 {
				// Under --json the rows on stdout are the verdict and the
				// notes already explain it (forgectl#862).
				return jsonVerdict(WithExitCode(fmt.Errorf("inventory is partial: %d degradation note(s) on stderr (--strict)", len(notes)), 1), asJSON)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `emit [{"host","owner","name","sshUrl","mirror","private","cloned","localPath","status","ssh_url","local_path"}] to stdout (an empty list is []; ssh_url and local_path repeat sshUrl and localPath); with --limit, {"truncated","total","shown","limit","hint","notes","github","items"} instead, where github is {"fetched_at","stale","last_error"}`)
	cmd.Flags().BoolVar(&refresh, "refresh", false, refreshFlagUsage)
	cmd.Flags().BoolVar(&strict, "strict", false, "exit 1 when any host produced a degradation note (output is still written)")
	cmd.Flags().StringVar(&host, "host", "", "filter by hostname (e.g. github.com, git.example.com) or \"local\"")
	bound.addFlags(cmd, projectsJSONKeys)
	return cmd
}

// projectsNarrowFlags names what a truncation hint points at: the name query
// and --host.
const projectsNarrowFlags = "a name query, --host"

// projectsJSONKeys are the row fields --fields accepts, in wire order.
var projectsJSONKeys = []string{"host", "owner", "name", "sshUrl", "mirror", "private", "cloned", "localPath", "status", "ssh_url", "local_path"}

// projectRowJSON is one `projects list --json` row: the repo, then its two
// camelCase keys again in snake_case, the spelling every other verb uses.
// Additive only (ADR-0008): sshUrl and localPath stay, so no reader breaks
// (Cameron's ruling on forgectl#1095, 2026-10-14).
type projectRowJSON struct {
	projects.Repo
	SSHURLSnake    string `json:"ssh_url,omitempty"`
	LocalPathSnake string `json:"local_path,omitempty"`
}

func projectRowsJSON(repos []projects.Repo) []projectRowJSON {
	rows := make([]projectRowJSON, 0, len(repos))
	for _, r := range repos {
		rows = append(rows, projectRowJSON{Repo: r, SSHURLSnake: r.SSHURL, LocalPathSnake: r.LocalPath})
	}
	return rows
}

// filterRepos narrows the inventory by host and/or a case-insensitive name
// substring. Either filter empty means "don't filter on it".
func filterRepos(repos []projects.Repo, host, query string) []projects.Repo {
	if host == "" && query == "" {
		return repos
	}
	// Host comparison is case-insensitive even though canonicalHost normalizes
	// every value it produces: the operator types this one, and a --host
	// GitHub.com that silently matched nothing would read as "no repos there".
	h := strings.ToLower(host)
	q := strings.ToLower(query)
	out := make([]projects.Repo, 0, len(repos))
	for _, r := range repos {
		if h != "" && !hostMatches(r, h) {
			continue
		}
		if q != "" && !repoMatchesQuery(r, q) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// hostMatches reports whether r belongs to the lowercased host filter, with
// "local" naming the repos that have no parseable origin (Host == "").
func hostMatches(r projects.Repo, host string) bool {
	if host == localHostFilter {
		return r.Host == ""
	}
	return strings.ToLower(r.Host) == host
}

// localHostFilter is the --host value naming repos with no parseable origin.
// They have an empty Host, which is not a value an operator can type.
const localHostFilter = "local"

// knownHosts returns the set of --host values valid for this inventory: every
// host actually present, plus "local" when any origin-less repo is in it.
func knownHosts(repos []projects.Repo) map[string]bool {
	out := make(map[string]bool, 4)
	for _, r := range repos {
		if r.Host == "" {
			out[localHostFilter] = true
			continue
		}
		out[strings.ToLower(r.Host)] = true
	}
	return out
}

// repoMatchesQuery reports whether r matches a lowercased name query — by repo
// name, or (for a local clone whose directory name differs from the repo name,
// e.g. a fork or renamed checkout) by its directory basename, so the project
// stays findable by the name the user actually sees on disk.
func repoMatchesQuery(r projects.Repo, q string) bool {
	if strings.Contains(strings.ToLower(r.Name), q) {
		return true
	}
	if r.LocalPath != "" && strings.Contains(strings.ToLower(filepath.Base(r.LocalPath)), q) {
		return true
	}
	return false
}

// renderRepoTable writes a grep-friendly HOST/REPO/STATUS table to out (the
// human payload) and a one-line count summary to errOut (a diagnostic).
func renderRepoTable(out, errOut io.Writer, repos []projects.Repo) error {
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "HOST\tREPO\tSTATUS"); err != nil {
		return err
	}
	cloned := 0
	for _, r := range repos {
		// Host, Owner, and Name are all server-supplied — a remote URL's
		// hostname, gh's JSON, tea's TSV columns — and this writes them to a
		// terminal. Host reaches here for EVERY row now that it is a hostname
		// rather than one of two fixed tokens, but owner and name always did.
		host := safeTitle(r.Host)
		if host == "" {
			host = "local"
		}
		status := "uncloned"
		if r.Cloned {
			cloned++
			status = strings.Trim(r.Status.Label(), "[]")
			if status == "" {
				status = "unknown"
				if r.Status.State == projects.StatusNotRepo {
					status = "not-a-repo"
				}
			}
		}
		name := safeTitle(r.Name)
		if r.Owner != "" {
			name = safeTitle(r.Owner) + "/" + name
		}
		if r.Mirror {
			name += " (mirror)"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", host, name, status); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(errOut, "%d projects (%d cloned, %d remote-only)\n",
		len(repos), cloned, len(repos)-cloned)
	return nil
}

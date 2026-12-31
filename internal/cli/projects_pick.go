package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/cameronsjo/forgectl/internal/keymap"
	"github.com/cameronsjo/forgectl/internal/projects"
	"github.com/cameronsjo/forgectl/internal/theme"
)

type projectSelectionMode uint8

const (
	projectSelectionPick projectSelectionMode = iota
	projectSelectionClone
	projectSelectionWorktree
)

var pickRepoFn = pickRepo

const projectsPickShort = "Pick a project and print its path (clones it if needed)"

// isPickerTTY reports whether `projects pick` can open its picker: it reads
// stdin and draws on stderr, so stdout is free for the path.
var isPickerTTY = func() bool {
	return interactiveTTY(
		term.IsTerminal(int(os.Stdin.Fd())),
		term.IsTerminal(int(os.Stderr.Fd())),
	)
}

// newProjectsPickCmd is the interactive workhorse over the unified cross-host
// inventory (local clones + GitHub + Gitea):
//
//   - No args: huh.NewSelect over the whole inventory.
//   - With query: fuzzy match by name; take it if unique, filtered selector if
//     multiple, error if nothing matches anywhere.
//
// Choosing an uncloned repo clones it (by host) into the projects dir first.
//
// stdout carries the chosen folder's path and nothing else, so
// cd "$(forgectl projects pick)" works: the selector draws on stderr
// (keymap.Suspendable), and so does the candidate list a caller with no
// terminal gets.
func newProjectsPickCmd(client *projects.Client, th theme.Theme) *cobra.Command {
	return &cobra.Command{
		Use:   "pick [query]",
		Short: projectsPickShort,
		Long: `Pick a project and print its folder's path, cloning it first if it is not
checked out. The path is the only thing on stdout, so this works in a shell:

  cd "$(forgectl projects pick)"

A query that names one project prints it at once. Otherwise a picker opens; it
needs a terminal on stdin and stderr, where it draws, and not on stdout. With no
terminal, forgectl writes one sanitized candidate identity per line to stderr and
exits 1; narrow to a unique project name when possible, inspect identities with
projects list --json, or rerun interactively.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()

			all, held, err := loadInventory(cmd, client)
			if err != nil {
				return err
			}
			defer held.flush()
			if len(all) == 0 {
				return fmt.Errorf("no projects found across local, GitHub, or Gitea")
			}

			candidates := all
			if len(args) == 1 {
				query := args[0]
				candidates = filterRepos(all, "", query)
				if len(candidates) == 0 {
					return fmt.Errorf("no project matching %q across local, GitHub, or Gitea", query)
				}
				if len(candidates) == 1 {
					return held.before(func() error { return printOrClone(ctx, client, cmd, candidates[0]) })
				}
				// Multiple matches → interactive selector below.
			}

			chosen, err := chooseRepo(cmd, candidates, projectSelectionPick, th, held)
			if err != nil {
				return err
			}
			return held.before(func() error { return printOrClone(ctx, client, cmd, chosen) })
		},
	}
}

func chooseRepo(cmd *cobra.Command, repos []projects.Repo, mode projectSelectionMode, th theme.Theme, held *heldNotes) (projects.Repo, error) {
	interactive, candidates := isInteractiveTTY(), cmd.OutOrStdout()
	if mode == projectSelectionPick {
		interactive, candidates = isPickerTTY(), cmd.ErrOrStderr()
	}
	if interactive {
		notes := held.take()
		r, err := pickRepoFn(repos, th, notes)
		if err != nil && !errors.Is(err, huh.ErrUserAborted) && held != nil {
			// The picker did not run to a choice: give the notes back so the
			// caller's flush still prints them.
			held.notes = notes
		}
		return r, err
	}
	if err := writeProjectCandidates(candidates, repos); err != nil {
		return projects.Repo{}, err
	}
	return projects.Repo{}, WithExitCode(projectAmbiguityError(mode, len(repos)), exitFailed)
}

func writeProjectCandidates(out io.Writer, repos []projects.Repo) error {
	for _, repo := range repos {
		if _, err := fmt.Fprintln(out, projectCandidateLine(repo)); err != nil {
			return err
		}
	}
	return nil
}

func projectCandidateLine(repo projects.Repo) string {
	var host, identity string
	if repo.Host == "" || repo.Owner == "" || repo.Name == "" {
		host = "local"
		path := repo.LocalPath
		if path == "" {
			path = "<unknown>"
		}
		identity = "path:" + safeCandidate(path)
	} else {
		host = safeCandidate(repo.Host)
		identity = safeCandidate(repo.Owner) + "/" + safeCandidate(repo.Name)
	}
	status := projectCandidateStatus(repo)
	return host + "  " + identity + "  " + safeCandidate(status)
}

func projectCandidateStatus(repo projects.Repo) string {
	var status string
	if !repo.Cloned {
		status = "uncloned"
	} else {
		if label := strings.Trim(repo.Status.Label(), "[]"); label != "" {
			status = label
		} else {
			switch repo.Status.State {
			case projects.StatusNotRepo:
				status = "not-a-repo"
			case projects.StatusUnknown:
				status = "unknown"
			default:
				status = "cloned"
			}
		}
	}
	if repo.Mirror {
		status += ", mirror"
	}
	return status
}

// safeCandidate renders one fixed-column candidate field. It is safeText
// alone: the sink used to need a second pass to neutralize the tab the old
// sanitizer deliberately preserved, and SafeLine escapes tab like every other
// non-graphic rune, so the layout rule this sink needs now falls out of the
// shared boundary rather than being maintained beside it. The free-text cap
// bounds a candidate without cutting any realistic one (#913).
func safeCandidate(s string) string {
	return safeText(s)
}

// repoPickerLabel renders one interactive picker row. It exists as its own
// function so a test can assert the label the picker actually builds — huh's
// option list is not inspectable headlessly, and a test that re-derived the
// label itself would pass no matter what the picker did.
//
// DisplayLine concatenates a repo name that, for a local project, is a
// directory basename: anyone who can create a directory under the projects dir
// chooses those bytes. The headless rendering of this same data goes through
// the boundary, and the interactive path is the more common one.
func repoPickerLabel(r projects.Repo) string {
	return safeText(r.DisplayLine())
}

func projectAmbiguityError(mode projectSelectionMode, count int) error {
	switch mode {
	case projectSelectionClone:
		return fmt.Errorf("%d projects require a clone selection, and there is no interactive terminal — get the candidate's sshUrl from `forgectl projects list --json` and pass that URL; owner/repo is exact only for GitHub candidates, and any candidate without an sshUrl (including local-only) requires an interactive rerun; candidates are on stdout", count)
	case projectSelectionWorktree:
		return fmt.Errorf("%d projects require a worktree selection, and there is no interactive terminal — get the candidate's sshUrl from `forgectl projects list --json` and pass that URL; owner/repo is exact only for GitHub candidates, and any candidate without an sshUrl (including local-only) requires an interactive rerun; candidates are on stdout", count)
	default:
		return fmt.Errorf("%d projects require a selection, and there is no interactive terminal — narrow to a unique project name when possible, or rerun interactively; inspect identities with `forgectl projects list --json`; candidates are on stderr", count)
	}
}

// printOrClone prints a repo's folder, cloning it first (by host) when it is not
// checked out. The clone progress line is a diagnostic → stderr. The path is
// printed as `projects clone` prints one: exact, so a shell can use it.
func printOrClone(ctx context.Context, client *projects.Client, cmd *cobra.Command, r projects.Repo) error {
	dir := r.LocalPath
	if !r.Cloned {
		// Best-effort diagnostic write, same as every stderr note here.
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Cloning %s/%s from %s…\n", safeTitle(r.Owner), safeTitle(r.Name), safeTitle(r.Host))
		d, err := client.Clone(ctx, r)
		if err != nil {
			return err
		}
		dir = d
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), dir)
	return err
}

// pickRepo runs huh.NewSelect over the inventory and returns the chosen repo.
// Options are keyed by Repo.Key() so the selection round-trips unambiguously
// even when the same name exists on both hosts.
func pickRepo(repos []projects.Repo, th theme.Theme, notes []string) (projects.Repo, error) {
	opts := make([]huh.Option[string], len(repos))
	byKey := make(map[string]projects.Repo, len(repos))
	for i, r := range repos {
		key := r.Key()
		// The label is escaped; the key is not. The key is the selection
		// round-trip and is never printed, so escaping it would only risk
		// breaking the lookup.
		opts[i] = huh.NewOption(repoPickerLabel(r), key)
		byKey[key] = r
	}
	var chosen string
	sel := huh.NewSelect[string]().
		Title("Projects — enter to pick, esc to cancel").
		Options(opts...).
		Value(&chosen)
	// Host failures ride in the picker's description, where they cannot push
	// the form down or share a row with it.
	if len(notes) > 0 {
		sel = sel.Description(degradationNotesBlock(notes))
	}
	err := keymap.Suspendable(huh.NewForm(huh.NewGroup(sel))).
		WithKeyMap(keymap.Cancel()).WithTheme(th.Huh()).Run()
	if err != nil {
		return projects.Repo{}, err
	}
	if r, ok := byKey[chosen]; ok {
		return r, nil
	}
	return projects.Repo{}, fmt.Errorf("no project selected")
}

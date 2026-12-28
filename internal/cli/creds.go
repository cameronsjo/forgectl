// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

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
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	clippkg "github.com/cameronsjo/forgectl/internal/clip"
	credspkg "github.com/cameronsjo/forgectl/internal/creds"
	"github.com/cameronsjo/forgectl/internal/credsui"
	envpkg "github.com/cameronsjo/forgectl/internal/env"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/redact"
	sopspkg "github.com/cameronsjo/forgectl/internal/sops"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// credsRepoEnv names the repository when --repo is not given.
const credsRepoEnv = "FORGECTL_CREDS_REPO" //nolint:gosec // G101: the name of a variable that holds a path

// credsModule declares the credentials extension (ADR-0005). It has no config
// section: the repository's own catalogue holds everything it needs to know.
var credsModule = module.Manifest{
	Name: "creds",
	Tier: module.TierExtension,
	New:  newCredsCmd,
}

// credsRuntime is what a test replaces: the two terminal checks, the screen, the
// question and the replacement itself.
type credsRuntime struct {
	stdinIsTerminal  func(io.Reader) bool
	stdoutIsTerminal func(io.Writer) bool
	screen           func(ctx context.Context, entries []credspkg.Entry, th theme.Theme) (string, error)
	confirm          func(th theme.Theme, prompt string) (bool, error)
	replace          func(ctx context.Context, r *credspkg.Replacer, root string, opt credspkg.Options) (credspkg.Result, error)
}

func productionCredsRuntime() credsRuntime {
	return credsRuntime{
		stdinIsTerminal:  docsReadInputIsTerminal,
		stdoutIsTerminal: docsReadOutputIsTerminal,
		screen:           credsui.Run,
		confirm:          confirm,
		replace: func(ctx context.Context, r *credspkg.Replacer, root string, opt credspkg.Options) (credspkg.Result, error) {
			return r.Replace(ctx, root, opt)
		},
	}
}

// credsCmd is what every creds verb shares.
type credsCmd struct {
	deps module.Deps
	rt   credsRuntime
	repo string
}

// newCredsCmd builds `forgectl creds` over the registry Deps.
func newCredsCmd(deps module.Deps) *cobra.Command {
	return newCredsCmdWith(deps, productionCredsRuntime())
}

func newCredsCmdWith(deps module.Deps, rt credsRuntime) *cobra.Command {
	c := &credsCmd{deps: deps, rt: rt}
	cmd := &cobra.Command{
		Use:   "creds",
		Short: "See every credential by name, and replace one from start to finish",
		Long: `creds lists the credentials a repository keeps in SOPS files, and replaces
one of them from start to finish. It shows names, never values, and the list
decrypts nothing.

On a terminal, a bare creds opens a screen: move, filter, press enter to
replace the selected one. Anywhere else it prints the same list as a table.

The repository needs a ` + credspkg.CatalogFile + ` at its root, which says who has
to act to replace each name. It is the one that holds the current directory, or
--repo, or ` + credsRepoEnv + `.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cat, err := c.load(cmd.Context())
			if err != nil {
				return err
			}
			if !c.interactive(cmd) || termIsDumb() {
				return writeCredsTable(cmd.OutOrStdout(), cat.Entries)
			}
			name, err := c.rt.screen(cmd.Context(), cat.Entries, deps.Theme)
			if err != nil || name == "" {
				return err
			}
			return c.runReplace(cmd, name, credsReplaceFlags{})
		},
	}
	cmd.PersistentFlags().StringVar(&c.repo, "repo", "", "the repository that holds "+credspkg.CatalogFile+" (default $"+credsRepoEnv+", then the current one)")
	cmd.AddCommand(newCredsListCmd(c), newCredsShowCmd(c), newCredsReplaceCmd(c))
	return cmd
}

func (c *credsCmd) interactive(cmd *cobra.Command) bool {
	return c.rt.stdinIsTerminal(cmd.InOrStdin()) && c.rt.stdoutIsTerminal(cmd.OutOrStdout())
}

// root finds the repository: the flag, the environment, then the current one.
func (c *credsCmd) root() (string, error) {
	dir := c.repo
	if dir == "" {
		dir = os.Getenv(credsRepoEnv)
	}
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", termsafe.Error(err)
		}
		if dir, err = envpkg.RepoRoot(cwd); err != nil {
			return "", errors.New("not in a repository; name one with --repo or " + credsRepoEnv)
		}
	}
	return filepath.Abs(dir)
}

// load reads names, dates and readers. All of it comes from the checkout as it
// is, so it works offline.
func (c *credsCmd) load(ctx context.Context) (*credspkg.Catalog, error) {
	root, err := c.root()
	if err != nil {
		return nil, err
	}
	cat, err := credspkg.Load(root)
	if errors.Is(err, credspkg.ErrNoCatalog) {
		return nil, WithExitCode(fmt.Errorf("no %s in %s; name the repository with --repo or %s", credspkg.CatalogFile, termsafe.QuotePath(root), credsRepoEnv), exitUsage)
	}
	if err != nil {
		return nil, termsafe.Error(err)
	}
	if err := cat.AddHistory(ctx, credsGit(c.deps.Runner)); err != nil {
		return nil, termsafe.Error(err)
	}
	files, err := gitenv.Run(ctx, c.deps.Runner, gitenv.Local, "-C", root, "ls-files", "-z", "--", "*.tmpl")
	if err != nil {
		return nil, fmt.Errorf("list the templates: %w", err)
	}
	if err := cat.AddReaders(strings.FieldsFunc(files, func(r rune) bool { return r == 0 })); err != nil {
		return nil, termsafe.Error(err)
	}
	return cat, nil
}

// credJSON is one credential on the wire: names and dates, never a value.
type credJSON struct {
	Name             string   `json:"name"`
	Store            string   `json:"store"`
	Group            string   `json:"group"`
	UsedBy           []string `json:"used_by"`
	Changed          *string  `json:"changed"`
	ChangedOrEarlier bool     `json:"changed_or_earlier"`
	Expires          string   `json:"expires"`
	Replaceable      bool     `json:"replaceable"`
	How              string   `json:"how"`
	Note             string   `json:"note"`
}

func toCredJSON(e credspkg.Entry) credJSON {
	out := credJSON{
		Name: e.Name, Store: e.Store, Group: string(e.Who), UsedBy: e.Readers,
		ChangedOrEarlier: e.Changed.OrEarlier, Expires: e.Expires,
		Replaceable: e.CanReplace() == nil, How: credsui.HowTo(e), Note: e.Note,
	}
	if out.UsedBy == nil {
		out.UsedBy = []string{}
	}
	if !e.Changed.At.IsZero() {
		day := e.Changed.At.Local().Format(time.DateOnly)
		out.Changed = &day
	}
	return out
}

func writeCredsTable(out io.Writer, entries []credspkg.Entry) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "NAME\tGROUP\tCHANGED\tEXPIRES\tUSED BY")
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return safeText(s)
	}
	for _, e := range entries {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", safeText(e.Name), credsui.GroupLabel(e.Who), e.Changed, dash(e.Expires), dash(strings.Join(e.Readers, ",")))
	}
	return w.Flush()
}

func newCredsListCmd(c *credsCmd) *cobra.Command {
	var asJSON bool
	var group string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List every credential by name — never a value",
		Long: `list prints every credential: its group, when its slot last changed, when it
expires, and what reads it. It decrypts nothing.

The date comes from Git. It says "or earlier" when one commit re-encrypted many
slots at once, or when a shallow clone ends there.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if group != "" && !slices.Contains(credspkg.Groups(), credspkg.Who(group)) {
				return WithExitCode(fmt.Errorf("--group must be one of %s", credsGroupNames()), exitUsage)
			}
			cat, err := c.load(cmd.Context())
			if err != nil {
				return err
			}
			entries := cat.Entries
			if group != "" {
				entries = slices.DeleteFunc(slices.Clone(entries), func(e credspkg.Entry) bool { return string(e.Who) != group })
			}
			if !asJSON {
				return writeCredsTable(cmd.OutOrStdout(), entries)
			}
			rows := make([]credJSON, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, toCredJSON(e))
			}
			enc := termsafe.JSONEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(map[string][]credJSON{"credentials": rows})
		},
	}
	cmd.Flags().StringVar(&group, "group", "", "only one group: "+credsGroupNames())
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit the list as JSON — names and dates, never values")
	return cmd
}

func credsGroupNames() string {
	names := make([]string, 0, len(credspkg.Groups()))
	for _, g := range credspkg.Groups() {
		names = append(names, string(g))
	}
	return strings.Join(names, ", ")
}

func newCredsShowCmd(c *credsCmd) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "show <name>",
		Short:        "Show what is known about one credential — never its value",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cat, err := c.load(cmd.Context())
			if err != nil {
				return err
			}
			e, err := cat.Find(args[0])
			if err != nil {
				return termsafe.Error(err)
			}
			if asJSON {
				enc := termsafe.JSONEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(toCredJSON(e))
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), safeText(e.Name))
			for _, f := range credsui.Facts(e) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "  %-10s%s\n", f.Label, safeText(f.Text))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit it as JSON — names and dates, never the value")
	return cmd
}

type credsReplaceFlags struct {
	clipboard, prOnly, yes, dryRun, asJSON bool
}

func newCredsReplaceCmd(c *credsCmd) *cobra.Command {
	var f credsReplaceFlags
	cmd := &cobra.Command{
		Use:   "replace <name>",
		Short: "Replace one credential: write it, merge it, deploy it, test it",
		Long: `replace changes one credential from start to finish:

  1. makes the new value, or takes yours without showing it
  2. tests a pasted one at its service, before anything changes
  3. writes it into a scratch checkout of main, and proves only that slot moved
  4. asks you once, then opens a pull request on a creds/ branch
  5. merges when the required checks pass, and deploys
  6. tests that the new value works and the old one is refused

If the service refuses the new value after the deploy, the old one goes back
the same way. If main moves meanwhile, the change is written again on top of it.

A value comes from a no-echo prompt, piped stdin or --clipboard, never argv. It
is never printed or logged. Off a terminal, --pr-only opens the pull request and
stops there, and --yes goes all the way.

A locked name is refused, and so is one that needs a change in more than one
place. ` + "`forgectl creds show <name>`" + ` says which it is.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.runReplace(cmd, args[0], f)
		},
	}
	cmd.Flags().BoolVar(&f.clipboard, "clipboard", false, "read the new value from the clipboard (wins over piped stdin)")
	cmd.Flags().BoolVar(&f.prOnly, "pr-only", false, "open the pull request and stop; nothing goes live")
	cmd.Flags().BoolVar(&f.yes, "yes", false, "don't ask before it goes live")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "say what would happen, and change nothing")
	cmd.Flags().BoolVar(&f.asJSON, "json", false, "emit the outcome as JSON — never a value; needs --yes, --pr-only or --dry-run")
	return cmd
}

// credReplaceJSON is a replacement's outcome on the wire.
type credReplaceJSON struct {
	Name        string `json:"name"`
	Stage       string `json:"stage"`
	PullRequest string `json:"pull_request"`
	NewValue    string `json:"new_value"`
	OldValue    string `json:"old_value"`
	Next        string `json:"next"`
	Error       string `json:"error"`
}

func (c *credsCmd) runReplace(cmd *cobra.Command, name string, f credsReplaceFlags) error {
	if f.yes && f.prOnly {
		return WithExitCode(errors.New("use --yes or --pr-only, not both"), exitUsage)
	}
	// Before any input is read: with nobody to ask, the caller says how far to go.
	ask := !f.yes && !f.prOnly
	if ask && !f.dryRun && (f.asJSON || !c.interactive(cmd)) {
		return WithExitCode(errors.New("nobody to ask here: add --pr-only to open the pull request, or --yes to go live"), exitUsage)
	}
	root, err := c.root()
	if err != nil {
		return err
	}
	cat, err := credspkg.Load(root)
	if err != nil {
		return termsafe.Error(err)
	}
	entry, err := cat.Find(name)
	if err != nil {
		return termsafe.Error(err)
	}
	if err := entry.CanReplace(); err != nil {
		return termsafe.Error(err)
	}
	if f.dryRun {
		return writeCredsDryRun(cmd.OutOrStdout(), entry, f)
	}
	if err := c.canTakeValue(cmd, entry, f); err != nil {
		return err
	}
	if c.deps.SensitiveRunner == nil {
		return errors.New("the sops writer has no execution seam wired; this is a forgectl bug, please report it")
	}
	useDefaultAgeKey()

	say := func(line string) { _, _ = fmt.Fprintln(cmd.ErrOrStderr(), safeText(line)) }
	replacer := &credspkg.Replacer{
		Run:     c.deps.Runner,
		Git:     credsGit(c.deps.Runner),
		Write:   sopsSlotWriter(sopspkg.NewClient(c.deps.SensitiveRunner)),
		Failure: credsFailure,
		Say:     say,
		Confirm: func(p credspkg.Plan) (bool, error) {
			if !ask {
				return true, nil
			}
			return c.rt.confirm(c.deps.Theme, credsQuestion(p))
		},
	}
	res, err := c.rt.replace(cmd.Context(), replacer, root, credspkg.Options{
		Name:   entry.Name,
		PROnly: f.prOnly,
		Value: func() (string, error) {
			// Again, because main's catalogue may ask for a value where this checkout's makes one.
			if err := c.canTakeValue(cmd, credspkg.Entry{}, f); err != nil {
				return "", err
			}
			return c.newValue(cmd, entry, f.clipboard)
		},
	})
	if errors.Is(err, credspkg.ErrDeclined) {
		return noteCancelled(cmd.OutOrStdout())
	}
	return writeCredsOutcome(cmd, entry, cat.After, res, err, f.asJSON)
}

// canTakeValue refuses a run that would stop at a hidden prompt nobody expects:
// --yes and --json both say not to ask, and a prompt needs a terminal both ways.
func (c *credsCmd) canTakeValue(cmd *cobra.Command, entry credspkg.Entry, f credsReplaceFlags) error {
	if entry.Make != "" || f.clipboard || !isTerminal() {
		return nil
	}
	if f.yes || f.asJSON || !c.interactive(cmd) {
		return WithExitCode(errors.New("this one needs a value: pipe it in, or add --clipboard"), exitUsage)
	}
	return nil
}

// newValue takes the operator's value. The prompt names no argument, for the
// reason resolveSetValue gives.
func (c *credsCmd) newValue(cmd *cobra.Command, entry credspkg.Entry, clipboard bool) (string, error) {
	if clipboard {
		v, err := clippkg.New(c.deps.Runner, clippkg.WithSensitive()).Paste(cmd.Context())
		return envpkg.StripPastedCR(v), err
	}
	if entry.From != "" && isTerminal() {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Make a new one at %s, then paste it here. It won't show.\n", safeText(entry.From))
	}
	return resolveSetValue(cmd)
}

func credsQuestion(p credspkg.Plan) string {
	how := "The service isn't asked first: a value made here is new to it."
	switch {
	case p.Tested == credspkg.Accepted:
		how = "The service accepts the new value."
	case p.Entry.Make == "":
		how = "There is no test for this one, so I can't tell whether the new value works."
	}
	q := fmt.Sprintf("Replace %s and take it live?\n%s", safeText(p.Entry.Name), how)
	if p.Entry.Note != "" {
		q += "\nNote: " + safeText(p.Entry.Note)
	}
	return q
}

func writeCredsDryRun(out io.Writer, e credspkg.Entry, f credsReplaceFlags) error {
	if f.asJSON {
		return termsafe.JSONEncoder(out).Encode(credReplaceJSON{Name: e.Name, Stage: "dry_run", NewValue: "no_test", OldValue: "no_test"})
	}
	value := "make a new value"
	if e.Make == "" {
		value = "ask you for the new value, and test it at its service"
	}
	last := "merge it when the required checks pass, deploy it, and test the new value and the old one"
	if f.prOnly {
		last = "stop there"
	}
	_, err := fmt.Fprintf(out, "Would %s, write it to %s in %s, open a pull request, and %s. Nothing has changed.\n", value, safeText(e.Name), safeText(e.Store), last)
	return err
}

func writeCredsOutcome(cmd *cobra.Command, e credspkg.Entry, after string, res credspkg.Result, err error, asJSON bool) error {
	if res.Stage != credspkg.StageLive || err != nil {
		after = ""
	}
	if asJSON {
		out := credReplaceJSON{Name: res.Name, Stage: string(res.Stage), PullRequest: res.PullRequest, NewValue: res.New.JSON(), OldValue: res.Old.JSON(), Next: after}
		if err != nil {
			out.Error = termsafe.Error(err).Error()
		}
		if werr := termsafe.JSONEncoder(cmd.OutOrStdout()).Encode(out); werr != nil {
			return werr
		}
		return jsonVerdict(err, true)
	}
	if err != nil {
		return termsafe.Error(err)
	}
	w := cmd.OutOrStdout()
	if res.Stage == credspkg.StageOpen {
		_, _ = fmt.Fprintf(w, "The pull request is open and nothing is live: %s\n", safeText(res.PullRequest))
		return nil
	}
	_, _ = fmt.Fprintf(w, "%s is replaced and live.\n", safeText(e.Name))
	switch res.New {
	case credspkg.Accepted:
		_, _ = fmt.Fprintln(w, "  The new value works.")
	default:
		_, _ = fmt.Fprintln(w, "  There is no test for this one, so check the service yourself.")
	}
	switch {
	case res.Old == credspkg.Refused:
		_, _ = fmt.Fprintln(w, "  The old one is refused.")
	case res.Old == credspkg.Accepted && e.From != "":
		_, _ = fmt.Fprintf(w, "  The old one still works. Revoke it at %s.\n", safeText(e.From))
	case res.Old == credspkg.Accepted:
		_, _ = fmt.Fprintln(w, "  The old one still works, which it should not. Look at the service.")
	case res.New == credspkg.Accepted:
		_, _ = fmt.Fprintln(w, "  I got no clear answer about the old one.")
	}
	if after != "" {
		_, _ = fmt.Fprintf(w, "  Next: %s\n", safeText(after))
	}
	return nil
}

// sopsSlotWriter writes through the same proven path as `env set --sops`.
func sopsSlotWriter(client sopsSetter) func(ctx context.Context, root, store, name, value string) error {
	return func(ctx context.Context, root, store, name, value string) error {
		target, err := envpkg.ResolveTarget(filepath.Join(root, store), root)
		if err != nil {
			return err
		}
		defer target.Close()
		_, err = client.SetValue(ctx, target, name, value)
		return err
	}
}

// credsGit runs git offline unless the call means to reach a remote.
func credsGit(run exec.Runner) credspkg.Git {
	return func(ctx context.Context, remote bool, args ...string) (string, error) {
		if remote {
			return gitenv.RunRefusing(ctx, run, gitenv.Transport, []string{"ext", "fd"}, args...)
		}
		return gitenv.Run(ctx, run, gitenv.Local, args...)
	}
}

func credsFailure(err error) credspkg.Failure {
	var failed *exec.CommandError
	if errors.As(err, &failed) {
		return credspkg.Failure{ExitCode: failed.ExitCode, Output: redact.Stdout(failed.Output)}
	}
	return credspkg.Failure{ExitCode: -1}
}

// useDefaultAgeKey points sops at ~/.config/sops/age/keys.txt when nothing else
// does. That is sops' default everywhere but macOS.
func useDefaultAgeKey() {
	for _, key := range []string{"SOPS_AGE_KEY", "SOPS_AGE_KEY_FILE", "SOPS_AGE_KEY_CMD"} {
		if os.Getenv(key) != "" {
			return
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	path := filepath.Join(home, ".config", "sops", "age", "keys.txt")
	if _, err := os.Stat(path); err == nil {
		_ = os.Setenv("SOPS_AGE_KEY_FILE", path)
	}
}

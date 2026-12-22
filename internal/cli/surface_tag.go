package cli

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface tag <name>` stamps display tokens on a worker's pane.
// Legacy herdr adapter moved to a plugin (#1518), and hc has no sidebar
// metadata yet; token validation stays here so usage errors remain uniform.

const (
	maxTokenKeyLen     = 32
	maxTokenValueLen   = 80
	maxTokensPerReport = 16
)

var errBadToken = errors.New("bad display token")

func checkTokenKey(k string) error {
	if k == "" || len(k) > maxTokenKeyLen {
		return fmt.Errorf("%w: token key %q must be 1-%d characters", errBadToken, termsafe.SafeLineMax(k, 64), maxTokenKeyLen)
	}
	if k[0] == '-' {
		return fmt.Errorf("%w: token key %q must not start with '-'", errBadToken, termsafe.SafeLineMax(k, 64))
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("%w: token key %q has invalid character", errBadToken, termsafe.SafeLineMax(k, 64))
		}
	}
	return nil
}

func checkTokenValue(k, v string) error {
	if v == "" || utf8.RuneCountInString(v) > maxTokenValueLen || !utf8.ValidString(v) {
		return fmt.Errorf("%w: token %s value must be 1-%d valid UTF-8 characters", errBadToken, k, maxTokenValueLen)
	}
	if strings.TrimSpace(v) != v {
		return fmt.Errorf("%w: token %s value must not have leading or trailing space", errBadToken, k)
	}
	if termsafe.SafeLineMax(v, maxTokenValueLen) != v {
		return fmt.Errorf("%w: token %s value contains control, bidi, or invisible characters", errBadToken, k)
	}
	return nil
}

func checkTagTokens(set map[string]string, clearKeys []string) error {
	seen := make(map[string]bool, len(set)+len(clearKeys))
	for k, v := range set {
		if err := checkTokenKey(k); err != nil {
			return err
		}
		if err := checkTokenValue(k, v); err != nil {
			return err
		}
		seen[k] = true
	}
	for _, k := range clearKeys {
		if err := checkTokenKey(k); err != nil {
			return err
		}
		if seen[k] {
			return fmt.Errorf("%w: token %s named twice", errBadToken, k)
		}
		seen[k] = true
	}
	if len(seen) > maxTokensPerReport {
		return fmt.Errorf("%w: at most %d tokens per report", errBadToken, maxTokensPerReport)
	}
	return nil
}

// tagResult is what `surface tag --json` prints. Additive changes only
// (ADR-0008 rule 2).
type tagResult struct {
	Name    string            `json:"name"`
	PaneID  string            `json:"pane_id"`
	Set     map[string]string `json:"set"`
	Cleared []string          `json:"cleared"`
}

type tagOptions struct {
	Repo string
	// Surface is the worker surface: hc, the default and the only one accepted.
	Surface string
	Name    string
	Tokens  []string
	Clear   []string
	JSON    bool
}

func newSurfaceTagCmd(deps module.Deps) *cobra.Command {
	opts := tagOptions{}
	cmd := &cobra.Command{
		Use:   "tag <name>",
		Short: "Set or clear display tokens on a worker (hc has none, so it refuses)",
		Long: `tag is refused for every worker this build can launch: display tokens were
sidebar metadata of the legacy herdr adapter, which moved to a plugin, and hc
has none. It checks its arguments, then exits 2 and changes nothing.

--token k=v would set a token and --clear-token k clear one; each repeats, up
to 16 in all. A key is 1-32 ASCII letters, digits, '_' or '-', not starting
with '-'. A value is 1-80 characters with no control, bidi or invisible
character and no leading or trailing space. A key may appear once.

Exit 2: always.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Name = args[0]
			return runSurfaceTag(cmd, deps, opts)
		},
	}
	cmd.Flags().StringVar(&opts.Repo, "repo", ".", "repository the worker was launched from (project name or path)")
	addWorkerSurfaceFlag(cmd, &opts.Surface)
	cmd.Flags().StringArrayVar(&opts.Tokens, "token", nil, "set a display token, k=v (repeatable)")
	cmd.Flags().StringArrayVar(&opts.Clear, "clear-token", nil, "clear a display token by key (repeatable)")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, `print {"name","pane_id","set","cleared"} as JSON`)
	return cmd
}

// parseTagTokens turns --token k=v flags into a map, refusing a malformed or
// repeated key.
func parseTagTokens(tokens []string) (map[string]string, error) {
	set := make(map[string]string, len(tokens))
	for _, t := range tokens {
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			return nil, fmt.Errorf("--token %q: want k=v", termsafe.SafeLineMax(t, 120))
		}
		if err := checkTokenKey(k); err != nil {
			return nil, err
		}
		if err := checkTokenValue(k, v); err != nil {
			return nil, err
		}
		if _, dup := set[k]; dup {
			return nil, fmt.Errorf("--token %s is given twice", k)
		}
		set[k] = v
	}
	return set, nil
}

func runSurfaceTag(cmd *cobra.Command, deps module.Deps, opts tagOptions) error {
	if err := worker.ValidName(opts.Name); err != nil {
		return WithExitCode(fmt.Errorf("name: %w", err), exitUsage)
	}
	if len(opts.Tokens) == 0 && len(opts.Clear) == 0 {
		return WithExitCode(errors.New("give at least one --token k=v or --clear-token k"), exitUsage)
	}
	set, err := parseTagTokens(opts.Tokens)
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitUsage)
	}
	// The cleared keys, a key both set and cleared, and the per-report cap
	// are checked here too, before the ledger or herdr is touched.
	if err := checkTagTokens(set, opts.Clear); err != nil {
		return WithExitCode(termsafe.Error(err), exitUsage)
	}
	if err := checkWorkerSurface(opts.Surface); err != nil {
		return err
	}
	// Tags are herdr sidebar metadata tokens, which herdr-core has no
	// equivalent of yet.
	return WithExitCode(errors.New("surface tag supports herdr workers only; hc has no sidebar metadata"), exitUsage)
}

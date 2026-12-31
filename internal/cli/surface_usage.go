package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface usage <name>` reports one worker's session: a claude worker's cost
// from the transcript its ledger row records, a codex worker's tokens and
// turns from codex's session file. It reads only.

func newSurfaceUsageCmd(deps module.Deps) *cobra.Command {
	var (
		asJSON bool
		turns  bool
		repo   string
	)
	cmd := &cobra.Command{
		Use:   "usage <name>",
		Short: "Show what one worker's session used",
		Long: `usage prices the named worker's session: it reads the worker's ledger row (in
--repo's ledger for this session) and runs
"cadence-hooks metrics price" over the transcript the row records. Nothing is
asked of GitHub, so it works for a worker in a repository with no GitHub
remote. --json prints {"name","repo","harness","transcript","usage","reason"},
where usage is {"costUsd","byModel","priced","unpricedModels"} as in surface
status, or null with reason saying why. A transcript file that does not exist
yet is "transcript not found", not $0.00.

A codex worker's session is read from codex's own file for it, under
CODEX_HOME/sessions. forgectl has no codex prices, so usage has priced false
and costUsd 0, and --json adds "tokens" (input_tokens, cached_input_tokens,
output_tokens, reasoning_output_tokens, total_tokens) and "last_turn"
(id, state, started_at, ended_at, tokens). state is working, done, failed or
aborted: anything but working means the turn ended. A codex that was killed
mid-turn stays "working", so check surface wait or list as well. --turns adds
"turns", every turn. After /new or /fork in the worker, only the newest session
counts, and "note" says so. A pi worker has no usage here.

Exit 0: read (priced is false when a model had no price, and costUsd then
covers only the priced models). Exit 1: nothing read; the reason says why.
Exit 2: a usage error (no name, no such worker, --turns for a worker that is
not codex).

  forgectl surface usage fix-login
  forgectl surface usage fix-login --json
  forgectl surface usage codex-fix --turns --json`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return WithExitCode(errors.New("usage prices one worker: give its name (forgectl surface list shows the workers)"), exitUsage)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWorkerUsage(cmd, deps, repo, args[0], turns, asJSON, func(ctx context.Context, transcript string) *statusUsage {
				return priceTranscript(ctx, deps.Runner, osexec.LookPath, transcript)
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"name","repo","harness","transcript","usage","reason"} as JSON, plus "tokens", "last_turn", "turns" and "note" for a codex worker`)
	cmd.Flags().BoolVar(&turns, "turns", false, "list each turn with its tokens (codex workers only)")
	cmd.Flags().StringVar(&repo, "repo", ".", "repository the worker was launched from (project name or path)")
	return cmd
}

// workerUsageResult is what `surface usage <name> --json` prints. Additive
// changes only (ADR-0008 rule 2).
type workerUsageResult struct {
	Name       string       `json:"name"`
	Repo       string       `json:"repo"`
	Harness    string       `json:"harness"`
	Transcript string       `json:"transcript"`
	Usage      *statusUsage `json:"usage"`
	Reason     string       `json:"reason,omitempty"`
	// The rest is set for a codex worker only.
	Tokens   *worker.CodexTokens `json:"tokens,omitempty"`
	LastTurn *worker.CodexTurn   `json:"last_turn,omitempty"`
	// Turns is set, maybe to an empty list, when --turns asked for it.
	Turns *[]worker.CodexTurn `json:"turns,omitempty"`
	Note  string              `json:"note,omitempty"`
}

// runWorkerUsage reads one worker's usage from its ledger row and transcript.
// It asks nothing of GitHub (forgectl#1241).
func runWorkerUsage(cmd *cobra.Command, deps module.Deps, repo, name string, turns, asJSON bool, price func(context.Context, string) *statusUsage) error {
	if err := worker.ValidName(name); err != nil {
		return WithExitCode(fmt.Errorf("name: %w", err), exitUsage)
	}
	w, err := openWorkerLedger(cmd.Context(), cmd.ErrOrStderr(), deps, repo)
	if err != nil {
		return err
	}
	rows, err := w.led.Rows()
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	row, ok := findRow(rows, name)
	if !ok {
		return WithExitCode(fmt.Errorf("no worker named %q in %s's ledger; forgectl surface list shows the workers", name, w.top), exitUsage)
	}
	if row.Harness == "codex" {
		return reportWorkerUsage(cmd, codexWorkerUsage(row, w.top, codexHomeFor(deps.Cfg.Launch, row.Worktree), turns), asJSON)
	}
	if turns {
		return WithExitCode(fmt.Errorf("--turns reads codex workers only, and %s is not one", name), exitUsage)
	}
	return reportWorkerUsage(cmd, priceWorker(cmd.Context(), row, w.top, price), asJSON)
}

// codexHomeFor is the CODEX_HOME a codex worker in dir runs with: the matched
// launch profile's, else the inherited one, else ~/.codex. The ledger does not
// record it, so a value changed since the launch finds no session. "" when no
// home directory is known.
func codexHomeFor(lc config.LaunchConfig, dir string) string {
	home, envHome := os.Getenv("CODEX_HOME"), ""
	if p, err := launch.Resolve(lc, dir); err == nil {
		if v := p.Env["CODEX_HOME"]; v != "" {
			home = v
		}
		envHome = p.Env[homeEnvKey(runtime.GOOS)]
	}
	file := codexConfigFile(home, sessionHome(envHome))
	if file == "" {
		return ""
	}
	return filepath.Dir(file)
}

// codexWorkerUsage reads a codex worker's tokens and turns from the session
// file codex keeps for it, or says why it cannot.
func codexWorkerUsage(row worker.Row, top, codexHome string, turns bool) workerUsageResult {
	res := workerUsageResult{Name: row.Name, Repo: top, Harness: row.Harness}
	if row.Worktree == "" || codexHome == "" {
		res.Reason = "the worker's worktree or codex's home directory is not known, so its codex session cannot be found"
		return res
	}
	path, older, err := worker.FindCodexRollout(codexHome, row.Worktree, row.StartedAt)
	if errors.Is(err, worker.ErrNoCodexSession) {
		res.Reason = "no codex session for this worker in " + safePath(filepath.Join(codexHome, "sessions")) + ": it has not started a turn yet, or it ran with another CODEX_HOME"
		return res
	}
	var s worker.CodexSession
	if err == nil {
		res.Transcript = path
		s, err = worker.ReadCodexRollout(path)
	}
	if err != nil {
		res.Reason = termsafe.SafeLineMax(err.Error(), 300)
		return res
	}
	models := make([]string, 0, len(s.Models))
	for _, m := range s.Models {
		models = append(models, cleanModelName(m))
	}
	res.Usage = &statusUsage{ByModel: json.RawMessage("[]"), UnpricedModels: models}
	res.Tokens = &s.Tokens
	for i := range s.Turns {
		s.Turns[i].ID = termsafe.SafeLineMax(s.Turns[i].ID, maxModelName)
	}
	if n := len(s.Turns); n > 0 {
		res.LastTurn = &s.Turns[n-1]
	}
	if turns {
		list := append([]worker.CodexTurn{}, s.Turns...)
		res.Turns = &list
	}
	if older > 0 {
		res.Note = fmt.Sprintf("this is the newest of %d codex sessions in the worktree; the others are not counted", older+1)
	}
	return res
}

// priceWorker prices row's transcript, or says why it cannot.
func priceWorker(ctx context.Context, row worker.Row, top string, price func(context.Context, string) *statusUsage) workerUsageResult {
	res := workerUsageResult{Name: row.Name, Repo: top, Harness: row.Harness, Transcript: row.Transcript}
	switch {
	case row.Transcript == "" && row.Harness != "" && row.Harness != "claude":
		res.Reason = "a " + row.Harness + " worker records no transcript forgectl can price"
	case row.Transcript == "":
		res.Reason = "the worker's ledger row records no transcript"
	case !transcriptExists(row.Transcript):
		// Priced, a missing file would read as $0.00: the session has not
		// written it yet, or it was moved or removed.
		res.Reason = "transcript not found: the session has not written it yet, or it was moved or removed"
	default:
		if res.Usage = price(ctx, row.Transcript); res.Usage == nil {
			res.Reason = "the transcript could not be priced: cadence-hooks is not on PATH, its metrics price failed, or it answered in an unexpected shape"
		}
	}
	return res
}

// transcriptExists reports whether path names a regular file.
func transcriptExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// reportWorkerUsage prints res and exits 1 when nothing was priced. With
// --json the object on stdout is the whole answer.
func reportWorkerUsage(cmd *cobra.Command, res workerUsageResult, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		if err := writeJSON(out, res); err != nil {
			return err
		}
		if res.Usage == nil {
			return newSilentCodedError(exitFailed)
		}
		return nil
	}
	if res.Usage == nil {
		return WithExitCode(fmt.Errorf("worker %s: no usage: %s", res.Name, res.Reason), exitFailed)
	}
	if res.Tokens != nil {
		return reportCodexUsage(out, res)
	}
	u := res.Usage
	if u.Priced {
		_, err := fmt.Fprintf(out, "%s: $%.2f\n", res.Name, u.CostUSD)
		return err
	}
	_, err := fmt.Fprintf(out, "%s: partial, $%.2f for the priced models only; no price for %s\n",
		res.Name, u.CostUSD, strings.Join(u.UnpricedModels, ", "))
	return err
}

// reportCodexUsage prints a codex worker's tokens, its last turn or every
// turn, and the note.
func reportCodexUsage(out io.Writer, res workerUsageResult) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", res.Name, codexTokenText(*res.Tokens))
	if len(res.Usage.UnpricedModels) > 0 {
		fmt.Fprintf(&b, "; no price for %s", strings.Join(res.Usage.UnpricedModels, ", "))
	}
	b.WriteByte('\n')
	var list []worker.CodexTurn
	label := "turn"
	if res.Turns != nil {
		list = *res.Turns
	} else if res.LastTurn != nil {
		list, label = []worker.CodexTurn{*res.LastTurn}, "last turn"
	}
	for _, t := range list {
		at := t.StartedAt
		if t.EndedAt != nil {
			at = *t.EndedAt
		}
		fmt.Fprintf(&b, "%s: %s at %s, %s\n", label, t.State, at.UTC().Format(time.RFC3339), codexTokenText(t.Tokens))
	}
	if res.Note != "" {
		fmt.Fprintf(&b, "note: %s\n", res.Note)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func codexTokenText(t worker.CodexTokens) string {
	return fmt.Sprintf("%d tokens (%d in, %d of them cached; %d out)", t.Total, t.Input, t.CachedInput, t.Output)
}

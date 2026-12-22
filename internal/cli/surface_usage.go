package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// `surface usage <name>` prices one worker's session from the transcript its
// ledger row records. It reads only.

func newSurfaceUsageCmd(deps module.Deps) *cobra.Command {
	var (
		asJSON bool
		repo   string
	)
	cmd := &cobra.Command{
		Use:   "usage <name>",
		Short: "Price one worker's session",
		Long: `usage prices the named worker's session: it reads the worker's ledger row (in
--repo's ledger for this session) and runs
"cadence-hooks metrics price" over the transcript the row records. Nothing is
asked of GitHub, so it works for a worker in a repository with no GitHub
remote. --json prints {"name","repo","harness","transcript","usage","reason"},
where usage is {"costUsd","byModel","priced","unpricedModels"} as in surface
status, or null with reason saying why. A codex or pi worker records no
transcript, so it has no usage here; a transcript file that does not exist
yet is "transcript not found", not $0.00.

Exit 0: priced (priced is false when a model had no price, and costUsd then
covers only the priced models). Exit 1: not priced; the reason says why.
Exit 2: a usage error (no name, no such worker).

  forgectl surface usage fix-login
  forgectl surface usage fix-login --json`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return WithExitCode(errors.New("usage prices one worker: give its name (forgectl surface list shows the workers)"), exitUsage)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWorkerUsage(cmd, deps, repo, args[0], asJSON, func(ctx context.Context, transcript string) *statusUsage {
				return priceTranscript(ctx, deps.Runner, osexec.LookPath, transcript)
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"name","repo","harness","transcript","usage","reason"} as JSON`)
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
}

// runWorkerUsage prices one worker's transcript from its ledger row. It asks
// nothing of GitHub (forgectl#1241).
func runWorkerUsage(cmd *cobra.Command, deps module.Deps, repo, name string, asJSON bool, price func(context.Context, string) *statusUsage) error {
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
	return reportWorkerUsage(cmd, priceWorker(cmd.Context(), row, w.top, price), asJSON)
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
	u := res.Usage
	if u.Priced {
		_, err := fmt.Fprintf(out, "%s: $%.2f\n", res.Name, u.CostUSD)
		return err
	}
	_, err := fmt.Fprintf(out, "%s: partial, $%.2f for the priced models only; no price for %s\n",
		res.Name, u.CostUSD, strings.Join(u.UnpricedModels, ", "))
	return err
}

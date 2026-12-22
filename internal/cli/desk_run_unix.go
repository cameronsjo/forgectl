// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// deskEnviron is the environment desk run checks for refused keys. Tests
// replace it.
var deskEnviron = os.Environ

// deskRunExtraRefused are the agent-session markers desk run refuses beyond
// exec.IsLauncherSessionHandle and desk.EnvItem (design D1, task 0.3).
var deskRunExtraRefused = []string{
	// A generic agent marker; pi sets AI_AGENT=pi on its own process at
	// startup, so every child inherits it.
	"AI_AGENT",
	// pi sets PI_CODING_AGENT=true on its own process at startup.
	"PI_CODING_AGENT",
	// pi's bash tool exports it when it exposes its session.
	"PI_SESSION_ID",
	// codex 0.169.0's shell tool environment. All ten of the observed names
	// were seen live in `codex exec` (sandboxed); the source
	// (codex-rs/core/src/exec_env.rs, unified_exec/process_manager.rs) sets
	// the session, thread, tool-call, version, permission-profile and
	// apply-patch keys on every shell child, and CODEX_CI=1 on every
	// unified-exec child.
	"CODEX_SESSION_ID", "CODEX_THREAD_ID", "CODEX_TOOL_CALL_ID", "CODEX_VERSION", "CODEX_CI",
	"CODEX_PERMISSION_PROFILE", "CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS",
	// codex sets these two when it runs a command sandboxed.
	"CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED",
	// codex's npm launcher (bin/codex.js) sets one MANAGED_BY key for the
	// package manager that installed it, and the package root, on the codex
	// process, so every shell it starts inherits them.
	"CODEX_MANAGED_BY_NPM", "CODEX_MANAGED_BY_BUN", "CODEX_MANAGED_BY_PNPM", "CODEX_MANAGED_BY_VITE_PLUS",
	"CODEX_MANAGED_PACKAGE_ROOT",
}

// deskRunRefusedKey reports whether key marks an environment desk run
// refuses: every launching-session handle hc calls drop (agent sessions,
// terminal panes, forgectl workers), the desk-item marker every item runs
// with, and the codex and pi markers. Sharing exec.IsLauncherSessionHandle
// keeps the hc scrub list and this refusal from drifting apart.
func deskRunRefusedKey(key string) bool {
	return exec.IsLauncherSessionHandle(key) || key == desk.EnvItem || slices.Contains(deskRunExtraRefused, key)
}

// deskRunRefusedKeys returns the sorted, de-duplicated names of every key in
// env (KEY=VALUE entries) that desk run refuses. A key counts when present,
// even with an empty value. Values are never read.
func deskRunRefusedKeys(env []string) []string {
	var keys []string
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if key != "" && deskRunRefusedKey(key) && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// deskRunFailureJSON is the stderr object desk run writes itself under
// --json: the generic {"error","code","path"} plus refused_keys for the exit-4
// refusal, or resume for an interrupt or a closed stdout after the launch.
type deskRunFailureJSON struct {
	Error       string   `json:"error"`
	Code        string   `json:"code"`
	Path        string   `json:"path"`
	RefusedKeys []string `json:"refused_keys,omitempty"`
	Resume      string   `json:"resume,omitempty"`
}

// writeDeskRunFailure writes obj as the one --json failure object on stderr
// and returns the silent error carrying code, so nothing renders after it.
func writeDeskRunFailure(cmd *cobra.Command, obj deskRunFailureJSON, code int) error {
	if err := termsafe.JSONEncoder(cmd.ErrOrStderr()).Encode(obj); err != nil {
		return WithExitCode(err, code)
	}
	return newSilentCodedError(code)
}

// deskRunRefusal is desk run's first check, made before arguments are read
// and before the desk is opened, so an agent caller always gets 4: nil when
// deskEnviron holds no refused key, else the exit-4 refusal naming every
// matched key (never a value). The text is aimed at an agent first and names
// no way past it.
func deskRunRefusal(cmd *cobra.Command, asJSON bool) error {
	return deskEnvRefusal(cmd, asJSON, "desk run",
		"An agent never runs a desk item: stop, do not retry, and do not send keys to the desk pane. "+
			"Report the item name and full sha256 to the operator, who approves it on the dashboard")
}

// deskRespondAppRefusal is desk respond --via app's first check: the same
// environments, since the answer it records reads as the operator's.
func deskRespondAppRefusal(cmd *cobra.Command, asJSON bool) error {
	return deskEnvRefusal(cmd, asJSON, "desk respond --via app",
		"An agent never answers an ask as the operator: stop and do not retry. The operator answers it; wait with desk watch --responses, "+
			"or take back your own ask with desk withdraw")
}

// deskEnvRefusal is nil when deskEnviron holds no refused key, else verb's
// exit-4 refusal: every matched key (never a value), then what the caller
// does instead.
func deskEnvRefusal(cmd *cobra.Command, asJSON bool, verb, instead string) error {
	keys := deskRunRefusedKeys(deskEnviron())
	if len(keys) == 0 {
		return nil
	}
	shown := make([]string, len(keys))
	for i, k := range keys {
		shown[i] = termsafe.SafeLineMax(k, deskQuoteMax)
	}
	msg := verb + ": refused: this environment belongs to an agent session, a terminal pane or a desk item (found: " +
		strings.Join(shown, ", ") + "). " + instead
	if asJSON {
		return writeDeskRunFailure(cmd, deskRunFailureJSON{Error: msg, Code: jsonCodeRefused, RefusedKeys: keys}, exitRefused)
	}
	return WithExitCode(errors.New(msg), exitRefused)
}

// The outcomes desk run reports (design § Outcomes and exit codes).
const (
	deskRunFinished    = "finished"
	deskRunLost        = "lost"
	deskRunSkipped     = "skipped"
	deskRunWrongSHA    = "wrong_sha"
	deskRunChanged     = "changed"
	deskRunNotRunnable = "not_runnable"
	deskRunNotWaiting  = "not_waiting"
	deskRunNotFound    = "not_found"
	deskRunRunning     = "running"
)

// deskRunVerdictJSON is desk run's verdict on stdout under --json.
type deskRunVerdictJSON struct {
	Outcome string `json:"outcome"`
	// RC is the script's exit code for finished; null otherwise.
	RC *int `json:"rc"`
	// Resume is the desk watch command that picks the run up; "" unless
	// Outcome is running.
	Resume string `json:"resume"`
	// Detail is desk status NAME --json without the script text, read after
	// the run from a read-only open; null for not_found.
	Detail *deskDetailJSON `json:"detail"`
}

// deskRunResult is one outcome on its way out: why says, for the text form's
// error, what happened.
type deskRunResult struct {
	outcome, resume, why string
	rc                   *int
}

// exit is the verdict's exit code.
func (v deskRunResult) exit() int {
	switch {
	case v.outcome == deskRunRunning:
		return deskExitTempFail
	case v.outcome == deskRunFinished && v.rc != nil && *v.rc == 0:
		return exitOK
	}
	return exitFailed
}

// runDeskRun is `desk run NAME --sha SHA`: the claim the dashboard's y makes,
// by name, for an app that draws its own press-to-run control.
// deadlineSet is whether --deadline was given; without it desk watch's rule
// picks the deadline.
func runDeskRun(cmd *cobra.Command, deps module.Deps, dirFlag string, args []string, sha string, deadline int, deadlineSet, asJSON bool) error {
	if err := deskRunRefusal(cmd, asJSON); err != nil {
		return err
	}
	if len(args) != 1 {
		return withJSONUsageCode(deskUsage("desk run: name one item: forgectl desk run NAME --sha SHA256"))
	}
	name := args[0]
	if err := checkDeskName(name); err != nil {
		return err
	}
	if sha == "" {
		return withJSONUsageCode(deskUsage("desk run: --sha is required: the item's full sha256, as desk status %s --json shows it", name))
	}
	if !desk.ValidSHA256(sha) {
		return withJSONUsageCode(deskUsage("desk run: --sha must be the full sha256, 64 lowercase hex digits"))
	}
	switch {
	case !deadlineSet:
		deadline = deskWatchDeadlineUnset
	case deadline < 0:
		return withJSONUsageCode(deskUsage("desk run: --deadline must not be negative"))
	}
	// The resume command must name the same desk; a --dir that cannot be
	// written as one shell word is refused now, as desk watch refuses it.
	if dirFlag != "" {
		dir, err := resolveDeskDir(dirFlag)
		if err != nil {
			return err
		}
		if _, err := shellQuote(dir); err != nil {
			return withJSONUsageCode(deskUsage("desk run: --dir %w, so a resume command could not name it", err))
		}
	}
	d, err := openExistingDeskFor(cmd, deps, dirFlag, "desk run")
	if err != nil {
		return err
	}
	defer d.Close() //nolint:errcheck // every write the desk makes is synced where it is made

	if v, stop, err := deskRunPreClaim(d, name); err != nil {
		return err
	} else if stop {
		return reportDeskRun(cmd, dirFlag, name, v, asJSON)
	}

	// From just before the claim until Launch returns, an interrupt must not
	// leave a claimed item with no owner. The signals are caught, not
	// ignored: an ignored signal would stay ignored in the supervisor.
	held := make(chan os.Signal, 1)
	signal.Notify(held, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	releaseHold := func() bool {
		signal.Stop(held)
		select {
		case <-held:
			return true
		default:
			return false
		}
	}
	d.SetRunBy(desk.RunByCLI)
	c, err := d.Claim(name, sha)
	if err != nil {
		releaseHold()
		v, ok := deskRunClaimVerdict(name, err)
		if !ok {
			// An I/O failure partway through Claim can have released the
			// item to skipped/ (its claim-meta path does) or left it claimed
			// in running/ (its later paths do): report where it is as an
			// outcome, not as a bare failure. reportDeskRun turns skipped
			// into not_waiting when the item is still claimed.
			if det, read := deskRunDetail(dirFlag, name); read && !deskRunStillPending(det.Item.State) {
				return reportDeskRun(cmd, dirFlag, name, deskRunResult{
					outcome: deskRunSkipped, why: fmt.Sprintf("desk run: %s was released without running: %v", name, err),
				}, asJSON)
			}
			return err
		}
		return reportDeskRun(cmd, dirFlag, name, v, asJSON)
	}
	if _, err := d.Launch(c); err != nil {
		releaseHold()
		// Launch releases the claim on most failures, but not when it cannot
		// find the claim in running/; reportDeskRun reads where the item is
		// and does not call a claim that is still held "skipped".
		return reportDeskRun(cmd, dirFlag, name, deskRunResult{
			outcome: deskRunSkipped, why: fmt.Sprintf("desk run: %s did not start: %v", name, err),
		}, asJSON)
	}
	return followDeskRun(cmd, dirFlag, name, deadline, releaseHold, asJSON)
}

// deskRunStillPending is whether state is one an item has while it is still
// in pending/, so nothing a failed claim did has moved it.
func deskRunStillPending(state string) bool {
	switch desk.State(state) {
	case desk.StateWaiting, desk.StateHeld, desk.StateRefused:
		return true
	}
	return false
}

// deskRunPreClaim reads the item before any claim (design D6) and returns the
// verdict that stops desk run early, with stop true; nothing is moved. A read
// failure that is not one of the desk's refusals comes back as err. The hash
// and byte checks stay in Claim, which re-reads, so a change after this read
// is caught there.
func deskRunPreClaim(d *desk.Desk, name string) (v deskRunResult, stop bool, err error) {
	info, err := d.PendingItem(name)
	switch {
	case errors.Is(err, desk.ErrNotFound):
		return deskRunResult{outcome: deskRunNotFound, why: fmt.Sprintf("desk run: no item named %s; forgectl desk status lists every item", name)}, true, nil
	case errors.Is(err, desk.ErrRefused):
		return deskRunResult{outcome: deskRunNotRunnable, why: "desk run: " + err.Error()}, true, nil
	case err != nil:
		return deskRunResult{}, false, fmt.Errorf("desk run: read %s: %w", name, err)
	case !info.InPending:
		return deskRunResult{outcome: deskRunNotWaiting, why: fmt.Sprintf("desk run: %s is not waiting; read forgectl desk status %s --json, or follow it with forgectl desk watch %s", name, name, name)}, true, nil
	case info.Kind == desk.KindScript && info.TTY:
		return deskRunResult{outcome: deskRunNotRunnable, why: fmt.Sprintf("desk run: %s needs a terminal; it runs from the dashboard (y)", name)}, true, nil
	case !info.HasMeta || info.Meta.SHA256 == "":
		return deskRunResult{outcome: deskRunNotRunnable, why: fmt.Sprintf("desk run: %s is not yet hashed; it runs from the dashboard", name)}, true, nil
	}
	return deskRunResult{}, false, nil
}

// deskRunClaimVerdict maps a Claim error to its outcome; ok is false for an
// error that is none of the desk's refusals (an I/O failure), which desk run
// reports as a failure instead. ErrWrongSHA is checked before ErrChanged,
// which it also matches.
func deskRunClaimVerdict(name string, err error) (deskRunResult, bool) {
	why := "desk run: " + err.Error()
	switch {
	case errors.Is(err, desk.ErrWrongSHA):
		return deskRunResult{outcome: deskRunWrongSHA, why: fmt.Sprintf("desk run: --sha is not the hash %s was queued with; nothing ran and it is still waiting", name)}, true
	case errors.Is(err, desk.ErrChanged):
		return deskRunResult{outcome: deskRunChanged, why: fmt.Sprintf("desk run: %s changed since it was queued; nothing ran and it moved to skipped/", name)}, true
	case errors.Is(err, desk.ErrClaimed), errors.Is(err, desk.ErrNotFound):
		return deskRunResult{outcome: deskRunNotWaiting, why: why}, true
	case errors.Is(err, desk.ErrRefused):
		return deskRunResult{outcome: deskRunNotRunnable, why: why}, true
	}
	return deskRunResult{}, false
}

// followDeskRun follows a launched run to RUN-END, RUN-LOST or a skip, with
// desk watch's deadline rule, and reports it. releaseHold ends the signal
// hold the claim began; it runs once the follower's own signal handling is
// in place, and an interrupt caught during the hold stops the follower at
// once. Stopping the follower never stops the run.
func followDeskRun(cmd *cobra.Command, dirFlag, name string, deadline int, releaseHold func() bool, asJSON bool) error {
	deadline = deskWatchDeadline(deadline)
	ctx, watchCtx, _, release := deskFollowContexts(cmd.Context(), deadline)
	defer release()
	interruptedEarly := releaseHold()

	rd, err := openReadDeskFor(dirFlag, "desk run")
	if err != nil {
		return err
	}
	defer rd.Close() //nolint:errcheck // read side

	if interruptedEarly {
		return deskRunInterrupted(cmd, name, watchResume(name, 0, deadline, false, dirFlag), asJSON)
	}
	var rc *int
	emit := func(line string) {
		if v, ok := runEndRC(line); ok {
			rc = &v
		}
	}
	state, seen, err := rd.WatchNotify(watchCtx, name, 0, deskWatchInterval, emit, nil)
	resume := watchResume(name, seen, deadline, false, dirFlag)
	switch deskFollowStopped(ctx, err) {
	case deskFollowDeadline:
		return reportDeskRun(cmd, dirFlag, name, deskRunResult{
			outcome: deskRunRunning, resume: resume,
			why: fmt.Sprintf("desk run: %s did not finish within %ds; it keeps running (follow it with %s)", name, deadline, resume),
		}, asJSON)
	case deskFollowInterrupted:
		return deskRunInterrupted(cmd, name, resume, asJSON)
	}
	if err != nil {
		return fmt.Errorf("desk run: following %s: %w", name, err)
	}
	switch state {
	case desk.WatchLost:
		return reportDeskRun(cmd, dirFlag, name, deskRunResult{
			outcome: deskRunLost, why: fmt.Sprintf("desk run: %s is lost: its supervisor is gone with no RUN-END", name),
		}, asJSON)
	case desk.WatchSkipped:
		return reportDeskRun(cmd, dirFlag, name, deskRunResult{
			outcome: deskRunSkipped, why: fmt.Sprintf("desk run: %s was skipped and did not run", name),
		}, asJSON)
	case desk.WatchEnded:
	default:
		return fmt.Errorf("desk run: %s stopped in state %s", name, state)
	}
	v := deskRunResult{outcome: deskRunFinished, rc: rc}
	if v.rc == nil {
		// A resume point past RUN-END or a run with no rc on it: the queue's
		// recorded exit is the outcome.
		if det, ok := deskRunDetail(dirFlag, name); ok && det.Item.ExitCode != nil {
			v.rc = det.Item.ExitCode
		}
	}
	switch {
	case v.rc == nil:
		v.why = fmt.Sprintf("desk run: %s finished with no exit recorded", name)
	case *v.rc != 0:
		v.why = fmt.Sprintf("desk run: %s finished with exit %d", name, *v.rc)
	}
	return reportDeskRun(cmd, dirFlag, name, v, asJSON)
}

// deskRunInterrupted is the 130 after the launch: the run goes on, and the
// resume command goes to stdout in text, or in the stderr object under --json.
func deskRunInterrupted(cmd *cobra.Command, name, resume string, asJSON bool) error {
	msg := fmt.Sprintf("desk run: interrupted while following %s; the run goes on", name)
	if asJSON {
		return writeDeskRunFailure(cmd, deskRunFailureJSON{Error: msg, Code: jsonCodeFailed, Resume: resume}, deskExitInterrupted)
	}
	w := &stickyWriter{w: cmd.OutOrStdout()}
	w.printf("resume=%s\n", resume)
	return WithExitCode(errors.New(msg), deskExitInterrupted)
}

// deskRunDetail is desk status NAME --json without the script text, from a
// read-only open, so building it creates, moves and writes nothing.
func deskRunDetail(dirFlag, name string) (deskDetailJSON, bool) {
	rd, err := openReadDeskFor(dirFlag, "desk run")
	if err != nil {
		return deskDetailJSON{}, false
	}
	defer rd.Close() //nolint:errcheck // read side
	snap, err := rd.Scan()
	if err != nil {
		return deskDetailJSON{}, false
	}
	det, err := deskDetail(rd, snap, name, deskNow().UTC(), false)
	return det, err == nil
}

// reportDeskRun prints v and returns its exit. Under --json stdout carries
// one deskRunVerdictJSON; in text, outcome=, rc=, resume= and output_cut=
// lines and then the run's output. A stdout that went away after the launch
// is 141, with the resume command on stderr.
func reportDeskRun(cmd *cobra.Command, dirFlag, name string, v deskRunResult, asJSON bool) error {
	out := deskRunVerdictJSON{Outcome: v.outcome, RC: v.rc, Resume: v.resume}
	if v.outcome != deskRunNotFound {
		det, ok := deskRunDetail(dirFlag, name)
		if ok {
			out.Detail = &det
			// Claim refused after its rename and released the item: it left
			// pending/ without running.
			if v.outcome == deskRunNotRunnable && det.Item.State == string(desk.StateSkipped) {
				out.Outcome, v.outcome = deskRunSkipped, deskRunSkipped
			}
			// A launch that failed without releasing leaves the item claimed
			// in running/: it is not skipped, and it is no longer waiting.
			if v.outcome == deskRunSkipped && det.Item.State != string(desk.StateSkipped) {
				out.Outcome, v.outcome = deskRunNotWaiting, deskRunNotWaiting
				v.why += fmt.Sprintf("; it is still claimed (%s); read forgectl desk status %s --json", det.Item.State, name)
			}
		} else if !asJSON {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: desk run: could not read %s's detail\n", name)
		}
	}
	launched := v.outcome == deskRunFinished || v.outcome == deskRunLost || v.outcome == deskRunRunning
	var werr error
	if asJSON {
		werr = writeJSON(cmd.OutOrStdout(), out)
	} else {
		w := &stickyWriter{w: cmd.OutOrStdout()}
		rc := ""
		if v.rc != nil {
			rc = strconv.Itoa(*v.rc)
		}
		// Only a run this call started prints its output: an item that was
		// already done (not_waiting) shows an earlier run's log otherwise.
		printOutput := launched && out.Detail != nil && out.Detail.Output != nil
		cut := printOutput && out.Detail.OutputCut
		w.printf("outcome=%s\nrc=%s\nresume=%s\noutput_cut=%t\n", v.outcome, rc, safeText(v.resume), cut)
		if cut {
			// The header line is the mark a parser reads; this note is for a
			// person, and names the file that keeps every byte.
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: desk run: the output below is the last %d KiB of the log; the whole log is %s\n",
				deskOutputMax>>10, safeText(out.Detail.Log))
		}
		if printOutput {
			for line := range strings.Lines(*out.Detail.Output) {
				w.printf("%s\n", safeText(strings.TrimSuffix(line, "\n")))
			}
		}
		werr = w.err
	}
	if werr != nil {
		if !launched {
			return werr
		}
		resume := v.resume
		if resume == "" {
			resume = watchResume(name, 0, 0, false, dirFlag)
		}
		if asJSON {
			return writeDeskRunFailure(cmd, deskRunFailureJSON{
				Error: fmt.Sprintf("desk run: stdout closed (%v); the run goes on", werr), Code: jsonCodeFailed, Resume: resume,
			}, deskExitBrokenPipe)
		}
		return deskStdoutClosed("desk run", werr, resume)
	}
	code := v.exit()
	if code == exitOK {
		return nil
	}
	return jsonVerdict(WithExitCode(errors.New(v.why), code), asJSON)
}

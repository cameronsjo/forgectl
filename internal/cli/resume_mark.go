// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/resume/restore"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// markStampTTL is how long a mark that changed nothing skips hc entirely.
const markStampTTL = 30 * time.Second

// markHcTimeout bounds the one hc call a mark makes: a dead or wedged core
// must never stall the turn or status line that runs the writer.
const markHcTimeout = time.Second

// markStdinCap bounds a hook payload read from stdin.
const markStdinCap = 1 << 20

// newResumeMarkCmd builds `forgectl resume mark`, the writer each harness
// calls so `forgectl resume restore` can find its session after a reboot or
// an accidental close.
func newResumeMarkCmd() *cobra.Command {
	var harness, session, state string
	var hookStdin bool
	cmd := &cobra.Command{
		Use:   "mark --harness <claude|codex|pi|agy> ( --session <id> | --hook-stdin )",
		Short: "Label this hc terminal with the harness session running in it",
		Long: `mark labels the hc terminal it runs in ($HC_TERMINAL_ID) with agent.kind,
agent.session and, with --state, agent.state, so forgectl resume restore can
bring the session back after a reboot or an accidental close. hc keeps the labels
on finished and restarted terminals.

It is built for hooks and status lines: it ALWAYS EXITS 0 and prints nothing.
Outside hc it does nothing. A session id that is not a canonical lowercase UUID
is refused and logged. A mark that changes nothing within 30 seconds skips hc,
and the hc calls are bounded to one second in all.

A nested session never marks: HC_TERMINAL_ID reaches every child, so a
claude -p or SDK session (CLAUDE_CODE_ENTRYPOINT other than cli) is skipped,
and so is any mark whose terminal's foreground program is another harness.

--hook-stdin reads the hook payload on stdin and takes its session_id (Claude
Code and Codex hooks, and agy's status-line payload, all carry one). With
--state ended it also reads the payload's reason and marks ended only for an
explicit exit (prompt_input_exit, logout, clear); any other or missing reason
(a closed herdr space hangs the session up) changes nothing, so restore still
offers the session. A mark without --state clears an earlier state.

forgectl resume wire installs these hooks for Claude Code and Codex.`,
		// A hook that exits 2 blocks a Claude Code Stop: a stray argument is
		// logged and refused with exit 0 like every other refusal.
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				logMarkUsageRefusal(harness, "takes no arguments")
				return nil
			}
			runResumeMark(cmd.Context(), cmd.InOrStdin(), markRequest{
				Harness: harness, Session: session, State: state, HookStdin: hookStdin,
				Terminal: os.Getenv("HC_TERMINAL_ID"), Entrypoint: os.Getenv("CLAUDE_CODE_ENTRYPOINT"),
			}, time.Now())
			return nil
		},
	}
	cmd.Flags().StringVar(&harness, "harness", "", "harness kind: claude, codex, pi or agy")
	cmd.Flags().StringVar(&session, "session", "", "the harness session id (canonical lowercase UUID)")
	cmd.Flags().BoolVar(&hookStdin, "hook-stdin", false, "read session_id from the hook payload on stdin")
	cmd.Flags().StringVar(&state, "state", "", "ended, when the session ended on purpose")
	// A flag this forgectl does not know (a hook written by a newer one) is
	// a refusal, not a usage error: exit 2 would block the hook's Stop.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		logMarkUsageRefusal(harness, err.Error())
		return nil
	})
	return cmd
}

// logMarkUsageRefusal logs a mark refused for its own arguments, under the
// message every mark refusal uses.
func logMarkUsageRefusal(harness, reason string) {
	slog.Warn("Refused resume mark.", "harness", harness, "hc_terminal", os.Getenv("HC_TERMINAL_ID"), "reason", reason)
}

type markRequest struct {
	Harness, Session, State, Terminal string
	HookStdin                         bool
	// Entrypoint is CLAUDE_CODE_ENTRYPOINT: "cli" for an interactive Claude
	// Code session, "sdk-cli" for claude -p (set by claude itself, over an
	// inherited value), other values for the SDKs and IDE surfaces.
	Entrypoint string
	// Foreground is the harness the terminal's foreground program runs, ""
	// when it is unknown, not yet read, or no harness.
	Foreground string
}

// markClaudeInteractive is the CLAUDE_CODE_ENTRYPOINT of an interactive
// Claude Code session.
const markClaudeInteractive = "cli"

// markHookPayload is what a hook payload contributes: the session id, and
// Claude Code's SessionEnd reason.
type markHookPayload struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason"`
}

// markExplicitExit reports a SessionEnd reason that means the operator ended
// the session on purpose. Everything else, "other" and a missing reason
// included, is how a hangup reads, and an ended mark then would hide exactly
// the session a restore exists to bring back.
func markExplicitExit(reason string) bool {
	switch reason {
	case "prompt_input_exit", "logout", "clear":
		return true
	}
	return false
}

// markPlan is what a mark decides before it touches hc: the identity to
// write, or why it writes nothing.
type markPlan struct {
	ID     hcadapter.AgentIdentity
	Skip   string // "" means write
	Refuse string // non-empty: logged as a refusal
}

// planMark decides a mark from the request, the hook payload read from stdin
// (if any), the stamp file's content and age. It does no I/O.
func planMark(req markRequest, stdin markHookPayload, stamp string, stampAge time.Duration, stampOK bool) markPlan {
	if !hcadapter.ValidAddress(req.Terminal) {
		return markPlan{Skip: "not in an hc terminal"}
	}
	if !hcadapter.ValidAgentKind(req.Harness) {
		return markPlan{Refuse: "unknown harness"}
	}
	if req.State != "" && req.State != "ended" {
		return markPlan{Refuse: "state must be ended"}
	}
	session := req.Session
	if req.HookStdin {
		session = stdin.SessionID
	}
	if !hcadapter.ValidHarnessSession(session) {
		return markPlan{Refuse: "session id is not a canonical lowercase UUID"}
	}
	id := hcadapter.AgentIdentity{Kind: req.Harness, Session: session, State: req.State}
	// HC_TERMINAL_ID reaches every child, so a harness run inside another
	// one (claude -p from a Codex shell tool, say) would relabel the parent's
	// terminal with a throwaway session.
	if req.Harness == "claude" && req.Entrypoint != "" && req.Entrypoint != markClaudeInteractive {
		return markPlan{ID: id, Skip: "not an interactive Claude Code session"}
	}
	if req.Foreground != "" && req.Foreground != req.Harness {
		return markPlan{ID: id, Skip: "the terminal's foreground runs " + req.Foreground + ": a nested session"}
	}
	if req.HookStdin && req.State == "ended" && !markExplicitExit(stdin.Reason) {
		// Skip rather than mark plainly: the SessionStart and Stop marks
		// already labelled this session, and a hangup is the moment the core
		// may be going away, so the safest write is none.
		return markPlan{ID: id, Skip: "session end without an explicit exit"}
	}
	if stampOK && stampAge < markStampTTL && stamp == markStampText(req.Terminal, req.State) {
		return markPlan{ID: id, Skip: "unchanged within 30s"}
	}
	return markPlan{ID: id}
}

func markStampText(terminal, state string) string { return terminal + " " + state + "\n" }

// runResumeMark has no error return: it runs from hooks and status lines.
func runResumeMark(ctx context.Context, stdin io.Reader, req markRequest, now time.Time) {
	if !hcadapter.ValidAddress(req.Terminal) {
		return // the cheapest check first: most callers outside hc stop here
	}
	var payload markHookPayload
	if req.HookStdin {
		var p markHookPayload
		if err := json.NewDecoder(io.LimitReader(stdin, markStdinCap)).Decode(&p); err == nil {
			payload = markHookPayload{SessionID: strings.TrimSpace(p.SessionID), Reason: strings.TrimSpace(p.Reason)}
		}
	}
	stdinSession := payload.SessionID
	stampPath := ""
	var stamp string
	var age time.Duration
	stampOK := false
	if dir, err := config.ResumeMarksDir(); err == nil && hcadapter.ValidAgentKind(req.Harness) && hcadapter.ValidHarnessSession(firstNonEmpty(stdinSession, req.Session)) {
		stampPath = filepath.Join(dir, req.Harness+"-"+firstNonEmpty(stdinSession, req.Session))
		if fi, err := os.Lstat(stampPath); err == nil && fi.Mode().IsRegular() {
			// The path is <config>/resume-marks/<kind>-<uuid>, both parts validated above.
			if b, err := os.ReadFile(stampPath); err == nil { //nolint:gosec // G304: path built from validated kind and UUID only
				stamp, age, stampOK = string(b), now.Sub(fi.ModTime()), true
			}
		}
	}
	plan := planMark(req, payload, stamp, age, stampOK)
	if plan.Refuse != "" {
		slog.Warn("Refused resume mark.", "harness", req.Harness, "hc_terminal", req.Terminal, "reason", plan.Refuse)
		return
	}
	if plan.Skip != "" {
		return
	}
	a, err := newHcClient()
	if err != nil {
		slog.Warn("Encountered an error while building the hc client for resume mark.", "harness", req.Harness, "session_id", plan.ID.Session, "hc_terminal", req.Terminal, "reason", "hc unavailable")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, markHcTimeout)
	defer cancel()
	// The second plan sees what the terminal runs. An unreadable terminal
	// marks as before: the label write below fails on its own if hc is down.
	if raw, err := a.GetJSON(cctx, req.Terminal); err == nil {
		if t, err := restore.DecodeGet(raw); err == nil {
			if len(t.Foreground) == 0 {
				// hc reports no foreground while the terminal's own program
				// holds it (a harness started as the terminal's command).
				t.Foreground = t.Argv
			}
			req.Foreground = t.RunningKind()
		}
	}
	if plan = planMark(req, payload, stamp, age, stampOK); plan.Skip != "" {
		slog.Debug("Skipped resume mark.", "harness", req.Harness, "session_id", plan.ID.Session, "hc_terminal", req.Terminal, "reason", plan.Skip)
		return
	}
	if err := a.Mark(cctx, req.Terminal, plan.ID); err != nil {
		slog.Warn("Encountered an error while labelling the terminal for resume mark.", "harness", req.Harness, "session_id", plan.ID.Session, "hc_terminal", req.Terminal, "reason", err.Error())
		return
	}
	if stampPath != "" {
		writeMarkStamp(stampPath, markStampText(req.Terminal, req.State))
	}
	slog.Debug("Successfully completed resume mark.", "harness", req.Harness, "session_id", plan.ID.Session, "hc_terminal", req.Terminal, "state", req.State)
}

// writeMarkStamp writes the stamp through a temp file and rename. A failure
// only costs the next mark an hc call.
func writeMarkStamp(path, text string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mark-*")
	if err != nil {
		return
	}
	_, werr := tmp.WriteString(text)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

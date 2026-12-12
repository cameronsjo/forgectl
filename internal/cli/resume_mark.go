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
and the one hc call is bounded to one second.

--hook-stdin reads the hook payload on stdin and takes its session_id (Claude
Code and Codex hooks, and agy's status-line payload, all carry one).`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			runResumeMark(cmd.Context(), cmd.InOrStdin(), markRequest{
				Harness: harness, Session: session, State: state, HookStdin: hookStdin,
				Terminal: os.Getenv("HC_TERMINAL_ID"),
			}, time.Now())
			return nil
		},
	}
	cmd.Flags().StringVar(&harness, "harness", "", "harness kind: claude, codex, pi or agy")
	cmd.Flags().StringVar(&session, "session", "", "the harness session id (canonical lowercase UUID)")
	cmd.Flags().BoolVar(&hookStdin, "hook-stdin", false, "read session_id from the hook payload on stdin")
	cmd.Flags().StringVar(&state, "state", "", "ended, when the session ended on purpose")
	return cmd
}

type markRequest struct {
	Harness, Session, State, Terminal string
	HookStdin                         bool
}

// markHookPayload is the one field a hook payload contributes.
type markHookPayload struct {
	SessionID string `json:"session_id"`
}

// markPlan is what a mark decides before it touches hc: the identity to
// write, or why it writes nothing.
type markPlan struct {
	ID     hcadapter.AgentIdentity
	Skip   string // "" means write
	Refuse string // non-empty: logged as a refusal
}

// planMark decides a mark from the request, the session id read from stdin
// (if any), the stamp file's content and age. It does no I/O.
func planMark(req markRequest, stdinSession, stamp string, stampAge time.Duration, stampOK bool) markPlan {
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
		session = stdinSession
	}
	if !hcadapter.ValidHarnessSession(session) {
		return markPlan{Refuse: "session id is not a canonical lowercase UUID"}
	}
	id := hcadapter.AgentIdentity{Kind: req.Harness, Session: session, State: req.State}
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
	var stdinSession string
	if req.HookStdin {
		var p markHookPayload
		if err := json.NewDecoder(io.LimitReader(stdin, markStdinCap)).Decode(&p); err == nil {
			stdinSession = strings.TrimSpace(p.SessionID)
		}
	}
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
	plan := planMark(req, stdinSession, stamp, age, stampOK)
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

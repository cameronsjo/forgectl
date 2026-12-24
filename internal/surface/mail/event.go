package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

// ErrNotTurnEvent marks a hook or notify payload that is well formed but is
// not a turn boundary. A hook fires for more than turns, so callers ignore it.
var ErrNotTurnEvent = errors.New("not a turn event")

// claudeDialogs are the Claude Code notification types that mean a dialog
// waits for a person. Claude Code sends each once the dialog has gone about
// six seconds with nobody typing.
var claudeDialogs = map[string]bool{"permission_prompt": true, "elicitation_dialog": true, "elicitation_url_dialog": true}

// ParseClaudeHook reads the JSON a Claude Code hook gets on stdin. Stop ends a
// turn; UserPromptSubmit starts one. A Notification that a dialog is open, and
// StopFailure (an API error ended the turn, and no Stop follows), both leave
// the worker waiting for someone. Anything else is not a turn event.
func ParseClaudeHook(data []byte) (WorkerState, error) {
	var p struct {
		Event        string `json:"hook_event_name"`
		Notification string `json:"notification_type"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return "", fmt.Errorf("claude hook payload: %w", err)
	}
	switch p.Event {
	case "Stop":
		return StateIdle, nil
	case "UserPromptSubmit":
		return StateBusy, nil
	case "StopFailure":
		return StateWaiting, nil
	case "Notification":
		if claudeDialogs[p.Notification] {
			return StateWaiting, nil
		}
	}
	return "", fmt.Errorf("claude hook %s is %w", quoteTrunc(p.Event), ErrNotTurnEvent)
}

// reportLine matches the REPORT line a brief asks for, at the start of a line:
// the word, the brief's 12-hex marker and a colon, with any markdown emphasis.
// It is worker.FindReport's pattern without the screen's bullets, for a
// message read whole; a cli test pins the two together.
var reportLine = lazyregexp.New("^[ \\t]*[*_`]*REPORT[ \\t]+([0-9a-f]{12})[*_`]*:")

// ReportMarker is the brief marker of the REPORT line in the final message a
// turn-end payload carries (Claude Code's last_assistant_message, Codex's
// last-assistant-message), or "". The line counts as the last line, where a
// brief asks for it, or as the first line of the last paragraph, so a summary
// may wrap onto more lines. The last line wins when both are. A message that
// quotes one further up is no report. Only the marker leaves the message: none
// of its words are kept.
func ReportMarker(data []byte) string {
	var p struct {
		Claude string `json:"last_assistant_message"`
		Codex  string `json:"last-assistant-message"`
	}
	if json.Unmarshal(data, &p) != nil {
		return ""
	}
	text := p.Claude
	if text == "" {
		text = p.Codex
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	last := len(lines) - 1
	first := last
	for first > 0 && strings.TrimSpace(lines[first-1]) != "" {
		first--
	}
	for _, i := range []int{last, first} {
		if m := reportLine.FindStringSubmatch(lines[i]); m != nil {
			return m[1]
		}
	}
	return ""
}

// codexTitlePrompt opens the first input message of the internal thread
// Codex starts to name a session. That thread sends its own
// agent-turn-complete with the worker's cwd and client (spike S2, codex-cli
// 0.160.0), so it is not the worker's turn.
const codexTitlePrompt = "Generate a concise, single-line task title"

// ParseCodexNotify reads the JSON Codex passes as the last argument to its
// notify program. Only agent-turn-complete is a turn event, and not the one
// from Codex's title-generation thread. The thread id key is `thread-id`
// (spike S2); the other spellings stay accepted.
func ParseCodexNotify(data []byte) (WorkerState, string, error) {
	var p map[string]any
	if err := json.Unmarshal(data, &p); err != nil {
		return "", "", fmt.Errorf("codex notify payload: %w", err)
	}
	typ, _ := p["type"].(string)
	if typ != "agent-turn-complete" {
		return "", "", fmt.Errorf("codex notify %s is %w", quoteTrunc(typ), ErrNotTurnEvent)
	}
	if inputs, _ := p["input-messages"].([]any); len(inputs) > 0 {
		if first, _ := inputs[0].(string); strings.HasPrefix(strings.TrimSpace(first), codexTitlePrompt) {
			return "", "", fmt.Errorf("codex title-generation notify is %w", ErrNotTurnEvent)
		}
	}
	for _, k := range []string{"thread-id", "thread_id", "threadId"} {
		if v, ok := p[k].(string); ok && v != "" {
			return StateIdle, v, nil
		}
	}
	return StateIdle, "", nil
}

// ParseState maps an explicit --state flag, which the pi extension passes.
func ParseState(s string) (WorkerState, error) {
	switch WorkerState(s) {
	case StateIdle:
		return StateIdle, nil
	case StateBusy:
		return StateBusy, nil
	case StateWaiting:
		return StateWaiting, nil
	}
	return "", fmt.Errorf("state %s: want idle, busy or waiting", quoteTrunc(s))
}

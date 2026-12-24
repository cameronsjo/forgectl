package launch

import (
	"encoding/json"
	"fmt"
)

// TurnHookTimeoutSeconds is when Claude Code kills a worker's turn hook. The
// worker waits for the hook, so it bounds what a slow delivery to another
// agent can cost it. It is longer than the event's own limits together (mail's
// eventLockWait, EventFlushBudget and one last delivery of up to 15s), so the
// event normally ends by itself.
const TurnHookTimeoutSeconds = 45

// turnHookEvents are the Claude Code hooks a worker's turns are read from
// (mail.ParseClaudeHook), with the matcher of each: UserPromptSubmit starts a
// turn, Stop ends it, StopFailure is a turn an API error ended, and
// Notification says a dialog waits for a person.
var turnHookEvents = map[string]string{
	"UserPromptSubmit": "",
	"Stop":             "",
	"StopFailure":      "",
	"Notification":     "permission_prompt|elicitation_dialog|elicitation_url_dialog",
}

// withTurnHook adds command to the worker settings JSON as the hook of each
// turnHookEvents event. Claude Code runs the hooks of every settings layer, so
// the operator's own still run. Neither the built-in settings nor a
// [launch.worker] file can set hooks, so none is overwritten. An empty command
// leaves settings as is.
func withTurnHook(settings, command string) (string, error) {
	if command == "" {
		return settings, nil
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(settings), &doc); err != nil {
		return "", fmt.Errorf("launch: worker settings do not parse: %w", err)
	}
	hooks := make(map[string]any, len(turnHookEvents))
	for event, matcher := range turnHookEvents {
		group := map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": command, "timeout": TurnHookTimeoutSeconds,
		}}}
		if matcher != "" {
			group["matcher"] = matcher
		}
		hooks[event] = []any{group}
	}
	doc["hooks"] = hooks
	// termsafe:allow-raw-json harness --settings argument, never printed
	out, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("launch: worker settings do not encode: %w", err)
	}
	return string(out), nil
}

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

// turnHookEvents are the Claude Code hooks that bound a turn:
// UserPromptSubmit starts one and Stop ends it (mail.ParseClaudeHook).
var turnHookEvents = []string{"UserPromptSubmit", "Stop"}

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
	for _, event := range turnHookEvents {
		hooks[event] = []any{map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": command, "timeout": TurnHookTimeoutSeconds,
		}}}}
	}
	doc["hooks"] = hooks
	// termsafe:allow-raw-json harness --settings argument, never printed
	out, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("launch: worker settings do not encode: %w", err)
	}
	return string(out), nil
}

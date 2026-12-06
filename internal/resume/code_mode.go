package resume

// CodeModeEnv is the variable that turns on Claude Code's experimental Code
// Mode. Claude Code refuses to resume a session that was started in Code Mode
// unless the resuming process has it set to 1 (cameronsjo/forgectl#1534).
const CodeModeEnv = "CLAUDE_CODE_EXPERIMENTAL_CODE_MODE"

// replModeRecord is the transcript line Claude Code writes for Code Mode
// (measured on 2.1.337): `{"type":"repl-mode","replMode":true,"sessionId":"…"}`.
// A session started with Code Mode on writes it with true; a session that
// leaves Code Mode writes it again with false; a session that never used Code
// Mode writes none. Claude Code's own loader keys the value by sessionId and
// keeps the last one, so this does too.
type replModeRecord struct {
	Type      string `json:"type"`
	ReplMode  *bool  `json:"replMode"`
	SessionID string `json:"sessionId"`
}

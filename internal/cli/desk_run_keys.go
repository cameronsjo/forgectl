// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"slices"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/exec"
)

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

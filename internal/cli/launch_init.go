package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// launchScaffold is the [launch] section appended to config.toml by
// `forgectl launch init`. Values mirror the built-in defaults so an untouched
// scaffold is a no-op posture.
const launchScaffold = `
# ── launch: per-project Claude/Codex/Pi/Agy launcher (forgectl launch) ──────
# Resolution: expand ~, pick the [[launch.project]] whose match is the longest
# path-prefix of the real cwd, then merge over [launch.defaults].
#   scalars: project wins when set; Claude remains the compatibility default
#   env: merged, project wins on key collisions
#   add_dir: concatenated and de-duplicated
#   effort: derived from the FINAL model last, so a project overriding only
#           model re-derives — sonnet high, opus/fable medium, anything else
#           no --effort at all (your settings.json effortLevel stays in charge).
#           Set effort at either layer to override the derived level.
# Inspect the resolved profile with:  forgectl launch which

[launch]
# Local launch statistics — OFF unless you set this to true, and never turned
# on by an upgrade, a migration, or an environment variable.
#
# When on, forgectl appends one line to
# ${XDG_STATE_HOME:-~/.local/state}/forgectl/launch-usage.jsonl immediately
# before each harness exec it attempts. That line holds exactly seven fields:
#   schema_version  the row format
#   ts              a UTC timestamp, to the second
#   event           always "exec_attempt"
#   harness         "claude", "codex", "pi", "agy", or "custom" for a declared one
#   model           the resolved model, "" for the harness default
#   session_mode    new | resume | fork | unknown
#   posture         default | builder | agents
# Nothing else: no directory, project, repository, branch, session id, harness
# arguments, prompt, environment, tasks, host, user, or pid — and no hash of
# any of them.
#
# Those seven are still sensitive. Exact timestamps describe when you work, a
# model label can name an internal deployment, and the session and posture
# counts describe how you work. Aggregating locally does not change that.
#
# Nothing is uploaded: no network call, no device identifier, no import of the
# retired claunch wrapper's log. Rows are kept until you delete them. Setting
# this back to false stops new rows but neither hides nor removes old ones —
# delete them yourself, while no forgectl launch, resume, or stats is running:
#   rm -- "${XDG_STATE_HOME:-$HOME/.local/state}/forgectl/launch-usage.jsonl"
#   rm -- "${XDG_STATE_HOME:-$HOME/.local/state}/forgectl/launch-usage.jsonl.lock"
# Deletion is permanent. Read the aggregate with "forgectl launch stats"; the
# file itself is plain JSON Lines, so it is also your export.
usage_stats = false

[launch.defaults]
harness         = "claude"   # "claude" (default), "codex", "pi", or "agy"
model           = "opus"     # remove or replace for Codex/Pi/Agy
# effort        = "medium"   # low|medium|high|xhigh|max; unset = derived from model
permission_mode = "plan"     # Claude starts in plan; plan|default|manual|acceptEdits|auto|dontAsk|bypassPermissions, anything else is refused
allow_danger    = true       # adds --allow-dangerously-skip-permissions (reachable, not on)
# binary_path   = ""         # explicit claude path; $FORGECTL_CLAUDE_BIN overrides this
# Codex-native settings (used when harness = "codex"):
# approval_policy  = "on-request"
# sandbox          = "read-only"     # launch always starts non-writing
# codex_binary_path = ""      # $FORGECTL_CODEX_BIN overrides this
# Pi-native settings (used when harness = "pi"):
# provider       = "lm-studio" # optional; unset = Pi's configured/default provider
# pi_binary_path = ""          # $FORGECTL_PI_BIN overrides this
# Antigravity CLI settings (used when harness = "agy"):
# agy_binary_path = ""         # $FORGECTL_AGY_BIN overrides this
# agy_skip_permissions = false # interactive TTY agy sessions replace --sandbox with --dangerously-skip-permissions alongside --mode

# Per-project overrides — add as many [[launch.project]] blocks as you like.
# [[launch.project]]
# match   = "~/Projects/minute"
# model   = "sonnet"
# effort  = "xhigh"          # omit to take sonnet's derived "high"
# env     = { OTEL_EXPORTER = "otlp" }
# add_dir = ["~/Projects/minute/shared"]

# Another agent CLI: declare it, then select it with harness = "<name>".
# [launch.harnesses.my-agent]
# bin                     = "~/.local/bin/my-agent" # unset = my-agent on $PATH
# passthrough_subcommands = ["mcp", "update"]       # run with nothing added
# print_flags             = ["-p", "--print"]       # get default_args and the permission mode
# model_args              = ["--model", "{value}"]
# [launch.harnesses.my-agent.permission_modes]      # a mode missing here refuses the launch
# plan        = ["--mode", "plan"]
# acceptEdits = ["--mode", "accept-edits"]

# Coordinator workers (surface launch --worktree) do not read [launch.defaults].
# They take [launch.worker], each field made stricter by the matched project
# block, and capped at auto / workspace-write / on-request.
# [launch.worker]
# permission_mode = "auto"          # built-in; "acceptEdits" stops shell commands at a prompt; "plan" keeps workers read-only
# sandbox         = "workspace-write"
# approval_policy = "on-request"
# settings        = "~/.config/forgectl/worker-settings.json"  # claude workers: JSON that turns plugins off and denies agents
# tools           = ["Bash", "Read", "Edit", "Write", "Grep", "Glob", "Skill", "Agent"]  # claude workers: the only built-in tools they get
`

func newLaunchInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Scaffold the [launch] section into config.toml",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := config.ConfigPath()
			if err != nil {
				return termsafe.Error(err)
			}
			action, err := updateConfigLocked(path, nativeConfigWriterOps(), func(raw []byte) ([]byte, error) {
				if hasLaunchSection(raw) {
					return nil, fmt.Errorf("config already has a [launch] section at %s (edit it with `forgectl launch edit`); refusing to overwrite an existing launch profile", termsafe.QuotePath(path))
				}
				return append(raw, []byte(launchScaffold)...), nil
			})
			if err != nil && !visibleWithoutDirectoryDurability(action, err) {
				return termsafe.Error(err)
			}
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "forgectl: config is visible, but directory durability and cross-process locking are unavailable on this platform")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added a [launch] section to %s\n", termsafe.QuotePath(path))
			return nil
		},
	}
}

// hasLaunchSection reports whether data already defines a [launch] table. It
// delegates to the generalized hasSection (init_cmd.go) — the same real-TOML-
// header match (rather than a loose substring that would also fire on comments,
// string values, or an unrelated [launcher] table), specialized to [launch].
func hasLaunchSection(data []byte) bool {
	return hasSection(data, "launch")
}

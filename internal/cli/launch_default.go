package cli

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// launchDefaultFields maps the field name a user types to the config.toml key
// it writes under [launch.defaults]. "permission" writes permission_mode,
// which Claude Code and Antigravity read; Codex's approval_policy/sandbox and
// Pi's own posture are intentionally not reachable here yet — they wait on the
// per-harness defaults block (one scope per harness) rather than this single
// global table.
var launchDefaultFields = map[string]string{
	"harness":    "harness",
	"model":      "model",
	"effort":     "effort",
	"permission": "permission_mode",
}

// orderedLaunchDefaultFields lists the fields in help/error order (maps have
// no stable range order).
var orderedLaunchDefaultFields = []string{"harness", "model", "effort", "permission"}

// newLaunchDefaultCmd builds `forgectl launch default`, the home for reading
// and writing the global [launch.defaults] posture. Today it carries one
// subcommand, `set`; `launch which` and `forgectl config` already print the
// resolved defaults, so there is deliberately no `get` here.
func newLaunchDefaultCmd(boundary *config.LegacyMigrationBoundary) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "default",
		Short: "Write the global [launch.defaults] posture",
		Long: `default writes the [launch.defaults] table in config.toml — the posture
every directory inherits when no [[launch.project]] block overrides it.

  forgectl launch default set harness agy
  forgectl launch default set model gpt-5-codex
  forgectl launch default set effort high
  forgectl launch default set permission acceptEdits

The value is validated the same way ` + "`forgectl launch doctor`" + ` validates it
(a bad effort level, a Claude model id under an agy/codex default, or an
unknown permission mode is refused before anything is written). Comments and
` + "`[[launch.project]]`" + ` blocks in config.toml are preserved.

config.toml is per-machine and is not synced between your Macs, so a default
set here changes this machine only. Inspect the resolved posture with
` + "`forgectl launch which`" + `.`,
	}
	cmd.AddCommand(newLaunchDefaultSetCmd(boundary))
	return cmd
}

// newLaunchDefaultSetCmd builds `forgectl launch default set <field> <value>`.
func newLaunchDefaultSetCmd(boundary *config.LegacyMigrationBoundary) *cobra.Command {
	return &cobra.Command{
		Use:   "set <field> <value>",
		Short: "Set a global launch default (harness, model, effort, or permission)",
		Long: `set writes one field of [launch.defaults]:

  harness      the default harness (claude, codex, pi, agy, or a declared name)
  model        the default model id
  effort       the default effort level (low, medium, high, xhigh, max)
  permission   the default permission_mode (claude/agy: plan, default, manual,
               acceptEdits, auto, dontAsk, bypassPermissions)

The whole resolved default posture is validated before the write, so an
invalid combination (for example an agy default still carrying a Claude model)
is refused with the same message ` + "`launch doctor`" + ` would print.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return termsafe.Error(runLaunchDefaultSet(cmd, boundary, args[0], args[1]))
		},
	}
}

func runLaunchDefaultSet(cmd *cobra.Command, boundary *config.LegacyMigrationBoundary, field, value string) error {
	key, ok := launchDefaultFields[field]
	if !ok {
		return WithExitCode(fmt.Errorf(
			"unknown field %s: want one of %s",
			termsafe.QuoteArgMax(field, 0), strings.Join(orderedLaunchDefaultFields, ", "),
		), exitUsage)
	}
	if strings.TrimSpace(value) == "" {
		return WithExitCode(fmt.Errorf("value for %s must not be empty", field), exitUsage)
	}

	if err := refuseConfigMutationForLegacyBoundary(boundary); err != nil {
		return err
	}
	path := ""
	if boundary != nil {
		path = boundary.ConfigPath
	} else {
		var err error
		path, err = config.ConfigPath()
		if err != nil {
			return err
		}
	}

	action, err := updateConfigLocked(path, nativeConfigWriterOps(), func(raw []byte) ([]byte, error) {
		next := setLaunchDefaultKey(raw, key, value)
		if err := validateLaunchDefaults(next); err != nil {
			return nil, WithExitCode(err, exitUsage)
		}
		return next, nil
	})
	if err != nil && !visibleWithoutDirectoryDurability(action, err) {
		return err
	}
	if err != nil {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "forgectl: config is visible, but directory durability and cross-process locking are unavailable on this platform")
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Set launch default %s = %q in %s\n", key, value, termsafe.QuotePath(path))
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Note: config.toml is per-machine and is not synced; this changed only this machine.")
	return nil
}

// validateLaunchDefaults decodes the candidate config bytes, resolves the
// global default posture, and validates it with the same launch.Profile rules
// `launch` and `launch doctor` use. It returns the first error, so a bad value
// aborts the write before anything touches disk.
func validateLaunchDefaults(raw []byte) error {
	var cfg config.Config
	if _, err := toml.Decode(string(raw), &cfg); err != nil {
		return fmt.Errorf("config would not parse after the edit: %w", err)
	}
	profile, err := launch.DefaultsProfile(cfg.Launch)
	if err != nil {
		return err
	}
	return profile.Validate()
}

// setLaunchDefaultKey returns raw with key set to value inside the
// [launch.defaults] table, as a TOML basic string. It is line-based so it
// preserves comments and every other table:
//   - an existing uncommented `key = …` line in the table is replaced in place
//     (keeping its indentation);
//   - otherwise the line is inserted right under the [launch.defaults] header;
//   - if the table has no header, a fresh [launch.defaults] section is
//     appended.
//
// A commented-out `# key = …` is left untouched; the live line is still
// written, so the active value is unambiguous and the comment stays as
// documentation.
func setLaunchDefaultKey(raw []byte, key, value string) []byte {
	line := key + " = " + tomlBasicString(value)
	lines := strings.Split(string(raw), "\n")

	headerIdx := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "[launch.defaults]" {
			headerIdx = i
			break
		}
	}

	if headerIdx == -1 {
		buf := string(raw)
		if buf != "" && !strings.HasSuffix(buf, "\n") {
			buf += "\n"
		}
		if strings.TrimSpace(buf) != "" {
			buf += "\n"
		}
		buf += "[launch.defaults]\n" + line + "\n"
		return []byte(buf)
	}

	keyRe := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(key) + `\s*=`)
	end := len(lines)
	for i := headerIdx + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "[") {
			end = i
			break
		}
	}
	for i := headerIdx + 1; i < end; i++ {
		if keyRe.MatchString(lines[i]) {
			indent := lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
			lines[i] = indent + line
			return []byte(strings.Join(lines, "\n"))
		}
	}

	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:headerIdx+1]...)
	out = append(out, line)
	out = append(out, lines[headerIdx+1:]...)
	return []byte(strings.Join(out, "\n"))
}

// tomlBasicString quotes s as a TOML basic string. Our values are harness,
// model, effort and permission ids, so only `\` and `"` need escaping; a value
// with control characters would fail the decode in validateLaunchDefaults and
// abort the write.
func tomlBasicString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

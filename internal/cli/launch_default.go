package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// launchDefaultFields maps a global field name to the config.toml key it writes
// under [launch.defaults]. "permission" writes permission_mode (claude/agy
// semantics); Codex approval_policy and Pi posture are reachable per-harness,
// not here.
var launchDefaultFields = map[string]string{
	"harness":    "harness",
	"model":      "model",
	"effort":     "effort",
	"permission": "permission_mode",
}

// orderedLaunchDefaultFields lists the global fields in help/error order.
var orderedLaunchDefaultFields = []string{"harness", "model", "effort", "permission"}

// launchDefaultHarnesses are the built-in harnesses that have a
// [launch.defaults.<harness>] block.
var launchDefaultHarnesses = []string{"claude", "codex", "pi", "agy"}

// newLaunchDefaultCmd builds `forgectl launch default`, the home for writing the
// [launch.defaults] posture. `launch which` and `forgectl config` already print
// the resolved defaults, so there is deliberately no `get` here.
func newLaunchDefaultCmd(boundary *config.LegacyMigrationBoundary) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "default",
		Short: "Write the [launch.defaults] posture",
		Long: `default writes the [launch.defaults] table in config.toml — the posture
every directory inherits when no [[launch.project]] block overrides it.

  forgectl launch default set model opus              # the global default
  forgectl launch default set agy model gpt-5-codex   # just the agy harness
  forgectl launch default set agy effort high
  forgectl launch default set claude permission acceptEdits

With a harness, the value is written to a [launch.defaults.<harness>] block, so
claude and agy can carry different models, effort and permission from one
config. The value is validated the same way ` + "`forgectl launch doctor`" + ` validates
it; a bad value is refused before anything is written, and comments and
` + "`[[launch.project]]`" + ` blocks are preserved.

config.toml is per-machine and is not synced between your Macs, so a default
set here changes this machine only. Inspect the resolved posture with
` + "`forgectl launch which`" + `.`,
	}
	cmd.AddCommand(newLaunchDefaultSetCmd(boundary))
	return cmd
}

// newLaunchDefaultSetCmd builds `forgectl launch default set [<harness>] <field> <value>`.
func newLaunchDefaultSetCmd(boundary *config.LegacyMigrationBoundary) *cobra.Command {
	return &cobra.Command{
		Use:   "set [<harness>] <field> <value>",
		Short: "Set a launch default, globally or for one harness",
		Long: `set writes one field of [launch.defaults], or of a
[launch.defaults.<harness>] block when a harness is given.

  forgectl launch default set <field> <value>            # global
  forgectl launch default set <harness> <field> <value>  # one harness

Global fields: harness, model, effort, permission (permission_mode).
Per-harness fields: model, effort, permission. For claude and agy, permission is
permission_mode; for codex it is approval_policy; pi manages its own posture, so
only model is settable there.

The whole resolved posture is validated before the write, so an invalid value
(for example a Claude model id under agy) is refused with the same message
` + "`launch doctor`" + ` would print.`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 3 {
				return termsafe.Error(runLaunchDefaultSetHarness(cmd, boundary, args[0], args[1], args[2]))
			}
			return termsafe.Error(runLaunchDefaultSet(cmd, boundary, args[0], args[1]))
		},
	}
}

// runLaunchDefaultSet writes a global [launch.defaults] field.
func runLaunchDefaultSet(cmd *cobra.Command, boundary *config.LegacyMigrationBoundary, field, value string) error {
	key, ok := launchDefaultFields[field]
	if !ok {
		return WithExitCode(fmt.Errorf(
			"unknown field %s: want one of %s (or give a harness first: `default set <harness> <field> <value>`)",
			termsafe.QuoteArgMax(field, 0), strings.Join(orderedLaunchDefaultFields, ", "),
		), exitUsage)
	}
	if strings.TrimSpace(value) == "" {
		return WithExitCode(fmt.Errorf("value for %s must not be empty", field), exitUsage)
	}
	return writeLaunchDefault(cmd, boundary, "[launch.defaults]", key, value, func(raw []byte) error {
		return validateLaunchDefaults(raw)
	}, fmt.Sprintf("Set launch default %s = %q", key, value))
}

// runLaunchDefaultSetHarness writes a [launch.defaults.<harness>] field.
func runLaunchDefaultSetHarness(cmd *cobra.Command, boundary *config.LegacyMigrationBoundary, harness, field, value string) error {
	if !oneOfStr(harness, launchDefaultHarnesses) {
		return WithExitCode(fmt.Errorf(
			"unknown harness %s: want one of %s",
			termsafe.QuoteArgMax(harness, 0), strings.Join(launchDefaultHarnesses, ", "),
		), exitUsage)
	}
	key, err := launchDefaultHarnessKey(harness, field)
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	if strings.TrimSpace(value) == "" {
		return WithExitCode(fmt.Errorf("value for %s must not be empty", field), exitUsage)
	}
	header := "[launch.defaults." + harness + "]"
	return writeLaunchDefault(cmd, boundary, header, key, value, func(raw []byte) error {
		return validateHarnessDefaults(raw, harness)
	}, fmt.Sprintf("Set %s default %s = %q", harness, key, value))
}

// launchDefaultHarnessKey maps a per-harness field to its config key, refusing a
// field a harness does not read.
func launchDefaultHarnessKey(harness, field string) (string, error) {
	switch field {
	case "model":
		return "model", nil
	case "effort":
		if harness == "pi" {
			return "", fmt.Errorf("pi has no effort setting; forgectl derives none for pi")
		}
		return "effort", nil
	case "permission":
		switch harness {
		case "claude", "agy":
			return "permission_mode", nil
		case "codex":
			return "approval_policy", nil
		case "pi":
			return "", fmt.Errorf("pi manages its own permission posture; forgectl sets none")
		}
	}
	return "", fmt.Errorf("unknown field %s: want model, effort, or permission", termsafe.QuoteArgMax(field, 0))
}

// writeLaunchDefault performs the locked, validated, comment-preserving write
// shared by the global and per-harness forms.
func writeLaunchDefault(cmd *cobra.Command, boundary *config.LegacyMigrationBoundary, header, key, value string, validate func([]byte) error, okMsg string) error {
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

	source := ""
	syncPush := false
	action, err := updateConfigLocked(path, nativeConfigWriterOps(), func(raw []byte) ([]byte, error) {
		var cur config.Config
		if _, derr := toml.Decode(string(raw), &cur); derr == nil {
			source = strings.TrimSpace(cur.Launch.DefaultsSource)
			syncPush = cur.Launch.DefaultsSync
		}
		next := setKeyInSection(raw, header, key, value)
		if err := validate(next); err != nil {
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

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s in %s\n", okMsg, termsafe.QuotePath(path))

	// No synced source configured: config.toml stays per-machine, as before.
	if source == "" {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Note: config.toml is per-machine and is not synced; this changed only this machine.")
		return nil
	}

	// Mirror the shared block to the configured source (e.g. a chezmoi-managed
	// file) so the default can reach the other machines.
	expanded := expandDefaultsSource(source)
	if serr := mirrorLaunchDefault(expanded, header, key, value, validate); serr != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "forgectl: wrote this machine, but could not mirror to the synced source %s: %v\n", termsafe.QuotePath(expanded), serr)
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Note: this changed only this machine; the synced source was not updated.")
		return nil
	}

	// With defaults_sync off, forgectl writes the file but leaves the commit to
	// the operator.
	if !syncPush {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Also wrote the shared default to %s; commit it to sync the other machines.\n", termsafe.QuotePath(expanded))
		return nil
	}

	// defaults_sync on: commit just this file and push it, so the change is
	// hands-off. A failure leaves the commit local and says what to do.
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	switch oc := pushDefaultsSource(ctx, exec.OSRunner{}, expanded); {
	case oc.noChange:
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "The shared default already matches %s; nothing to push.\n", termsafe.QuotePath(expanded))
	case oc.pushed:
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Committed and pushed %s; the other machines pick it up on their next apply.\n", termsafe.QuotePath(expanded))
	case oc.committed:
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "forgectl: committed %s but the push failed: %v\n", termsafe.QuotePath(expanded), oc.err)
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Push it yourself to sync the other machines.")
	default:
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "forgectl: wrote %s but could not commit it: %v\n", termsafe.QuotePath(expanded), oc.err)
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Commit and push it to sync the other machines.")
	}
	return nil
}

// expandDefaultsSource expands a leading ~ in the configured defaults_source
// path against the operator's home directory, leaving any other path unchanged.
func expandDefaultsSource(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// mirrorLaunchDefault writes the same [launch.defaults] / [launch.defaults.<harness>]
// field to the synced source file, creating it (and its parent) if absent, with
// the same comment-preserving writer and validation the live write uses. It
// never commits or pushes — the operator commits the file to propagate the
// default to other machines.
func mirrorLaunchDefault(path, header, key, value string, validate func([]byte) error) error {
	_, err := updateConfigLocked(path, nativeConfigWriterOps(), func(raw []byte) ([]byte, error) {
		next := setKeyInSection(raw, header, key, value)
		if verr := validate(next); verr != nil {
			return nil, verr
		}
		return next, nil
	})
	return err
}

// validateLaunchDefaults decodes the candidate config and validates the global
// default posture with the same rules `launch` and `launch doctor` apply.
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

// validateHarnessDefaults validates one [launch.defaults.<harness>] block in its
// own harness's context. The top-level posture scalars are cleared first so a
// global model set for another harness can't be mistaken for this block's — the
// block is resolved against built-in fallbacks plus its own values alone.
func validateHarnessDefaults(raw []byte, harness string) error {
	var cfg config.Config
	if _, err := toml.Decode(string(raw), &cfg); err != nil {
		return fmt.Errorf("config would not parse after the edit: %w", err)
	}
	d := cfg.Launch
	d.Defaults.Harness = harness
	d.Defaults.Model = ""
	d.Defaults.Provider = ""
	d.Defaults.Effort = ""
	d.Defaults.PermissionMode = ""
	d.Defaults.AllowDanger = nil
	d.Defaults.ApprovalPolicy = ""
	d.Defaults.Sandbox = ""
	profile, err := launch.DefaultsProfile(d)
	if err != nil {
		return err
	}
	return profile.Validate()
}

// setKeyInSection returns raw with key set to value (a TOML basic string) inside
// the table named by header, e.g. "[launch.defaults]" or
// "[launch.defaults.agy]". It is line-based so it preserves comments and every
// other table: an existing uncommented key in the section is replaced in place
// (keeping its indentation); otherwise the line is inserted under the header; if
// the section has no header, a fresh one is appended at end of file. A
// commented-out key is left untouched, and the live line is still written.
func setKeyInSection(raw []byte, header, key, value string) []byte {
	line := key + " = " + tomlBasicString(value)
	lines := strings.Split(string(raw), "\n")

	headerIdx := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == header {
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
		buf += header + "\n" + line + "\n"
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
// with control characters fails the decode in the validator and aborts the
// write.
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

func oneOfStr(v string, choices []string) bool {
	for _, c := range choices {
		if v == c {
			return true
		}
	}
	return false
}

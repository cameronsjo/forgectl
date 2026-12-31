package launch

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Harnesses declared in config.toml under [launch.harnesses.<name>] (#1543).
// The built-in ones have an argv builder in Go; a declared one says in config
// how a profile maps to its flags.

var (
	// ErrHarnessTable reports an invalid [launch.harnesses.<name>] table.
	ErrHarnessTable = errors.New("launch: invalid harness")
	// ErrHarnessMode reports a profile permission_mode the declared harness
	// does not map.
	ErrHarnessMode = errors.New("launch: permission_mode not mapped")
)

const (
	// harnessValue is the placeholder in model_args, effort_args and
	// add_dir_args.
	harnessValue = "{value}"
	// maxHarnessNameLen bounds a declared harness's name.
	maxHarnessNameLen = 32
	// bypassMode is the one permission mode whose arguments may carry a
	// bypass flag.
	bypassMode = "bypassPermissions"
)

// isBuiltinHarness reports whether forgectl has its own adapter for name.
func isBuiltinHarness(name string) bool { return oneOf(name, "claude", "codex", "pi", "agy") }

// declaredHarness returns the [launch.harnesses] table for name, or nil when
// name is built in or not declared.
func declaredHarness(lc config.LaunchConfig, name string) *config.LaunchHarness {
	h, ok := lc.Harnesses[name]
	if !ok || isBuiltinHarness(name) {
		return nil
	}
	return &h
}

// CheckWorkerHarness refuses a worker on a harness that has a
// [launch.harnesses] table, for a caller that creates things before it builds
// the invocation, which refuses the same launch.
func CheckWorkerHarness(lc config.LaunchConfig, name string) error {
	h, ok := lc.Harnesses[name]
	switch {
	case ok && isBuiltinHarness(name):
		return checkHarness(name, h)
	case name == "agy":
		return fmt.Errorf("%w: harness %q has no worker floor (workers run claude, codex, or pi); pass --harness to pick one",
			ErrWorkerPosture, name)
	case !ok:
		return nil
	}
	return fmt.Errorf("%w: %s is declared in [launch.harnesses], and workers run claude, codex, or pi; pass --harness to pick one",
		ErrWorkerPosture, termsafe.QuoteArgMax(name, 0))
}

// CheckHarnesses returns one error per invalid [launch.harnesses] table, in
// name order, for `launch doctor`. A launch checks only the one it uses.
func CheckHarnesses(lc config.LaunchConfig) []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(lc.Harnesses)) {
		if err := checkHarness(name, lc.Harnesses[name]); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// checkHarness validates one table, its file's trust included.
func checkHarness(name string, h config.LaunchHarness) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w [launch.harnesses.%s]: %w", ErrHarnessTable, termsafe.SafeLineMax(name, maxHarnessNameLen), fmt.Errorf(format, args...))
	}
	if isBuiltinHarness(name) {
		return fail("claude, codex, pi and agy are built in and cannot be redeclared")
	}
	if len(name) > maxHarnessNameLen || !ValidSessionName(name) {
		return fail("the name must be 1-%d of a-z 0-9 -, starting with a letter or digit", maxHarnessNameLen)
	}
	if err := h.FileError(); err != nil {
		return fail("the config file is not trusted: %w", err)
	}
	if h.Bin != "" && !filepath.IsAbs(h.Bin) && !strings.HasPrefix(h.Bin, "~/") {
		return fail("bin %s must be absolute or start with ~/", termsafe.QuoteArgMax(h.Bin, 0))
	}

	type list struct {
		key  string
		args []string
	}
	templates := []list{{"model_args", h.ModelArgs}, {"effort_args", h.EffortArgs}, {"add_dir_args", h.AddDirArgs}}
	for _, l := range templates {
		if len(l.args) > 0 && !slices.ContainsFunc(l.args, func(a string) bool { return strings.Contains(a, harnessValue) }) {
			return fail("%s has no %s, so the profile's value would be dropped", l.key, harnessValue)
		}
	}
	for _, f := range h.PrintFlags {
		if !strings.HasPrefix(f, "-") || f == "--" || strings.Contains(f, "=") {
			return fail("print_flags entry %s must be a flag such as -p", termsafe.QuoteArgMax(f, 0))
		}
	}
	lists := append(templates,
		list{"default_args", h.DefaultArgs},
		list{"passthrough_subcommands", h.PassthroughSubcommands},
		list{"print_flags", h.PrintFlags})
	for _, mode := range slices.Sorted(maps.Keys(h.PermissionModes)) {
		if err := claudePermissionRank.check(mode); err != nil {
			return fail("permission_modes: %w", err)
		}
		lists = append(lists, list{"permission_modes." + mode, h.PermissionModes[mode]})
	}
	for _, l := range lists {
		for _, a := range l.args {
			if a == "" || strings.ContainsFunc(a, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
				return fail("%s holds an empty argument or a control character", l.key)
			}
			// A `--` would end the harness's option parsing ahead of the
			// arguments forgectl adds, the permission mode among them.
			if a == "--" {
				return fail("%s may not hold \"--\"", l.key)
			}
		}
		if l.key == "permission_modes."+bypassMode {
			continue
		}
		flag := bypassArg(l.args)
		if flag == "" && hasRun(l.args, h.PermissionModes[bypassMode]) {
			flag = strings.Join(h.PermissionModes[bypassMode], " ")
		}
		if flag != "" {
			return fail("%s holds %s; put it in permission_modes.%s, so a profile has to ask for it", l.key, flag, bypassMode)
		}
	}
	return nil
}

// hasRun reports whether args holds run as consecutive arguments.
func hasRun(args, run []string) bool {
	if len(run) == 0 {
		return false
	}
	for i := range args {
		if len(args)-i >= len(run) && slices.Equal(args[i:i+len(run)], run) {
			return true
		}
	}
	return false
}

// checkMode refuses a profile mode a declared harness does not map, so a mode
// is never dropped in silence, by a misspelled table either. A harness with no
// flag for a mode says so with an empty list, which `launch which` shows.
func checkMode(name, mode string, h *config.LaunchHarness) error {
	if _, ok := h.PermissionModes[mode]; ok || mode == "" {
		return nil
	}
	return fmt.Errorf("%w: [launch.harnesses.%s.permission_modes] has no %s; add %s = [arguments], or %s = [] to run the harness in its own mode",
		ErrHarnessMode, name, mode, mode, mode)
}

// selectCustomPosture routes args for a declared harness. args is already a
// private copy.
func selectCustomPosture(p Profile, args []string) (Posture, []string) {
	h := p.Custom
	if len(args) > 0 && slices.Contains(h.PassthroughSubcommands, args[0]) {
		return PostureCustomPassthrough, args
	}
	mode := slices.Clone(h.PermissionModes[p.PermissionMode])
	for _, a := range args {
		if a == "--" {
			break
		}
		if name, _, _ := strings.Cut(a, "="); slices.Contains(h.PrintFlags, name) {
			return PostureCustomPrint, slices.Concat(h.DefaultArgs, mode, args)
		}
	}
	// After print, so a help token beside a print flag keeps its mode.
	if len(args) > 0 && oneOf(args[0], "--help", "-h", "--version") {
		return PostureCustomPassthrough, args
	}
	return PostureCustomSession, append(customArgs(p, mode), args...)
}

// customArgs is the full posture of a declared harness. add_dir comes before
// the mode, model and effort, so a harness whose directory flag takes several
// values does not read a trailing prompt as one when any of those follow.
func customArgs(p Profile, mode []string) []string {
	h := p.Custom
	out := slices.Clone(h.DefaultArgs)
	for _, d := range p.AddDir {
		out = append(out, fillTemplate(h.AddDirArgs, d)...)
	}
	out = append(out, mode...)
	out = append(out, fillTemplate(h.ModelArgs, p.Model)...)
	return append(out, fillTemplate(h.EffortArgs, p.Effort)...)
}

// fillTemplate puts value into a template, or returns nil when there is none.
func fillTemplate(template []string, value string) []string {
	if value == "" {
		return nil
	}
	var out []string
	for _, a := range template {
		out = append(out, strings.ReplaceAll(a, harnessValue, value))
	}
	return out
}

// UnmappedFields names the profile fields that are set but that p's declared
// harness has no mapping for, so a launch does not pass them. Nil for a
// built-in harness.
func UnmappedFields(p Profile) []string {
	if p.Custom == nil {
		return nil
	}
	var out []string
	for _, f := range []struct {
		name        string
		set, mapped bool
	}{
		{"model", p.Model != "", len(p.Custom.ModelArgs) > 0},
		{"effort", p.Effort != "", len(p.Custom.EffortArgs) > 0},
		{"permission_mode", p.PermissionMode != "", len(p.Custom.PermissionModes[p.PermissionMode]) > 0},
		{"add_dir", len(p.AddDir) > 0, len(p.Custom.AddDirArgs) > 0},
	} {
		if f.set && !f.mapped {
			out = append(out, f.name)
		}
	}
	return out
}

// ResolverFor is ResolveBinary plus lc's declared harnesses, whose binary is
// not in LaunchDefaults.
func ResolverFor(lc config.LaunchConfig) BinaryResolver {
	return func(harness string, defaults config.LaunchDefaults) (ResolvedBinary, error) {
		h := declaredHarness(lc, harness)
		if h == nil {
			return ResolveBinary(harness, defaults)
		}
		// Checked here too: doctor and config resolve without a launch, and
		// the name goes to a $PATH lookup.
		if err := checkHarness(harness, *h); err != nil {
			return ResolvedBinary{}, err
		}
		return resolveLayered(layered{
			configPath:  h.Bin,
			configLabel: "[launch.harnesses." + harness + "] bin",
			configSrc:   BinaryHarnessConfig,
			name:        harness,
		})
	}
}

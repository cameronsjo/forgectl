package cli

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/tomlerr"
)

// configModule declares the config display core module (ADR-0005).
// ConfigKey is deliberately empty: this module RENDERS the whole config, it
// owns no section — ownership belongs to the domain module each section
// configures.
var configModule = module.Manifest{
	Name:         "config",
	Tier:         module.TierCore,
	GroupAliases: []string{"cfg"},
	New:          newConfigCmd,
}

// redactedKeys names dotted config keys whose VALUE must never be printed.
// The provenance marker still renders, so the command keeps answering "is it
// set?" — which for a credential is the entire useful signal.
//
// sessions.dsn is a Postgres connection string. Its schema comment says the
// DSN SHOULD omit the password (pgx resolves it from ~/.pgpass), but "should"
// is not "does", and this command's output is exactly the kind of thing pasted
// into an issue.
//
// This is an exact dotted-key match, so it can hide a scalar but cannot say
// "hide the values of this map" — map leaves are handled by policy in
// leafValue instead.
var redactedKeys = map[string]bool{
	"sessions.dsn": true,
}

// redactedPlaceholder stands in for a redacted value in both output modes.
const redactedPlaceholder = "(redacted)"

// themeColorsKey is the one map leaf EXEMPT from leafValue's map-value
// redaction policy. Every other map leaf's values are withheld on the theory
// that a map is the likeliest home for a credential (LaunchDefaults.Env,
// ProxyProfile) — but a hex colour is not a secret, and withholding it would
// make `forgectl config` useless for the one thing an operator debugging a
// theme actually wants to see: what each role resolved to. The exemption is
// scoped to this exact dotted key, not to "any map named colors" or "any
// map under [theme]", so it cannot widen to cover a future sensitive map.
const themeColorsKey = "theme.colors"

// surfaceProfilesKey is the second exempt map leaf. A [surface.profiles]
// entry holds one field, config_dir: a path, not a secret, and the whole point
// of reading it back is to confirm which Claude config directory each named
// worker profile runs under (forgectl#1238). Scoped to this exact dotted key
// for the same reason as themeColorsKey.
const surfaceProfilesKey = "surface.profiles"

// valueExemptMaps maps each exempt map leaf to the renderer that shows its
// values. Any map leaf not listed here keeps leafValue's keys-only policy.
var valueExemptMaps = map[string]func(reflect.Value) (string, any){
	themeColorsKey:     themeColorsValue,
	surfaceProfilesKey: surfaceProfilesValue,
}

// configEntry is one leaf of config.Config as rendered by the walk: a dotted
// key, its value, and whether the config file actually set it.
type configEntry struct {
	Key string `json:"key"`
	// Group is the leaf's parent path — "net" for net.probe_host,
	// "review.gitea" for review.gitea.host, "" for the three host scalars. It
	// is what the human renderer emits section headers from.
	Group string `json:"group"`
	Value any    `json:"value"`
	Set   bool   `json:"set"`
	// Refused means the file sets this key to a value the loader did not load
	// (config.Report.Refused). Value is what the file says, and it is not in
	// effect.
	Refused bool `json:"refused,omitempty"`
	// Redacted means Value is NOT the stored value — it was withheld. Two
	// things set it: a redactedKeys hit (Value is the placeholder) and a
	// non-empty map leaf (Value is the key set, values dropped).
	Redacted bool `json:"redacted,omitempty"`

	// display is the human-readable rendering; not part of the JSON contract.
	display string
}

// hostResolvedView holds the two host scalars whose effective value is not
// their stored value: log_level "" means "off", and log_file "" means today's
// dated file under the config dir. The pre-fix command printed ONLY these
// resolved forms; the walk prints what the file says, so both survive rather
// than one replacing the other.
type hostResolvedView struct {
	LogLevel string `json:"log_level"`
	LogFile  string `json:"log_file"`
}

// launchResolvedView is the [launch] block's resolved posture: built-in
// fallbacks applied and the exec target resolved with launch's own precedence
// (harness-specific env > binary path key > PATH). The generic walk cannot
// reproduce it — the walk reports what the file says, this reports what
// `forgectl launch` will actually do, which is why the bespoke block survives
// the rewrite.
type launchResolvedView struct {
	Harness  string `json:"harness"`
	Model    string `json:"model"`
	Provider string `json:"provider,omitempty"`
	// Effort is "" when no level resolved — the model is unmapped and no
	// config layer set one, so launch emits no --effort and Claude Code's own
	// default applies. omitempty keeps that distinct in JSON from a level.
	Effort             string `json:"effort,omitempty"`
	ApprovalPolicy     string `json:"approval_policy,omitempty"`
	Sandbox            string `json:"sandbox,omitempty"`
	PermissionMode     string `json:"permission_mode,omitempty"`
	AllowDanger        *bool  `json:"allow_danger,omitempty"`
	AgySkipPermissions *bool  `json:"agy_skip_permissions,omitempty"`
	BinaryLabel        string `json:"binary_label"`
	BinaryPath         string `json:"binary_path"`
	Projects           int    `json:"projects"`
	// ConfigPath is the file this profile came from, and ConfigNote says why
	// when it is not simply that file's [launch] section ("legacy",
	// "missing — built-in defaults"): the same pair `launch which --json`
	// reports.
	ConfigPath string `json:"config_path"`
	ConfigNote string `json:"config_note"`
	// HomeNote is set when any home-relative ("~") path in [launch] (a
	// defaults or project add_dir, or a project match) cannot be expanded
	// because the home directory is unresolved.
	HomeNote string `json:"home_note,omitempty"`
	// Worker is the posture a worker gets with no project block matched: a
	// worker reads [launch.worker], not [launch.defaults] (forgectl#1125).
	// `forgectl launch which` shows it for a directory.
	Worker *launchWhichWorkerJSON `json:"worker"`
}

// configReport is the --json document. It is the stable surface: the human
// rendering is free to reflow, this is not.
type configReport struct {
	Path        string `json:"path"`
	Found       bool   `json:"found"`
	PathError   string `json:"path_error,omitempty"`
	DecodeError string `json:"decode_error,omitempty"`
	// ValidationError is a value the loader refuses in a file that parsed. It
	// is its own key so a consumer does not read it as a parse failure.
	ValidationError string             `json:"validation_error,omitempty"`
	Unrecognized    []string           `json:"unrecognized"`
	Entries         []configEntry      `json:"entries"`
	HostResolved    hostResolvedView   `json:"host_resolved"`
	LaunchResolved  launchResolvedView `json:"launch_resolved"`
	// EnvResolved is each setting an environment variable can supply, as the
	// verbs resolve it, and which source supplied it (forgectl#1150).
	EnvResolved []envResolvedEntry `json:"env_resolved"`
}

func newConfigCmd(deps module.Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "config",
		Short:   "Show the active configuration and config file path",
		Aliases: []string{"cfg"},
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			slog.Debug("Preparing to display configuration.")
			out := cmd.OutOrStdout()

			// Describe, not deps.Cfg: the command needs the provenance Load
			// discards, and reading both would risk rendering one decode's
			// values against another's provenance.
			cfg, rep := config.Describe()
			entries := walkConfig(cfg, rep)
			hosts := resolveHostView(cfg)
			resolved := effectiveLaunchView(deps.LegacyBoundary, cfg, rep)
			envResolved := resolveEnvView(cfg, deskGetenv)

			if asJSON {
				return emitConfigJSON(out, entries, rep, hosts, resolved, envResolved)
			}
			renderConfigText(out, entries, rep, hosts, resolved)
			renderEnvResolvedText(out, envResolved)

			slog.Info("Successfully displayed configuration.",
				"path", rep.Path, "found", rep.Found, "entries", len(entries),
				"unrecognized", len(rep.Unrecognized))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `emit {"path","found","unrecognized","entries":[{"key","group","value","set"}],"host_resolved","launch_resolved","env_resolved":[{"key","value","source"}]} to stdout (stable; the human rendering is not); path_error, decode_error and validation_error appear when set`)
	return cmd
}

// walkConfig reflects over cfg and returns one configEntry per leaf field, in
// declaration order, with provenance from rep.
//
// This is the one production use of reflect in forgectl — it appears elsewhere
// only in _test.go, so the convention is broken deliberately. The defect this
// command carried was a hand-maintained render list diverging from
// config.Config (1 of 11 sections printed), and init_cmd.go's initSections was
// a second live instance of the same class. A hand-written renderer fixes
// today's fields and re-arms the trap; a walk makes a new section AND a new
// field inside an existing section appear with no renderer change at all.
func walkConfig(cfg config.Config, rep config.Report) []configEntry {
	var out []configEntry
	walkStruct(reflect.ValueOf(cfg), "", rep, &out)
	return out
}

// walkStruct appends v's leaves to out, then recurses into its nested structs.
// Leaves before nested structs is not cosmetic: it keeps every direct leaf of
// a section under that section's own header, instead of stranding it after a
// subsection header it does not belong to ([launch] project vs
// [launch.defaults]).
func walkStruct(v reflect.Value, prefix string, rep config.Report, out *[]configEntry) {
	t := v.Type()
	var nested []int
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag, bound := tomlFieldName(f)
		if !bound {
			continue
		}
		key := tag
		if prefix != "" {
			key = prefix + "." + tag
		}
		fv := v.Field(i)
		if fv.Kind() == reflect.Struct {
			nested = append(nested, i)
			continue
		}
		display, value := leafValue(fv)
		render, exempt := valueExemptMaps[key]
		if exempt && fv.Kind() == reflect.Map {
			// The narrow exemption: render the actual values instead of
			// leafValue's keys-only rendering, and never mark this leaf
			// Redacted below — nothing was withheld.
			display, value = render(fv)
		}
		entry := configEntry{
			Key:     key,
			Group:   prefix,
			Value:   value,
			Set:     rep.IsSet(key),
			Refused: rep.IsRefused(key),
			display: display,
		}
		switch {
		case redactedKeys[key] && !fv.IsZero():
			entry.Value = redactedPlaceholder
			entry.display = redactedPlaceholder
			entry.Redacted = true
		case !exempt && fv.Kind() == reflect.Map && fv.Len() > 0:
			// leafValue already dropped the values; say so, so a reader is
			// never left thinking the key set is the whole content.
			entry.Redacted = true
		}
		*out = append(*out, entry)
	}
	for _, i := range nested {
		key, bound := tomlFieldName(t.Field(i))
		if !bound {
			continue
		}
		if prefix != "" {
			key = prefix + "." + key
		}
		walkStruct(v.Field(i), key, rep, out)
	}
}

// tomlFieldName returns the config-file name the decoder binds f to, and
// whether f participates in the file at all.
//
// An empty `toml` tag is NOT "unbound": BurntSushi falls back to the Go field
// name (type_fields.go), matched exactly and then case-insensitively, so an
// untagged `Foo string` is settable as `Foo = "x"` and decodes — which also
// means it never shows up under "unrecognized keys". Skipping it here would
// recreate the invisible-key defect this command exists to remove, one level
// down. Only `toml:"-"` is genuinely out of the file.
//
// The fallback is the belt; TestConfig_EveryBindableFieldIsTagged is the
// suspenders. It has to be both: the fallback restores visibility but not
// provenance, because config.Report.IsSet keys on the file's own spelling.
func tomlFieldName(f reflect.StructField) (string, bool) {
	tag, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
	switch tag {
	case "-":
		return "", false
	case "":
		return f.Name, true
	default:
		return tag, true
	}
}

// redactedMapDisplay renders a map leaf as its key names alone — the shared
// rendering behind the keys-visible/values-withheld policy, used by leafValue's
// reflect.Map arm and by `forgectl launch which`. Callers pass keys already
// sorted; the ordering is the caller's to own because Go randomises map
// iteration and both surfaces must be reproducible.
//
// Note this is deliberately NOT redactedPlaceholder: that "(redacted)" stands
// in for a whole scalar (sessions.dsn), where even the shape is sensitive. A
// map's key names are the useful signal — which variables are injected — and
// only the values need withholding.
func redactedMapDisplay(keys []string) string {
	return "{" + strings.Join(keys, " ") + "}"
}

// themeColorEntry is one [theme.colors] role in --json — the exempted map's
// visible-values shape, mirroring configEntry's own field naming.
type themeColorEntry struct {
	Role  string `json:"role"`
	Dark  string `json:"dark,omitempty"`
	Light string `json:"light,omitempty"`
}

// themeColorsValue renders the [theme.colors] map's actual values — see
// themeColorsKey for why this map alone is exempt from the keys-only map
// policy leafValue otherwise applies. v must be a
// reflect.Value of map[string]config.ColorOverride; any other shape falls
// back to an empty rendering rather than panicking, since a type change here
// is a config.go concern this function has no way to react to.
func themeColorsValue(v reflect.Value) (display string, value any) {
	colors, ok := v.Interface().(map[string]config.ColorOverride)
	if !ok || len(colors) == 0 {
		return "{}", []themeColorEntry{}
	}

	keys := make([]string, 0, len(colors))
	for key := range colors {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	entries := make([]themeColorEntry, 0, len(keys))
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		c := colors[key]
		entries = append(entries, themeColorEntry{Role: key, Dark: c.Dark, Light: c.Light})
		parts = append(parts, fmt.Sprintf("%s(dark=%s light=%s)", key, c.Dark, c.Light))
	}
	return "{" + strings.Join(parts, " ") + "}", entries
}

// surfaceProfileEntry is one [surface.profiles] entry in --json.
type surfaceProfileEntry struct {
	Name      string `json:"name"`
	ConfigDir string `json:"config_dir"`
}

// surfaceProfilesValue renders the [surface.profiles] map's names and
// config_dir values — see surfaceProfilesKey for why it is exempt. Like
// themeColorsValue, any other shape falls back to an empty rendering.
func surfaceProfilesValue(v reflect.Value) (display string, value any) {
	profiles, ok := v.Interface().(map[string]config.SurfaceProfile)
	if !ok || len(profiles) == 0 {
		return "{}", []surfaceProfileEntry{}
	}

	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Strings(names)

	entries := make([]surfaceProfileEntry, 0, len(names))
	parts := make([]string, 0, len(names))
	for _, name := range names {
		dir := profiles[name].ConfigDir
		entries = append(entries, surfaceProfileEntry{Name: name, ConfigDir: dir})
		parts = append(parts, fmt.Sprintf("%s(config_dir=%s)", name, dir))
	}
	return "{" + strings.Join(parts, " ") + "}", entries
}

// leafValue renders one non-struct field for display and for --json. The three
// awkward shapes config.Config carries are handled explicitly:
//
//   - *bool (LaunchDefaults.AllowDanger) — a pointer precisely so an explicit
//     false is distinguishable from unset; nil renders "unset" / JSON null,
//     and must not collapse to false.
//   - map[string]string (LaunchDefaults.Env) — sorted KEYS ONLY, never
//     values. See the reflect.Map arm.
//   - []string ([docs] roots, [review] owners, [update] roster, …) — a
//     bracketed list; a nil slice still renders "[]" and JSON [], never null.
//
// A slice of structs ([[launch.project]]) is summarised by count: its elements
// are override blocks rather than values, and `forgectl launch which` is what
// renders them.
func leafValue(v reflect.Value) (display string, value any) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return "unset", nil
		}
		return leafValue(v.Elem())

	// A map leaf renders its sorted KEYS and never its values. The only one
	// config.Config carries is LaunchDefaults.Env — arbitrary environment
	// injected into the launched harness, and therefore the likeliest home in
	// this file for ANTHROPIC_API_KEY, GH_TOKEN, or the password-bearing
	// FORGECTL_SESSIONS_DSN that redactedKeys already hides one section over.
	// redactedKeys is an exact dotted-key match and cannot express "mask this
	// map's values", so the policy lives here and covers every map leaf,
	// including ones added later.
	//
	// Keys-only preserves exactly what the DSN redaction preserves: is it set,
	// and with what shape. Sorting is load-bearing beyond determinism — Go
	// randomises map iteration, so unsorted output would differ run to run.
	//
	// `forgectl launch which` renders the same map under the same policy,
	// through the same redactedMapDisplay helper — see its env row in
	// internal/cli/launch_which.go. Both surfaces get pasted into issues, and
	// --json makes this one machine-copyable.
	case reflect.Map:
		keys := make([]string, 0, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			keys = append(keys, iter.Key().String())
		}
		sort.Strings(keys)
		return redactedMapDisplay(keys), keys

	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Struct {
			return fmt.Sprintf("%d configured", v.Len()), v.Len()
		}
		items := make([]string, 0, v.Len())
		for i := 0; i < v.Len(); i++ {
			items = append(items, fmt.Sprint(v.Index(i).Interface()))
		}
		return "[" + strings.Join(items, " ") + "]", items

	case reflect.String:
		if v.String() == "" {
			return `""`, ""
		}
		return v.String(), v.String()

	default:
		return fmt.Sprintf("%v", v.Interface()), v.Interface()
	}
}

// resolveHostView reproduces the pre-existing host-scalar resolution: the
// "off" fallback for an empty log_level and config.ResolvedLogPath for
// log_file.
func resolveHostView(cfg config.Config) hostResolvedView {
	level := cfg.LogLevel
	if level == "" {
		level = "off"
	}
	return hostResolvedView{
		LogLevel: level,
		LogFile:  config.ResolvedLogPath(cfg.LogFile),
	}
}

// effectiveLaunchView is resolveLaunchView over the profile `forgectl launch`
// would use. That is config.toml's [launch] section when it has one, with what
// the next launch would merge into it from a legacy claunch.conf; else that
// legacy file (forgectl#1702). It only reads: migrating the legacy file is the
// launch verbs' job. A config.toml that did not parse keeps its
// own partial values, because whether it has a [launch] section is unknown
// and launch refuses to run on it.
func effectiveLaunchView(boundary *config.LegacyMigrationBoundary, cfg config.Config, rep config.Report) launchResolvedView {
	src := launchConfigSource{Path: rep.Path, Note: "did not parse"}
	switch {
	case rep.PathErr != nil:
		src.Note = "unavailable — built-in defaults"
	case rep.DecodeErr == nil:
		if merged, pending := pendingLegacyMerge(boundary, cfg); pending {
			cfg.Launch, src.Note = merged, launchNoteMergePending
		} else {
			cfg.Launch, src = resolveLaunchConfigSource(boundary, cfg, "")
		}
	}
	view := resolveLaunchView(cfg)
	view.ConfigPath, view.ConfigNote = src.Path, src.Note
	return view
}

// launchNoteMergePending is the note for a [launch] section shown with the
// claunch.conf settings the next launch will merge into it.
const launchNoteMergePending = "with claunch.conf, which the next launch merges in"

// pendingLegacyMerge returns the [launch] profile the next launch would run
// with after merging a legacy claunch.conf into config.toml's section, and
// false when it would merge nothing: no section, no usable legacy file, a
// legacy file forgectl refuses to migrate, a config.toml that fails the check
// the migration runs first (launch then runs unmerged), or migration switched
// off.
func pendingLegacyMerge(boundary *config.LegacyMigrationBoundary, cfg config.Config) (config.LaunchConfig, bool) {
	if os.Getenv(skipLegacyMigrateEnv) != "" || !cfg.HasLaunchSection() ||
		boundary == nil || boundary.Refusal != nil || boundary.Source == nil || unsupportedFieldsCause(boundary) != nil {
		return config.LaunchConfig{}, false
	}
	if config.ValidatePath(boundary.ConfigPath) != nil {
		return config.LaunchConfig{}, false
	}
	merged, added := config.MergeLegacyIntoLaunch(cfg, boundary.Source.Launch)
	return merged.WithBinaryTrustFrom(cfg.Launch), added > 0
}

// resolveLaunchView reproduces the pre-existing bespoke [launch] block: the
// resolved defaults profile plus the exec target chosen by launch's own
// precedence. Kept verbatim in content — only its home moved.
func resolveLaunchView(cfg config.Config) launchResolvedView {
	// The profile fields shown here never depend on home; CheckHome below is
	// the error that matters, and it covers the defaults' own lookup too.
	ld, _ := launch.DefaultsProfile(cfg.Launch)
	homeErr := launch.CheckHome(cfg.Launch)
	view := launchResolvedView{
		Harness:     ld.Harness,
		Model:       ld.Model,
		BinaryLabel: "launch.claude_bin",
		Projects:    len(cfg.Launch.Projects),
	}
	if homeErr != nil {
		view.HomeNote = homeErr.Error()
	}
	view.Worker = buildLaunchWhichWorkerJSON(launch.DefaultWorkerPosture(cfg.Launch))

	var bin string
	var err error
	switch ld.Harness {
	case "codex":
		view.BinaryLabel = "launch.codex_bin"
		view.ApprovalPolicy = ld.ApprovalPolicy
		view.Sandbox = ld.Sandbox
		bin, err = launch.CodexPath(cfg.Launch.Defaults)
	case "pi":
		view.BinaryLabel = "launch.pi_bin"
		view.Provider = ld.Provider
		bin, err = launch.PiPath(cfg.Launch.Defaults)
	case "agy":
		view.BinaryLabel = "launch.agy_bin"
		view.Effort = ld.Effort
		view.PermissionMode = ld.PermissionMode
		allow := ld.AllowDanger
		view.AllowDanger = &allow
		skip := ld.AgySkipPermissions && ld.AllowDanger
		view.AgySkipPermissions = &skip
		bin, err = launch.AgyPath(cfg.Launch.Defaults)
	default:
		if ld.Custom != nil {
			view.BinaryLabel = "launch.bin"
			view.Effort = ld.Effort
			view.PermissionMode = ld.PermissionMode
			var resolved launch.ResolvedBinary
			resolved, err = launch.ResolverFor(cfg.Launch)(ld.Harness, cfg.Launch.Defaults)
			bin = resolved.Path
			break
		}
		// Claude-only: --effort is Claude Code's flag and Codex has no
		// equivalent, so a Codex profile resolves a level it would never emit.
		view.Effort = ld.Effort
		view.PermissionMode = ld.PermissionMode
		allow := ld.AllowDanger
		view.AllowDanger = &allow
		bin, err = launch.ClaudePath(cfg.Launch.Defaults)
	}
	if err != nil {
		bin = fmt.Sprintf("(unresolved: %s)", err)
	}
	view.BinaryPath = bin
	return view
}

// renderConfigText writes the human rendering: the file's own status, then
// every leaf grouped under its section header, then the resolved [launch]
// posture, then any keys the file defines that bound to nothing.
//
// This is the terminal boundary, and the only place config data is altered for
// presentation. Every fragment sourced from the config file, the environment,
// or an OS error is escaped here so it cannot contribute terminal controls;
// code-authored keys, section headers, provenance markers, and layout are
// trusted and pass through untouched. The report data, the --json document,
// and slog attributes stay byte-faithful — escaping is a property of THIS
// writer, not of the values.
func renderConfigText(out io.Writer, entries []configEntry, rep config.Report, hosts hostResolvedView, resolved launchResolvedView) {
	switch {
	case rep.PathErr != nil:
		_, _ = fmt.Fprintf(out, "config file: (unavailable: %s)\n", safeText(rep.PathErr.Error()))
	case !rep.Found:
		_, _ = fmt.Fprintf(out, "config file: %s (not found — using defaults; run forgectl init to create one)\n", termsafe.QuotePath(rep.Path))
	default:
		fmt.Fprintf(out, "config file: %s\n", termsafe.QuotePath(rep.Path))
	}
	if rep.DecodeErr != nil {
		_, _ = fmt.Fprintf(out, "  ! decode error: %s\n", safeText(rep.DecodeErr.Error()))
		fmt.Fprintf(out, "  ! values below reflect only what parsed before the error\n")
	}
	if rep.InvalidErr != nil {
		// Worded apart from a decode error on purpose: this file parsed, every
		// value below is what it says, and what is wrong is one value.
		_, _ = fmt.Fprintf(out, "  ! validation error: %s\n", safeText(rep.InvalidErr.Error()))
		_, _ = fmt.Fprintf(out, "  ! the file parsed, and commands refuse it until this value is fixed; a key marked %s below was not loaded\n", provenanceRefused)
	}
	fmt.Fprintln(out)

	// The host scalars lead: walkStruct emits every leaf of a level before
	// recursing, so the root's own fields always precede the first section.
	n := 0
	for ; n < len(entries) && entries[n].Group == ""; n++ {
		writeEntry(out, entries[n])
	}
	fmt.Fprintf(out, "\nhost scalars resolved (built-in fallbacks applied)\n")
	_, _ = fmt.Fprintf(out, "  log_level  %s\n", safeTitle(hosts.LogLevel))
	fmt.Fprintf(out, "  log_file   %s\n", termsafe.QuotePath(hosts.LogFile))

	// lastTop tracks the top-level section so its header prints exactly once;
	// lastGroup tracks the nested path so [review.gitea] gets its own.
	lastTop, lastGroup := "\x00", "\x00"
	for _, e := range entries[n:] {
		top, _, _ := strings.Cut(e.Group, ".")
		if top != lastTop {
			fmt.Fprintf(out, "\n[%s]\n", top)
			lastTop, lastGroup = top, top
		}
		if e.Group != lastGroup {
			fmt.Fprintf(out, "\n  [%s]\n", e.Group)
			lastGroup = e.Group
		}
		writeEntry(out, e)
	}

	fmt.Fprintf(out, "\n[launch] resolved (built-in fallbacks and binary precedence applied)\n")
	if resolved.ConfigNote == launchNoteMergePending {
		_, _ = fmt.Fprintf(out, "  launch.config        %s (%s)\n", termsafe.QuotePath(resolved.ConfigPath), launchNoteMergePending)
	}
	if resolved.ConfigNote == launchNoteLegacy {
		_, _ = fmt.Fprintf(out, "  launch.config        %s (legacy; config.toml has no [launch] section)\n", termsafe.QuotePath(resolved.ConfigPath))
	}
	_, _ = fmt.Fprintf(out, "  launch.harness       %s\n", safeTitle(resolved.Harness))
	if resolved.Harness == "pi" && resolved.Provider != "" {
		_, _ = fmt.Fprintf(out, "  launch.provider      %s\n", safeTitle(resolved.Provider))
	}
	_, _ = fmt.Fprintf(out, "  launch.model         %s\n", safeTitle(resolved.Model))
	switch resolved.Harness {
	case "codex":
		_, _ = fmt.Fprintf(out, "  launch.approval      %s\n", safeTitle(resolved.ApprovalPolicy))
		_, _ = fmt.Fprintf(out, "  launch.sandbox       %s\n", safeTitle(resolved.Sandbox))
	case "agy":
		if resolved.Effort != "" {
			_, _ = fmt.Fprintf(out, "  launch.effort        %s\n", safeTitle(resolved.Effort))
		}
		_, _ = fmt.Fprintf(out, "  launch.permission    %s\n", safeTitle(resolved.PermissionMode))
		_, _ = fmt.Fprintf(out, "  launch.allow_danger  %v\n", resolved.AllowDanger != nil && *resolved.AllowDanger)
		_, _ = fmt.Fprintf(out, "  launch.agy_skip_permissions  %v\n", resolved.AgySkipPermissions != nil && *resolved.AgySkipPermissions)
	case "claude":
		// Spelled out rather than left blank: this block is a fixed field list,
		// so an empty column would read as "unset" when the operative fact is
		// that no flag is emitted and Claude Code's own default governs.
		effort := resolved.Effort
		if effort == "" {
			effort = "(none — claude default)"
		}
		_, _ = fmt.Fprintf(out, "  launch.effort        %s\n", safeTitle(effort))
		_, _ = fmt.Fprintf(out, "  launch.permission    %s\n", safeTitle(resolved.PermissionMode))
		_, _ = fmt.Fprintf(out, "  launch.allow_danger  %v\n", resolved.AllowDanger != nil && *resolved.AllowDanger)
	default:
		// Set only for a harness declared in [launch.harnesses].
		if resolved.Effort != "" {
			_, _ = fmt.Fprintf(out, "  launch.effort        %s\n", safeTitle(resolved.Effort))
		}
		if resolved.PermissionMode != "" {
			_, _ = fmt.Fprintf(out, "  launch.permission    %s\n", safeTitle(resolved.PermissionMode))
		}
	}
	// safeText, not a path helper: resolveLaunchView overloads BinaryPath with
	// "(unresolved: <error>)" when resolution fails, so it is not always a
	// path, and a middle cut would drop the error's own words.
	_, _ = fmt.Fprintf(out, "  %-20s %s\n", resolved.BinaryLabel, safeText(resolved.BinaryPath))
	fmt.Fprintf(out, "  launch.projects      %d configured\n", resolved.Projects)
	if w := resolved.Worker; w != nil {
		_, _ = fmt.Fprintf(out, "  launch.worker        %s  (no project matched; launch which shows a directory's)\n", safeText(workerPostureSummary(w)))
		if w.Settings != "" {
			_, _ = fmt.Fprintf(out, "                       settings: %s\n", safeText(w.Settings))
		}
		if w.Tools != nil {
			_, _ = fmt.Fprintf(out, "                       tools: %s\n", safeText(strings.Join(*w.Tools, ", ")))
		}
		if w.Refused != "" {
			_, _ = fmt.Fprintf(out, "                       refused: %s\n", safeText(w.Refused))
		}
	}
	if resolved.HomeNote != "" {
		_, _ = fmt.Fprintf(out, "  launch.home          (unresolved: %s; ~ paths in [launch] are not expanded)\n", safeText(resolved.HomeNote))
	}

	if len(rep.Unrecognized) > 0 {
		fmt.Fprintf(out, "\nunrecognized keys (present in the file, bound to nothing — check spelling and section):\n")
		// Quoted, each capped, at most a handful shown (#761): the same
		// rendering every other unknown-key error uses. The --json array
		// keeps each key verbatim; it is the stable machine surface.
		line := tomlerr.KeyStrings(rep.Unrecognized)
		if more := len(rep.Unrecognized) - tomlerr.MaxKeysShown; more > 0 {
			line += fmt.Sprintf(" (%d more; see --json)", more)
		}
		_, _ = fmt.Fprintf(out, "  %s\n", line)
	}
}

// writeEntry renders one leaf: dotted key, value, provenance marker. The key
// column fits the longest key config.Config carries today
// (launch.defaults.codex_binary_path); a longer one simply pushes its own row.
//
// Only display is escaped. The key is code-authored — it comes from the struct
// tags walkStruct reads — so escaping it would be escaping our own text.
func writeEntry(out io.Writer, e configEntry) {
	_, _ = fmt.Fprintf(out, "  %-34s %-28s %s\n", e.Key, safeText(e.display), provenance(e))
}

// provenanceRefused marks a key the file sets to a value the loader refused.
// "(set)" would say the value is in effect, and it is not.
const provenanceRefused = "(refused — not loaded)"

// provenance renders the set/default marker that distinguishes "the file asked
// for this" from "this is a built-in fallback" — the distinction the whole
// command turns on — and the third case, a value the file asked for and the
// loader refused.
func provenance(e configEntry) string {
	switch {
	case e.Refused:
		return provenanceRefused
	case e.Set:
		return "(set)"
	}
	return "(default)"
}

// emitConfigJSON writes the stable machine-readable document.
func emitConfigJSON(out io.Writer, entries []configEntry, rep config.Report, hosts hostResolvedView, resolved launchResolvedView, envResolved []envResolvedEntry) error {
	doc := configReport{
		EnvResolved:    envResolved,
		Path:           rep.Path,
		Found:          rep.Found,
		Unrecognized:   rep.Unrecognized,
		Entries:        entries,
		HostResolved:   hosts,
		LaunchResolved: resolved,
	}
	if doc.Unrecognized == nil {
		doc.Unrecognized = []string{}
	}
	if rep.PathErr != nil {
		doc.PathError = rep.PathErr.Error()
	}
	if rep.DecodeErr != nil {
		doc.DecodeError = rep.DecodeErr.Error()
	}
	if rep.InvalidErr != nil {
		doc.ValidationError = rep.InvalidErr.Error()
	}
	enc := termsafe.JSONEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

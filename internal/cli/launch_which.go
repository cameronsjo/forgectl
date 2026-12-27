package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func newLaunchWhichCmd(boundary *config.LegacyMigrationBoundary, cfg config.Config, th theme.Theme) *cobra.Command {
	var (
		asJSON       bool
		harnessName  string
		roleName     string
		allowGuarded bool
	)
	cmd := &cobra.Command{
		Use:   "which",
		Short: "Print the resolved launch profile for the current directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, err := launchWorkingDirectory()
			if err != nil {
				return err
			}
			effLaunch, notice, effFrom, unknownWarn := autoMigrateOrWarnLegacyLaunch(boundary, cfg)
			if notice != "" && !asJSON {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "forgectl: "+safeText(notice))
			}
			// Printed under --json too: stderr leaves the payload alone, and an
			// ignored key changes the posture the payload reports (#1699).
			if unknownWarn != "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "forgectl: "+unknownWarn)
			}
			cfg.Launch = effLaunch
			lc, source := resolveLaunchConfigSource(boundary, cfg, effFrom)
			src := source.label()
			profile, err := launch.Resolve(lc, cwd)
			if err != nil {
				return WithExitCode(termsafe.Error(err), exitUsage)
			}
			if harnessName != "" {
				profile, err = launch.ApplyHarnessOverride(profile, lc, harnessName)
				if err != nil {
					return WithExitCode(termsafe.Error(err), exitUsage)
				}
			}
			// The injected block is not part of the profile, so without this
			// `which` reports a posture that omits variables the launch will
			// carry — and a bad [proxy] launch_profile printed as a clean
			// posture that every launch refuses. Exit 2 matches the launch
			// paths: a read-only verb must not disagree with them about
			// whether this config can launch.
			injected, err := injectedLaunchKeys(cfg)
			if err != nil {
				return WithExitCode(termsafe.Error(err), exitUsage)
			}
			// Where a bare `forgectl launch` would start the session: only a
			// claude session moves to the repository's settings root, so
			// every other harness reports none.
			runDir := ""
			if profile.Harness == "claude" {
				runDir = launch.SettingsRoot(cwd)
			}
			// Optional role resolution (--role <name>): validates the role
			// against the resolved harness and run directory, matching
			// `forgectl launch --role <name>`.
			var resolvedRole *launch.ResolvedRole
			if roleName != "" {
				roleDir := runDir
				if roleDir == "" {
					roleDir = cwd
				}
				r, rerr := launch.ResolveRole(lc, roleName, profile.Harness, roleDir, os.Environ(), allowGuarded)
				if rerr != nil {
					return WithExitCode(termsafe.Error(rerr), exitUsage)
				}
				resolvedRole = &r
			}
			// What a worker started here would get (forgectl#1125): a worker
			// does not read [launch.defaults], so the profile above is not
			// its posture. Resolved through the launch's own worker path.
			worker, err := launch.ResolveWorkerPosture(lc, cwd)
			if err != nil {
				return WithExitCode(termsafe.Error(err), exitUsage)
			}
			// The blocks that would have applied here but were refused for a
			// symlink inside a repository. Resolve only logs them, and the
			// payload would otherwise show the fallback posture with no hint
			// why (forgectl#1571).
			refused, err := launch.RefusedMatches(lc, cwd)
			if err != nil {
				return WithExitCode(termsafe.Error(err), exitUsage)
			}
			if asJSON {
				doc := buildLaunchWhichJSON(profile, cwd, runDir, source, injected)
				doc.Worker = buildLaunchWhichWorkerJSON(worker)
				doc.RefusedMatches = buildLaunchWhichRefusedJSON(refused)
				if resolvedRole != nil {
					doc.Role = buildLaunchWhichRoleJSON(*resolvedRole)
				}
				return encodeLaunchWhichJSON(cmd.OutOrStdout(), doc)
			}
			out := th.Writer(cmd.OutOrStdout(), os.Environ())
			printLaunchProfile(out, th, profile, cwd, runDir, src, injected)
			printRefusedMatches(out, th, refused)
			if resolvedRole != nil {
				printLaunchRole(out, th, *resolvedRole)
			}
			printWorkerPosture(out, th, worker)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false,
		`emit {"directory":...,"run_directory":...,"config":...,"config_path":...,"config_note":...,"matched":...,"harness":...,"model":...,"effort":...,"permission_mode":...,"allow_danger":...,"env_keys":[...],"injected_env_keys":[...],"add_dir":[...]} to stdout, plus "refused_matches":[{"match":...,"symlink":...,"worktree":...}] when a project block was refused here, and "unmapped_fields":[...] when a harness declared in [launch.harnesses] is not passed some of them, or "refused":... when a launch would refuse it`)
	cmd.Flags().StringVar(&harnessName, "harness", "", "override the resolved harness (claude, codex, pi, agy, or a name from [launch.harnesses])")
	cmd.Flags().StringVar(&roleName, "role", "", "preview a [launch.roles.<name>] role profile alongside the resolved directory profile")
	cmd.Flags().BoolVar(&allowGuarded, "allow-guarded-plugin-disable", false, "bypass the fail-closed guard-hook safety check when previewing --role disable_plugins")
	return cmd
}

// launchWhichJSON is the --json wire shape for `launch which`. Env is
// represented only by its sorted key NAMES — the same key-names-only rule
// printLaunchProfile's terminal row applies, because `which` output (human or
// machine) is the kind of thing pasted into an issue or an agent transcript,
// and a configured env value is exactly where a secret lives.
type launchWhichJSON struct {
	Directory string `json:"directory"`
	// RunDirectory is where a bare `forgectl launch` starts the session: the
	// repository's settings root for a claude launch from a subfolder,
	// otherwise Directory. Present for the claude harness only, the one that
	// can move (launch.SettingsRoot).
	RunDirectory string `json:"run_directory,omitempty"`
	// Config is the human source label: the path, then any note in
	// parentheses. ConfigPath and ConfigNote carry the two apart.
	Config string `json:"config"`
	// ConfigPath is the file the profile was read from, or would be (a
	// missing config.toml), usable as a path.
	ConfigPath string `json:"config_path"`
	// ConfigNote is "" for the file's own [launch] section, else why it is
	// not: "legacy", "missing — built-in defaults", and the like.
	ConfigNote         string   `json:"config_note"`
	Matched            string   `json:"matched"`
	Harness            string   `json:"harness"`
	Model              string   `json:"model"`
	Effort             string   `json:"effort"`
	PermissionMode     string   `json:"permission_mode"`
	AllowDanger        bool     `json:"allow_danger"`
	AgySkipPermissions *bool    `json:"agy_skip_permissions,omitempty"`
	EnvKeys            []string `json:"env_keys"`
	// InjectedEnvKeys names the variables forgectl itself adds to the harness
	// environment — the bench telemetry block and the [proxy] launch_profile.
	// Names only, same rule as EnvKeys: this answers "will my proxy be
	// applied?", which no verb could answer before, without putting a proxy
	// URL on a surface that gets pasted into an issue.
	InjectedEnvKeys []string `json:"injected_env_keys"`
	AddDir          []string `json:"add_dir"`
	// UnmappedFields names the fields above that a harness declared in
	// [launch.harnesses] has no mapping for, so the launch does not pass them.
	// Absent for a built-in harness.
	UnmappedFields []string `json:"unmapped_fields,omitempty"`
	// Refused is why a launch would refuse a harness declared in
	// [launch.harnesses], absent when it would not.
	Refused string `json:"refused,omitempty"`
	// Worker is the posture a worker started in Directory gets: a worker
	// reads [launch.worker], not [launch.defaults], so the fields above are
	// not its posture (forgectl#1125).
	Worker *launchWhichWorkerJSON `json:"worker,omitempty"`
	// Role is the resolved [launch.roles.<name>] profile when --role is given.
	Role *launchWhichRoleJSON `json:"role,omitempty"`
	// RefusedMatches is the project blocks that would have applied in
	// Directory but were not followed, because their match goes through a
	// symlink inside a git worktree. Absent when there are none.
	RefusedMatches []launchWhichRefusedJSON `json:"refused_matches,omitempty"`
}

// launchWhichRefusedJSON is one refused [[launch.project]] match. Error is set,
// and Worktree empty, when the check for a worktree itself failed.
type launchWhichRefusedJSON struct {
	Match    string `json:"match"`
	Symlink  string `json:"symlink"`
	Worktree string `json:"worktree,omitempty"`
	Error    string `json:"error,omitempty"`
}

func buildLaunchWhichRefusedJSON(refused []launch.RefusedMatch) []launchWhichRefusedJSON {
	var out []launchWhichRefusedJSON
	for _, r := range refused {
		j := launchWhichRefusedJSON{Match: r.Match, Symlink: r.Symlink, Worktree: r.Worktree}
		if r.Err != nil {
			j.Error = r.Err.Error()
		}
		out = append(out, j)
	}
	return out
}

// printRefusedMatches renders one row per refused project block, under the
// profile that applied instead.
func printRefusedMatches(w io.Writer, th theme.Theme, refused []launch.RefusedMatch) {
	styles := th.Styles()
	for i, r := range refused {
		label := ""
		if i == 0 {
			label = "refused"
		}
		why := r.Symlink + " is a symlink inside the git worktree " + r.Worktree
		if r.Err != nil {
			why = r.Symlink + " is a symlink that may be inside a git worktree: " + r.Err.Error()
		}
		_, _ = fmt.Fprintln(w, renderSafe(styles.Muted.Width(14).Render, label)+
			renderSafe(styles.Muted.Italic(true).Render, "match "+r.Match+" does not apply: "+why))
	}
}

// launchWhichRoleJSON is the --json wire shape for `launch which --role <name>`.
type launchWhichRoleJSON struct {
	Name                     string   `json:"name"`
	Posture                  string   `json:"posture,omitempty"`
	CharterFile              string   `json:"charter_file,omitempty"`
	SessionName              string   `json:"session_name,omitempty"`
	DisablePlugins           []string `json:"disable_plugins"`
	DisabledPlugins          []string `json:"disabled_plugins"`
	GuardedPlugins           []string `json:"guarded_plugins"`
	ExcludeClaudeMD          bool     `json:"exclude_claude_md"`
	ClaudeMDExcludes         []string `json:"claude_md_excludes"`
	AllowUnsafePluginDisable bool     `json:"allow_unsafe_plugin_disable,omitempty"`
	Notes                    []string `json:"notes"`
}

func buildLaunchWhichRoleJSON(r launch.ResolvedRole) *launchWhichRoleJSON {
	nonNil := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	return &launchWhichRoleJSON{
		Name:                     r.Name,
		Posture:                  r.Posture,
		CharterFile:              r.CharterFile,
		SessionName:              r.SessionName,
		DisablePlugins:           nonNil(r.DisablePlugins),
		DisabledPlugins:          nonNil(r.DisabledPlugins),
		GuardedPlugins:           nonNil(r.GuardedPlugins),
		ExcludeClaudeMD:          r.ExcludeClaudeMD,
		ClaudeMDExcludes:         nonNil(r.ClaudeMDExcludes),
		AllowUnsafePluginDisable: r.AllowUnsafePluginDisable,
		Notes:                    nonNil(r.Notes),
	}
}

func printLaunchRole(w io.Writer, th theme.Theme, r launch.ResolvedRole) {
	styles := th.Styles()
	labelStyle := styles.Muted.Width(14)
	valueStyle := styles.Fg
	dimStyle := styles.Muted.Italic(true)
	row := func(label, value string, style func(...string) string) {
		_, _ = fmt.Fprintln(w, renderSafe(labelStyle.Render, label)+renderSafe(style, value))
	}
	summary := r.Name
	if r.Posture != "" {
		summary += "  (" + r.Posture + ")"
	}
	row("role", summary, valueStyle.Render)
	if r.CharterFile != "" {
		row("", "charter: "+r.CharterFile, valueStyle.Render)
	}
	if r.SessionName != "" {
		row("", "session_name: "+r.SessionName, valueStyle.Render)
	}
	if len(r.DisabledPlugins) > 0 {
		row("", "disabled plugins: "+strings.Join(r.DisabledPlugins, ", "), valueStyle.Render)
	}
	if len(r.GuardedPlugins) > 0 {
		row("", "guarded plugins (kept on): "+strings.Join(r.GuardedPlugins, ", "), dimStyle.Render)
	}
	if len(r.ClaudeMDExcludes) > 0 {
		row("", "claude.md excludes: "+strings.Join(r.ClaudeMDExcludes, ", "), valueStyle.Render)
	}
	for _, n := range r.Notes {
		row("", "note: "+n, dimStyle.Render)
	}
}

// launchWhichWorkerJSON is the effective worker posture. Posture names each
// field the harness takes with its source: "default" (the built-in worker
// value), "launch.worker", or "repo-profile" (the matched project block's
// stricter value). Refused is the worker floor's refusal, empty when a worker
// may start here.
type launchWhichWorkerJSON struct {
	Harness string                   `json:"harness"`
	Posture []launchWhichPostureJSON `json:"posture"`
	Notes   []string                 `json:"notes"`
	Refused string                   `json:"refused,omitempty"`
	// Settings is the [launch.worker] settings file a claude worker merges
	// into its --settings, as configured (#1323).
	Settings string `json:"settings,omitempty"`
	// Tools is the [launch.worker] tools allowlist a claude worker gets as
	// --tools, as configured; absent means every built-in tool. A pointer so
	// a configured empty list (which the launch refuses) still shows as [].
	Tools *[]string `json:"tools,omitempty"`
}

type launchWhichPostureJSON struct {
	Field  string `json:"field"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

func buildLaunchWhichWorkerJSON(w launch.WorkerPosture) *launchWhichWorkerJSON {
	out := &launchWhichWorkerJSON{Harness: w.Harness, Posture: []launchWhichPostureJSON{}, Notes: []string{}, Refused: w.Refused, Settings: w.Settings}
	if w.Tools != nil {
		tools := w.Tools
		out.Tools = &tools
	}
	for _, v := range w.Values {
		out.Posture = append(out.Posture, launchWhichPostureJSON(v))
	}
	if w.Notes != nil {
		out.Notes = w.Notes
	}
	return out
}

// workerPostureSummary is the one-line worker posture: the harness, then each
// field with its value and source.
func workerPostureSummary(w *launchWhichWorkerJSON) string {
	parts := make([]string, 0, len(w.Posture))
	for _, v := range w.Posture {
		parts = append(parts, fmt.Sprintf("%s %s (%s)", v.Field, v.Value, v.Source))
	}
	switch {
	case len(parts) > 0:
		return w.Harness + "  " + strings.Join(parts, ", ")
	case w.Refused == "":
		return w.Harness + "  (no posture flags)"
	}
	return w.Harness
}

// printWorkerPosture renders the worker row under the launch profile.
func printWorkerPosture(w io.Writer, th theme.Theme, p launch.WorkerPosture) {
	styles := th.Styles()
	labelStyle := styles.Muted.Width(14)
	valueStyle := styles.Fg
	dimStyle := styles.Muted.Italic(true)
	row := func(label, value string, style func(...string) string) {
		_, _ = fmt.Fprintln(w, renderSafe(labelStyle.Render, label)+renderSafe(style, value))
	}

	view := buildLaunchWhichWorkerJSON(p)
	row("worker", workerPostureSummary(view), valueStyle.Render)
	if view.Settings != "" {
		row("", "settings: "+view.Settings, valueStyle.Render)
	}
	if view.Tools != nil {
		row("", "tools: "+strings.Join(*view.Tools, ", "), valueStyle.Render)
	}
	if view.Refused != "" {
		row("", "refused: "+view.Refused, dimStyle.Render)
	}
	for _, n := range view.Notes {
		row("", "note: "+n, dimStyle.Render)
	}
}

// buildLaunchWhichJSON converts a resolved profile into the --json wire
// shape. Slice fields are never nil so the encoder emits [] rather than null
// for a profile with no env or no add-dir entries.
func buildLaunchWhichJSON(p launch.Profile, cwd, runDir string, src launchConfigSource, injected []string) launchWhichJSON {
	envKeys := launch.SortedEnvKeys(p.Env)
	if envKeys == nil {
		envKeys = []string{}
	}
	if injected == nil {
		injected = []string{}
	}
	addDir := p.AddDir
	if addDir == nil {
		addDir = []string{}
	}
	doc := launchWhichJSON{
		Directory:       cwd,
		RunDirectory:    runDir,
		Config:          src.label(),
		ConfigPath:      src.Path,
		ConfigNote:      src.Note,
		Matched:         p.Match,
		Harness:         p.Harness,
		Model:           p.Model,
		Effort:          p.Effort,
		PermissionMode:  p.PermissionMode,
		AllowDanger:     p.AllowDanger,
		EnvKeys:         envKeys,
		InjectedEnvKeys: injected,
		AddDir:          addDir,
		UnmappedFields:  launch.UnmappedFields(p),
		Refused:         declaredHarnessRefusal(p),
	}
	if p.Harness == "agy" {
		skip := p.AgySkipPermissions && p.AllowDanger
		doc.AgySkipPermissions = &skip
	}
	return doc
}

// declaredHarnessRefusal is why a launch would refuse p's declared harness, or
// "" for none, and for every built-in one.
func declaredHarnessRefusal(p launch.Profile) string {
	if p.Custom == nil {
		return ""
	}
	if err := p.Validate(); err != nil {
		return err.Error()
	}
	return ""
}

// encodeLaunchWhichJSON encodes a built document through the sanctioned
// termsafe seam. Nothing is written before a marshal error, so a failing
// writer or encoder never leaves a partial document on stdout.
func encodeLaunchWhichJSON(w io.Writer, doc launchWhichJSON) error {
	enc := termsafe.JSONEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func printLaunchProfile(w io.Writer, th theme.Theme, p launch.Profile, cwd, runDir, confPath string, injected []string) {
	styles := th.Styles()
	labelStyle := styles.Muted.Width(14)
	valueStyle := styles.Fg
	titleStyle := styles.Accent
	dimStyle := styles.Muted.Italic(true)

	row := func(label, value string) {
		_, _ = fmt.Fprintln(w, renderSafe(labelStyle.Render, label)+renderSafe(valueStyle.Render, value))
	}
	rowDim := func(label, value string) {
		_, _ = fmt.Fprintln(w, renderSafe(labelStyle.Render, label)+renderSafe(dimStyle.Render, value))
	}

	_, _ = fmt.Fprintln(w, titleStyle.Render("launch profile")+renderSafe(dimStyle.Render, "  "+cwd))
	row("config", confPath)
	if runDir != "" && runDir != cwd {
		row("runs in", runDir+"  (settings root; --here to stay)")
	}

	matched := p.Match
	if matched == "" {
		rowDim("matched", "(defaults only)")
	} else {
		row("matched", matched)
	}
	row("harness", p.Harness)
	if p.Harness == "pi" && p.Provider != "" {
		row("provider", p.Provider)
	}
	row("model", p.Model)
	switch p.Harness {
	case "codex":
		row("approval", p.ApprovalPolicy)
		row("sandbox", p.Sandbox)
	case "agy":
		if p.Effort != "" {
			row("effort", p.Effort)
		}
		row("permission", p.PermissionMode)
		row("allow danger", fmt.Sprintf("%t", p.AllowDanger))
		row("skip perms", fmt.Sprintf("%t", p.AgySkipPermissions && p.AllowDanger))
	case "claude":
		// Omitted rather than shown empty when no level resolved: an absent
		// --effort means Claude Code's own default applies, which is a
		// different statement from "effort is blank". Matches the conditional
		// env/add-dir rows below.
		if p.Effort != "" {
			row("effort", p.Effort)
		}
		row("permission", p.PermissionMode)
		row("allow danger", fmt.Sprintf("%t", p.AllowDanger))
	default:
		// A harness declared in config.toml takes the fields it maps.
		if p.Custom == nil {
			break
		}
		if p.Effort != "" {
			row("effort", p.Effort)
		}
		row("permission", p.PermissionMode)
		if why := declaredHarnessRefusal(p); why != "" {
			rowDim("refused", why)
		} else if fields := launch.UnmappedFields(p); len(fields) > 0 {
			rowDim("not passed", strings.Join(fields, ", ")+"  ([launch.harnesses."+p.Harness+"] does not map them)")
		}
	}

	// Env renders its sorted KEY NAMES only, never its values: this is arbitrary
	// environment injected into the launched harness, so it is where an
	// ANTHROPIC_API_KEY or GH_TOKEN sits, and `which` output is the kind of
	// thing pasted into an issue or a terminal share. The key names carry the
	// signal an operator needs here — which variables the profile injects.
	// Same policy, same rendering as the sibling surface: leafValue's
	// reflect.Map arm in internal/cli/config_cmd.go.
	if len(p.Env) > 0 {
		row("env", redactedMapDisplay(launch.SortedEnvKeys(p.Env)))
	}
	// Injected is a separate row from env on purpose: one is what the operator
	// configured for this directory, the other is what forgectl adds on top,
	// and collapsing them would hide which is which.
	if len(injected) > 0 {
		row("injected", redactedMapDisplay(injected))
	}
	for i, d := range p.AddDir {
		label := ""
		if i == 0 {
			label = "add-dir"
		}
		row(label, d)
	}
}

// renderSafe establishes the ordering invariant for styled terminal output:
// untrusted text is escaped first, then the trusted renderer may add ANSI.
func renderSafe(render func(...string) string, untrusted string) string {
	return render(safeText(untrusted))
}

// launchGetwd is os.Getwd, a variable only so a test can make it fail.
var launchGetwd = os.Getwd

// launchWorkingDirectory is the working directory `launch` and `launch which`
// resolve a profile for. Its *PathError goes through termsafe.Error BEFORE the
// wrap (#832): termsafe.Error reconstructs and caps the path only for a
// *PathError that is the error itself, so wrapping first rendered the path
// escaped but at full length.
func launchWorkingDirectory() (string, error) {
	cwd, err := launchGetwd()
	if err != nil {
		return "", fmt.Errorf("determine working directory: %w", termsafe.Error(err))
	}
	return cwd, nil
}

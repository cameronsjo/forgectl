package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/fang"
	cterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
	"github.com/cameronsjo/forgectl/internal/tui"
)

// errHeadlessMenuRoute is returned when a non-interactive invocation would
// have opened the TUI menu but Cobra/fang handled it as a silent success
// instead — a bare invoke, or a known parent swallowing an unrecognized
// subverb into its own help, both print via flag.ErrHelp and return nil.
// Left alone that would exit 0 having dispatched nothing; this turns it into
// a failure so scripts/CI/an agent driving forgectl headlessly can tell.
var errHeadlessMenuRoute = errors.New("forgectl: no command to run outside a terminal; see the usage above")

// isInteractiveTTY is the TUI's TTY gate — package-level so decideRoute's
// callers (and tests, via the plain-bool seam below) don't need a real
// terminal. Bubble Tea needs both stdin (input) and stdout (the drawn
// screen); env.go's isTerminal only gates a single stdin prompt, so this is
// a separate check rather than a reuse of that seam.
var isInteractiveTTY = func() bool {
	return interactiveTTY(
		term.IsTerminal(int(os.Stdin.Fd())),
		term.IsTerminal(int(os.Stdout.Fd())),
	)
}

func interactiveTTY(stdinTTY, stdoutTTY bool) bool { return stdinTTY && stdoutTTY }

// termIsDumb reports TERM=dumb, where a full-screen view cannot be drawn, so
// the hub, the desk and the cockpit refuse with a pointer to
// their plain forms (#1152). A seam, so a test pins it either way whatever
// TERM the test runs under.
var termIsDumb = func() bool { return tui.DumbTerminal(os.Getenv("TERM")) }

// errHubDumbTerminal is the hub's refusal under TERM=dumb.
var errHubDumbTerminal = tui.DumbTerminalError("the menu", "forgectl menu for its contents as text, or forgectl --help")

// fangTrustsProbe reports whether to believe the background fang detected.
// Fang v1.0.0 probes only when os.Stdout is a TTY (and otherwise passes a
// hard-coded light placeholder), so both halves are required: fang actually
// probed, and forgectl's own policy allows a probe in this environment
// (stdin TTY, NO_COLOR unset, TERM not screen*/tmux*). Package-level so tests
// can pin either answer. It reads os.Stdout, not root.OutOrStdout(): fang
// checks os.Stdout even when SetOut redirects its writer.
var fangTrustsProbe = func() bool {
	return fangTrustsProbeFor(cterm.IsTerminal(os.Stdout.Fd()), currentProbeEnv())
}

// fangTrustsProbeFor is the pure decision behind fangTrustsProbe.
func fangTrustsProbeFor(fangProbed bool, env theme.Env) bool {
	return fangsafe.TrustsProbeFor(fangProbed, env)
}

// The startup steps Execute runs, behind package-level seams so the entry
// tests can replace each with a fail-if-called sentinel. That is how the
// ordering guarantee is asserted rather than merely read: `surface _exec` must
// be claimed before any of these run, and reading the source proves that only
// until the next edit.
//
// osArgs is here for the same reason — Execute reads process argv directly,
// which is the behavior under test, so the test has to be able to set it.
var (
	captureEnvSnapshot    = config.CaptureEnvSnapshot
	prepareLegacyBoundary = config.PrepareLegacyMigrationBoundary
	setupLogger           = config.SetupLogger
	buildRoot             = defaultBuildRoot
	buildRootArgs         []string
	osArgs                = os.Args
)

func defaultBuildRoot(deps module.Deps) *cobra.Command {
	if buildRootArgs != nil {
		return newRootForArgs(deps, buildRootArgs)
	}
	return newRoot(deps)
}

// processArgs returns the arguments after the program name, tolerating an argv
// with no program name at all. Go's runtime normally guarantees os.Args[0], but
// an execve with argc == 0 does not, and this is read on the binary's first
// executable statement — the one place a panic has nothing to report it.
func processArgs() []string {
	if len(osArgs) == 0 {
		return nil
	}
	return osArgs[1:]
}

// Execute is the binary's entrypoint. It claims a surface bootstrap re-entry
// before doing anything else, then normalizes argv (forgiveness layer) and
// gives an eligible unknown top-level verb to the extension rungs before either
// opening the TUI (bare invoke or an external-command miss — the thumb-mode
// affordance) or handing off to fang for styled help/errors/version.
func Execute(ctx context.Context) error {
	userCancelled.Store(false)
	return finishCancel(executeFn(ctx))
}

// executeFn is the dispatch Execute wraps, a seam so a test can end it in a
// cancel and check the exit code without a terminal.
var executeFn = execute

func execute(ctx context.Context) error {
	// FIRST, ahead of every line below. A `surface _exec` re-entry carries a
	// private socket path and a one-use rendezvous nonce in argv, and every
	// statement after this one either does work that invocation does not need
	// or writes something derived from argv into the log. See surface_exec.go.
	//
	// argv[0] is not assumed to exist: an execve with argc == 0 would otherwise
	// panic on the binary's first executable statement, before any logger or
	// recovery exists to say why.
	if handled, err := trySurfaceExec(ctx, processArgs(), productionTrampolineRuntime()); handled {
		// This path returns before fang exists, so nothing downstream renders
		// the error — without this the operator gets a bare non-zero exit.
		//
		// Everything reachable here is fixed category text: the classifier's
		// refusals and the trampoline's are bare sentinels precisely because
		// this stderr is the terminal manager's pane, so none of them carry a
		// socket path, a nonce, or anything from the invocation.
		//
		// errHarnessExit is the exception, and it is suppressed rather than
		// printed. It means an ordinary session ended non-zero — the harness
		// has already written its own diagnostics to this same stderr, and a
		// second line beneath them is noise on every failed claude run. Its
		// exit code still propagates; only the message is dropped.
		if err != nil && !errors.Is(err, errHarnessExit) {
			fmt.Fprintln(os.Stderr, safeText(err.Error()))
		}
		return err
	}

	// Before anything builds a colour writer — fang builds two of its own, and
	// they are not reachable from a call site.
	normalizeColorEnv()

	args := normalizeArgs(processArgs())
	if handled, err := tryCompanionFastPath(args, currentExternalCommandRuntime()); handled {
		return err
	}

	// Both steps below return before fang exists and before the config gate,
	// so a failure here reports itself through preFangFailure: its own line,
	// or under --json the verb's one failure object. The tree does not exist
	// yet, so preFangFailure builds one over default config only when argv
	// mentions --json and it must find the verb. CaptureEnvSnapshot fails on an
	// environment the operator controls — $HOME unset, or a relative
	// $XDG_CONFIG_HOME (os.UserConfigDir refuses one) — and a hook verb must
	// not fail the turn over it, the same exemption the config gate makes
	// (#738). The hook then runs on built-in defaults with no legacy boundary;
	// every other verb stops here, as before.
	var legacyBoundary *config.LegacyMigrationBoundary
	var cfg config.Config
	defaultRoot := func() *cobra.Command { return buildRoot(productionDeps(config.Config{}, nil, io.Discard)) }
	env, err := captureEnvSnapshot()
	if err != nil {
		if !invokesHookVerb(args) {
			return preFangFailure(defaultRoot, args, WithExitCode(err, preFangUsageExit(args)))
		}
	} else if needsLegacyBoundary(args) {
		legacyBoundary, err = prepareLegacyBoundary(env, config.NativeMigrationFS())
		if err != nil {
			return preFangFailure(defaultRoot, args, err)
		}
		defer legacyBoundary.Close() //nolint:errcheck
		if legacyBoundary != nil && !errors.Is(legacyBoundary.Refusal, config.ErrLegacyPathControl) {
			cfg = config.LoadPath(legacyBoundary.ConfigPath)
		}
	} else if configPath := envConfigPath(env); configPath != "" {
		cfg = config.LoadPath(configPath)
	}
	closer := setupLogger(cfg)
	defer closer.Close()

	slog.Debug("Starting forgectl.", "version", meta.Version)
	var themeWarning strings.Builder
	deps := productionDeps(cfg, legacyBoundary, &themeWarning)
	buildRootArgs = args
	root := buildRoot(deps)
	buildRootArgs = nil
	printThemeWarning(os.Stderr, themeWarning.String(), root, args)
	// The gate's exempt-verb lookup gets the built root. Only
	// preFangFailure's --json lookup uses the default-config tree: a module
	// built over a config that failed to decode can stand in a stub without
	// its flags (projects does), which would hide the verb's --json.
	if err := configParseGate(cfg, root, args); err != nil {
		return preFangFailure(defaultRoot, args, WithExitCode(err, classExit(classUsage)))
	}
	builtRoot := func() *cobra.Command { return root }

	// The launcher intercept runs before TUI/fang routing: `forgectl launch …`
	// (and its `cl` alias) must reach claude byte-clean for builder/agents
	// passthrough and exec the resolved profile when bare, bypassing Cobra flag
	// parsing. Own-verbs (which/edit/init/doctor/help) fall through to fang for
	// styled help. Only an inert global flag (--no-icons) may precede the token —
	// a root --help/--version must reach fang, not be skipped into the launcher.
	if rest, ok := launchIntercept(args); ok {
		if handled, err := runLaunch(deps, rest); handled {
			// This path bypasses fang, which is what prints styled errors for
			// the normal command tree. Print here so an intercept error (e.g. a
			// bad FORGECTL_CLAUDE_BIN from ClaudePath) doesn't exit non-zero with
			// empty stderr — mirrors claunch's original main(). The launch
			// command declares no --json (everything after it is the
			// harness's), so this line stays plain even with --json in argv.
			if err != nil {
				return preFangFailure(builtRoot, args, err)
			}
			return nil
		}
	}

	if handled, err := tryExtensionRungs(root, args, currentExternalCommandRuntime()); handled {
		return err
	}

	noIcons := cfg.NoIcons || hasNoIcons(args)

	switch decideRoute(root, args, isInteractiveTTY()) {
	case routeTUI:
		if termIsDumb() {
			return preFangFailure(builtRoot, args, WithExitCode(errHubDumbTerminal, classExit(classUsage)))
		}
		if len(args) != 0 {
			root = buildRoot(deps)
		}
		slog.Debug("Launching TUI.", "no_icons", noIcons)
		opts := hubRunOptions(ctx, deps, root)
		opts.NoIcons = noIcons
		return runAction(ctx, deps, root, opts)
	case routeHeadlessMenu:
		// Route through Cobra/fang instead of the TUI: an unrecognized
		// top-level verb hits cobra's own "unknown command" + "did you mean"
		// suggestion path — previously unreachable, since the TUI intercepted
		// unknown verbs before Cobra ever saw them — which already returns a
		// non-nil error. A bare invoke or a bad subverb of a known parent
		// prints help and returns nil instead; errHeadlessMenuRoute turns
		// that into a failure so headless callers never read silence as
		// success.
		logDispatch("Headless; routing to Cobra/fang instead of the TUI.", root, args)
		root.SetOut(os.Stderr)
		if err := execCommand(ctx, root, args, deps.Theme); err != nil {
			return err
		}
		return errHeadlessMenuRoute
	default:
		logDispatch("Dispatching to command verb.", root, args)
		return execDispatch(ctx, deps, root, args, deps.Theme)
	}
}

// logDispatch is the ONLY way either dispatch path records what it is about to
// run. Both routes call it rather than composing their own slog.Debug, so the
// argv-safety rule has exactly one implementation and exactly one place a test
// can hold it to: no raw argv, ever — a canonical verb and a count.
//
// It exists as a function purely for that reason. Inline, the two call sites
// were one careless edit away from `"verb", args` again, and nothing would have
// gone red.
func logDispatch(msg string, root *cobra.Command, args []string) {
	slog.Debug(msg, "verb", canonicalVerb(root, args), "argc", len(args))
}

// unknownVerb is what the dispatch log records for a token that resolves to no
// registered command. The literal category, never the supplied token — an
// unrecognized first argument is exactly the case where argv is most likely to
// be something forgectl never composed.
const unknownVerb = "unknown"

// canonicalVerb maps argv to the NAME OF A REGISTERED COMMAND, or the literal
// "unknown". It is what the dispatch debug records instead of raw argv.
//
// The value is drawn from the live command tree rather than filtered against a
// list of things not to log. A denylist has to be updated every time a command
// learns a secret-bearing argument, and the failure mode of forgetting is a
// silent leak; resolving against the registered set means a token can only be
// logged if it is already a command name that shipped in the binary.
//
// An alias resolves to the command's canonical name, so the log says what ran
// rather than how it was spelled.
func canonicalVerb(root *cobra.Command, args []string) string {
	first, _ := firstNonFlag(args)
	if first == "" {
		return unknownVerb
	}
	if builtinVerbs[first] {
		return first
	}
	if child := findChild(root, first); child != nil {
		return child.Name()
	}
	return unknownVerb
}

// productionDeps assembles the dependency set every module constructor
// receives. It is a named function rather than an inline literal so the
// wiring is assertable: a seam that production forgets to fill is a nil
// interface a module would have to discover at its own call site. A bad [theme]
// is named on themeWarn.
func productionDeps(cfg config.Config, boundary *config.LegacyMigrationBoundary, themeWarn io.Writer) module.Deps {
	return module.Deps{
		Cfg:             cfg,
		Runner:          exec.OSRunner{},
		LegacyBoundary:  boundary,
		SensitiveRunner: exec.NewOSSensitiveRunner(),
		Theme:           resolveTheme(cfg, themeWarn),
	}
}

// legacyBoundaryVerbs are the normalized top-level verbs (and group aliases)
// whose execution can inspect or refuse over deps.LegacyBoundary
// (~/.config/claunch/claunch.conf). Hook verbs (`resume snapshot`, `surface
// event`) and stateless verbs (`--version`, `version`, `events`, `attention`,
// …) skip legacy fd-pinning and TOML probing on startup.
var legacyBoundaryVerbs = map[string]bool{
	"launch": true, "cl": true,
	"resume": true,
	"doctor": true,
	"config": true, "cfg": true,
	"init": true,
	"menu": true,
}

func needsLegacyBoundary(args []string) bool {
	if invokesHookVerb(args) {
		return false
	}
	first, _ := firstNonFlag(args)
	if first == "" {
		// Bare invoke (`forgectl`) can open the interactive hub menu, from
		// which the operator may run launch, resume, config, init, or doctor.
		// Flag-only invocations (`--version`, `-v`, `--help`, `-h`, `--skill`)
		// never open the hub and never read LegacyBoundary.
		return len(args) == 0
	}
	return legacyBoundaryVerbs[first]
}

// envConfigPath derives the config.toml path from an already-captured
// EnvSnapshot when prepareLegacyBoundary is skipped, mirroring its
// control-character refusal so a hostile $HOME or $XDG_CONFIG_HOME is never
// opened.
func envConfigPath(env config.EnvSnapshot) string {
	for _, v := range []string{env.Home, env.XDGConfigHome, env.UserConfigHome} {
		for _, r := range v {
			if unicode.IsControl(r) {
				return ""
			}
		}
	}
	base := env.UserConfigHome
	if base == "" {
		if env.Home == "" && env.XDGConfigHome == "" {
			return ""
		}
		var err error
		if base, err = os.UserConfigDir(); err != nil {
			return ""
		}
	}
	return filepath.Clean(filepath.Join(base, "forgectl", "config.toml"))
}

// needsCompletionCmd reports whether args can invoke, complete, list, or
// suggest Cobra's lazy `completion` builtin. Known top-level verbs and
// `--version` / `-v` skip constructing the five completion commands.
func needsCompletionCmd(root *cobra.Command, args []string) bool {
	if isRootVersionArgs(args) {
		return false
	}
	first, _ := firstNonFlag(args)
	if first == "" {
		return true
	}
	if first == "completion" || strings.HasPrefix(first, "__complete") || first == "help" || first == "man" {
		return true
	}
	return findChild(root, first) == nil
}

// execCommand hands args to Cobra via fang, which renders styled help,
// errors, and version output. Shared by the normal-dispatch and
// headless-menu-route paths in Execute; the only difference between them is
// where fang writes output, which the caller sets via root.SetOut first.
func execCommand(ctx context.Context, root *cobra.Command, args []string, th theme.Theme) error {
	// `completion` is a lazy builtin, so classifyUsageErrors (newRoot) never saw it.
	// Register it only when this invocation can reach completion, root help, or
	// top-level unknown-command suggestions; otherwise keep Cobra's ExecuteC from
	// allocating the five completion commands too.
	prevDisableCompletion := root.CompletionOptions.DisableDefaultCmd
	if needsCompletionCmd(root, args) {
		root.CompletionOptions.DisableDefaultCmd = false
		root.InitDefaultCompletionCmd()
		if c, _, err := root.Find([]string{"completion"}); err == nil && c != nil && c != root {
			classifyUsageErrors(c)
		}
	} else {
		root.CompletionOptions.DisableDefaultCmd = true
	}
	defer func() { root.CompletionOptions.DisableDefaultCmd = prevDisableCompletion }()
	// Before cobra: it prints help for an unknown command under --help, and for a
	// group with no Run, and exits 0 either way (forgectl#1080, #1090).
	if err := unknownSubcommand(root, args); err != nil {
		return renderCommandError(ctx, root, th, err)
	}
	if err := unknownCommandJSON(root, args); err != nil {
		return renderCommandError(ctx, root, th, err)
	}
	withCancelHandling(root)
	root.SetArgs(args)
	trimHelpFrames(root)
	run := func() error {
		return fangExecute(ctx, root, th, fangOptions(meta.Version, meta.Commit, th)...)
	}
	// The root's own page (bare forgectl, --help, help, --version) comes from fang
	// directly, so trim that stream for the whole run. The lazy builtins other
	// than help also resolve to the root before Execute registers them, but they
	// print data (a completion script, a man page, __complete candidates), so
	// they keep the original stream. Everything else that resolves to the root
	// only shows help.
	if target, _, _ := root.Find(args); target == root && rootRunShowsHelp(args) {
		var err error
		withTrimmedOut(root, func() {
			if showsRootPage(args) {
				withRootHelpLayout(root, func() {
					withWrappedRows(root, func() { err = run() })
				})
				return
			}
			err = run()
		})
		return err
	}
	return run()
}

// showsRootPage reports whether an argv rootRunShowsHelp accepted renders
// root's own page, the one that lists root's children. `help <command>`
// renders that command's page, whose usage line must stay its full Use.
func showsRootPage(args []string) bool {
	first, i := firstNonFlag(args)
	if first != "help" {
		return true
	}
	next, _ := firstNonFlag(args[i+1:])
	return next == ""
}

// completionShells are the shell children cobra's lazy `completion` builtin
// registers; `completion <shell>` prints a script, which is data.
var completionShells = map[string]bool{"bash": true, "zsh": true, "fish": true, "powershell": true}

// rootRunShowsHelp reports whether an argv that resolves to the root renders
// only help or an error. The lazy builtins resolve to the root before Execute
// registers them: `help` renders a page; `completion` does too, unless it
// names a shell and no help flag, which prints a script; `man` and
// `__complete` print data.
func rootRunShowsHelp(args []string) bool {
	first, i := firstNonFlag(args)
	switch first {
	case "completion":
		rest := args[i+1:]
		flags := rest[:indexOr(rest, "--")]
		if slices.Contains(flags, "-h") || slices.Contains(flags, "--help") {
			return true
		}
		shell, _ := firstNonFlag(rest)
		return !completionShells[shell]
	case "help":
		return true
	default:
		return !builtinVerbs[first]
	}
}

// indexOr returns the index of the first x in s, or len(s) when absent.
func indexOr(s []string, x string) int {
	if i := slices.Index(s, x); i >= 0 {
		return i
	}
	return len(s)
}

// fangOptions builds the fang.Option set every dispatch runs under: the version
// seed for root.Version, and the terminal-safety boundary on the error sink.
// Extracted so TestVersion_VerbMatchesFlagThroughFang can call the exact same
// wiring instead of a parallel hand-rolled copy — an option added here is
// automatically exercised by that regression guard too.
func fangOptions(version, commit string, th theme.Theme) []fang.Option {
	return []fang.Option{
		fang.WithVersion(version),
		fang.WithCommit(commit),
		fang.WithErrorHandler(termsafeErrorHandler),
		// fang renders --help, --version and every error frame, so without
		// this the most-seen surface in the binary is the only one not drawing
		// from the palette.
		// fang v1.0.0 has no option to skip its terminal-background query
		// (mustColorscheme, theme.go:115-118, runs on any stdout TTY). Where
		// forgectl's policy refuses a probe, fangExecute keeps the query from
		// being sent (#546), and the answer is ignored here either way.
		fang.WithColorSchemeFunc(th.Fang(fangTrustsProbe())),
	}
}

// termsafeErrorHandler is the terminal-safety boundary for every error the
// cobra command tree returns — the one sink the rest of internal/cli cannot
// reach, because fang renders it after Execute hands the error back.
//
// fang.DefaultErrorHandler prints err.Error() with no filtering of its own, and
// plenty of forgectl errors carry text forgectl never composed: an
// *exec.CommandError concatenates a program's raw stderr, which echoes whatever
// name it was given, and that name can hold an ANSI escape or a bidi override. Sanitizing here rather than at each
// fmt.Errorf means a new command cannot reintroduce the hole by forgetting.
//
// safeRootArgs is the one structured exception: it sanitizes each untrusted
// field before composing Cobra's "Did you mean" block, so its private error
// type can retain forgectl-owned newlines. termsafe.Error preserves the unwrap
// chain for every other error, so errors.Is/errors.As disposition upstream is
// untouched; and SafeLine leaves ordinary ASCII byte-identical, so fang's own
// prefix match for usage errors ("unknown flag: …") still fires.
func termsafeErrorHandler(w io.Writer, styles fang.Styles, err error) {
	defer trimErrorFrame(w)()
	if structured, ok := err.(*structuredTerminalError); ok {
		renderStructuredTerminalError(w, styles, structured)
		return
	}
	// A --json verb has already written its verdict to stdout, or its one
	// failure object to stderr, by the time it returns this (forgectl#481,
	// #862; json_errors.go) — fang's error frame must render nothing on top
	// of it, or the agent-facing contract breaks.
	if _, ok := err.(*silentCodedError); ok {
		return
	}
	safe := termsafe.Error(err)
	if leadsWithLiteral(safe.Error()) {
		renderPathLeadingError(w, styles, safe)
		return
	}
	fang.DefaultErrorHandler(w, styles, safe)
}

// leadsWithLiteral reports whether msg's first word is a literal token that
// fang's ErrorText style would corrupt by title-casing it (its
// titleFirstWord transform) — a spelling a caller typed or compares against
// byte-for-byte (env_test.go's --json path field, this file's own
// path-preserving tests). Both error surfaces (termsafeErrorHandler and
// renderStructuredTerminalError) route such a message through
// UnsetTransform() instead of fang's default.
//
// It is deliberately broader than "is a path" (forgectl#858), and matches a
// first word that:
//   - opens with a double quote — a quoted literal, which is how
//     termsafe.QuotePath and QuoteText render a path (#847): `".sops.yaml"
//     not found` must not become `".Sops.yaml" not found`;
//   - contains "/" or starts with "." — a path or dotfile;
//   - starts with "-" — a flag token: title-casing "--limit must be at least
//     1" yields "--Limit", a flag that does not exist (forgectl#670);
//   - has an interior dot, after trimming a trailing ":", "," or ";" — a bare
//     file name ("secrets.yaml not found"), but equally any dotted word such
//     as a version ("v1.2") or "e.g.". Leaving those uncapitalized is neutral
//     or better, since title-casing a dotted token rarely produces a real
//     spelling. A word that only ends in a dot ("Failed.") is not matched.
func leadsWithLiteral(msg string) bool {
	first, _, _ := strings.Cut(msg, " ")
	if first == "" {
		return false
	}
	if strings.HasPrefix(first, `"`) {
		return true
	}
	first = strings.TrimRight(first, ":,;")
	if dot := strings.Index(first, "."); dot > 0 && dot < len(first)-1 {
		return true
	}
	return strings.Contains(first, "/") || strings.HasPrefix(first, ".") || strings.HasPrefix(first, "-")
}

// renderPathLeadingError mirrors fang.DefaultErrorHandler (help.go) except
// the message line renders through styles.ErrorText.UnsetTransform() —
// fang's own ErrorText.Render title-cases only the message's first word
// (titleFirstWord), so ".env not found" would otherwise arrive on screen as
// ".Env not found", a spelling that does not exist.
//
// This deliberately omits DefaultErrorHandler's trailing "Try --help for
// usage" block (its isUsageError check): today no message can satisfy both
// leadsWithLiteral and isUsageError, because isUsageError only matches one of
// five fixed cobra/pflag prefixes ("unknown flag:", "flag needs an
// argument:", …), none of which is a path. That's an invariant of the
// CURRENT set of prefixes and this hand-copy, not something the compiler
// enforces — a new cobra/pflag usage-error prefix, or a fang release that
// restructures DefaultErrorHandler, can silently make this diverge. If a
// path-leading message ever needs the usage hint too, add the same
// isUsageError-shaped check here rather than assuming it still can't happen.
func renderPathLeadingError(w io.Writer, styles fang.Styles, err error) {
	if f, ok := w.(cterm.File); ok {
		if !cterm.IsTerminal(f.Fd()) {
			_, _ = fmt.Fprintln(w, err.Error())
			return
		}
	}
	_, _ = fmt.Fprintln(w, styles.ErrorHeader.String())
	_, _ = fmt.Fprintln(w, styles.ErrorText.UnsetTransform().Render(err.Error()+"."))
	_, _ = fmt.Fprintln(w)
}

// renderStructuredTerminalError applies fang's normal error styles one safe
// field at a time. fang's ErrorText transform intentionally collapses all
// whitespace in a single Render call, so handing it the complete structured
// message would flatten the trusted newlines again even after fixing the
// sanitizer boundary.
func renderStructuredTerminalError(w io.Writer, styles fang.Styles, err *structuredTerminalError) {
	_, _ = fmt.Fprintln(w, styles.ErrorHeader.String())
	headline := styles.ErrorText
	if leadsWithLiteral(err.headline) {
		headline = headline.UnsetTransform()
	}
	_, _ = fmt.Fprintln(w, headline.Render(err.headline+"."))
	if len(err.suggestions) > 0 {
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintln(w, styles.ErrorText.Render("Did you mean this?"))
		for _, suggestion := range err.suggestions {
			_, _ = fmt.Fprintln(w, styles.ErrorText.UnsetTransform().Render("  "+suggestion))
		}
	}
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, styles.ErrorText.UnsetWidth().Render("Try --help for usage, or run forgectl with no arguments for the menu."))
	_, _ = fmt.Fprintln(w)
}

// silentCodedError marks an error whose message has already been written to
// stderr by the caller (env check --json's one-object contract, forgectl#481)
// — termsafeErrorHandler renders nothing for it, and ExitCode still resolves
// its code (exitcode.go) so main's os.Exit(cli.ExitCode(err)) is unaffected.
type silentCodedError struct {
	code int
}

func (e *silentCodedError) Error() string { return "" }
func (e *silentCodedError) ExitCode() int { return e.code }

// newSilentCodedError mirrors WithExitCode's shape for the render-nothing
// case.
func newSilentCodedError(code int) error {
	return &silentCodedError{code: code}
}

var runHubTUI hubRunner = tui.Run

// runAction opens the hub and runs what was chosen in it, after Bubble Tea has
// released the terminal.
func runAction(ctx context.Context, deps module.Deps, root *cobra.Command, opts tui.RunOptions) error {
	return runActionWith(ctx, opts, runHubTUI, func(argv []string) error {
		return runHubVerb(ctx, deps, root, argv, opts.Theme)
	})
}

// hubRunner opens the hub and returns the action chosen in it; tui.Run in
// production. It is a parameter so the handling of the chosen action can be
// tested without a terminal.
type hubRunner func(ctx context.Context, opts tui.RunOptions) (tui.Action, error)

// runActionWith is runAction with the hub and the hand-off of a chosen verb
// supplied by the caller.
func runActionWith(ctx context.Context, opts tui.RunOptions, run hubRunner, runVerb func(argv []string) error) error {
	act, err := run(ctx, opts)
	if err != nil {
		slog.Error("Failed to run TUI.", "error", err)
		return err
	}
	switch act.Kind {
	case tui.ActionNone:
		slog.Debug("TUI exited with no action.")
		return nil
	case tui.ActionRunVerb:
		return runVerb(act.Argv)
	case tui.ActionShowInvocation:
		fmt.Fprintln(os.Stderr, hubDollarLine(opts.Theme, act.Argv))
		return nil
	}
	return nil
}

// hubDollarLine renders a hub-selected invocation's echo line — the "$ "
// prefix is always present (the signal under NO_COLOR); the rest is muted
// when the theme is styled. It is the placeholder form ActionShowInvocation
// prints ("pr <ref>"): Use-line text this binary compiled in, joined plainly
// so a placeholder reads as a placeholder rather than as a quoted argument.
func hubDollarLine(th theme.Theme, argv []string) string {
	return th.Styles().Muted.Render(safeText("$ " + meta.AppName + " " + strings.Join(argv, " ")))
}

// hubRunLine is the echo line for an argv the hub is about to run. That argv
// can carry one operator-typed picker argument, so it renders through
// tui.DisplayArgv, which quotes that element and escapes anything
// terminal-unsafe — the line shows exactly the elements that run.
func hubRunLine(th theme.Theme, argv []string) string {
	return th.Styles().Muted.Render("$ " + meta.AppName + " " + tui.DisplayArgv(argv))
}

// runHubVerb re-enters the same argv dispatch pipeline a typed command
// takes: launchIntercept and the extension rungs both apply to a
// hub-selected `launch` exactly as they do to a typed one.
func runHubVerb(ctx context.Context, deps module.Deps, root *cobra.Command, argv []string, th theme.Theme) error {
	fmt.Fprintln(os.Stderr, hubRunLine(th, argv))
	if rest, ok := launchIntercept(argv); ok {
		if handled, err := runLaunch(deps, rest); handled {
			if err != nil {
				fmt.Fprintln(os.Stderr, meta.AppName+": "+safeText(err.Error()))
			}
			return err
		}
	}
	if handled, err := tryExtensionRungs(root, argv, currentExternalCommandRuntime()); handled {
		return err
	}
	return execDispatch(ctx, deps, root, argv, th)
}

// deferredVerb is the slot a command running under fang fills when it wants
// another command run after it returns: `status --tui` hands back the
// `pr <ref>` chosen in the cockpit this way. Running that command from inside
// the first one's RunE would nest a second fang.Execute in the first — the
// inner fang renders a failure and the outer renders it again, and root's
// persistent pre-run runs twice. execDispatch runs it after fang has returned
// instead, the way the hub's own actions run (runAction, outside fang).
type deferredVerb struct{ argv []string }

type deferredVerbKey struct{}

// deferVerb records argv in the context's deferred-verb slot. It reports
// false when the command is not running under execDispatch, and the caller
// then falls back to printing the invocation.
//
// ctx must be the root command's context, which cobra's ExecuteContext sets
// afresh on every dispatch. A subcommand's own context is set only while it
// is still nil, so a second dispatch of the same subcommand in one process
// would hand back the first dispatch's spent slot, and the verb would be
// dropped without a word (forgectl#1003).
func deferVerb(ctx context.Context, argv []string) bool {
	if ctx == nil {
		return false
	}
	slot, ok := ctx.Value(deferredVerbKey{}).(*deferredVerb)
	if !ok || slot == nil {
		return false
	}
	slot.argv = append([]string(nil), argv...)
	return true
}

// deferHubVerb is how a command running under fang hands on a verb the
// operator chose in its TUI: into the deferred-verb slot, so execDispatch runs
// it once this command's fang frame has returned and a failing verb is
// rendered once, by its own dispatch. Off that path it runs nothing and
// prints the invocation instead.
func deferHubVerb(cmd *cobra.Command, th theme.Theme, argv []string) error {
	if deferVerb(cmd.Root().Context(), argv) {
		return nil
	}
	_, _ = fmt.Fprintln(cmd.ErrOrStderr(), hubRunLine(th, argv))
	return nil
}

// execDispatch is execCommand plus the deferred-verb slot: when the command
// it ran succeeded and left an argv in the slot, that argv runs next, through
// runHubVerb, after fang has returned.
func execDispatch(ctx context.Context, deps module.Deps, root *cobra.Command, args []string, th theme.Theme) error {
	slot := &deferredVerb{}
	if err := execCommand(context.WithValue(ctx, deferredVerbKey{}, slot), root, args, th); err != nil {
		return err
	}
	if slot.argv == nil {
		return nil
	}
	// A dispatch whose context ended while the command ran never starts the
	// verb it deferred.
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintln(root.ErrOrStderr(), meta.AppName+": not running "+tui.DisplayArgv(slot.argv)+": "+safeText(err.Error()))
		return err
	}
	return runHubVerb(ctx, deps, root, slot.argv, th)
}

// builtinVerbs are commands Cobra/fang register lazily at Execute time, so they
// aren't in root.Commands() when we route. They must never fall into the menu
// or be shadowed by an external command.
var builtinVerbs = map[string]bool{
	"help": true, "completion": true, "man": true,
	"__complete": true, "__completeNoDesc": true,
}

// shouldLaunchTUI decides whether to open the hub instead of dispatching a
// verb: a bare invocation only (forgectl#479 — the hub-menu addendum to
// ADR-0005 narrows this to one arm). An unknown top-level verb and an unknown
// subverb of a known group (e.g. `projects frobnicate`) both now reach Cobra/fang
// directly: root's Args validator (safeRootArgs) and the group parents' own
// Args: cobra.NoArgs (projects/quarantine) turn those into cobra's own
// unknown-command error instead of falling through to a RunE that ignores
// its args — which is why the ordering in this PR's Commit 1 (those Args
// additions) has to land before this narrowing.
func shouldLaunchTUI(_ *cobra.Command, args []string) bool {
	first, _ := firstNonFlag(args)
	if first != "" {
		return false
	}
	// Flags only (--version/--help) → fang; truly empty → bare-invoke hub.
	return len(args) == 0
}

// menuRoute is Execute's routing decision for a parsed argv.
type menuRoute int

const (
	routeDispatch     menuRoute = iota // known verb — normal Cobra/fang dispatch
	routeTUI                           // menu-eligible and interactive — draw the menu
	routeHeadlessMenu                  // menu-eligible but non-interactive — Cobra/fang, no TUI
)

// decideRoute combines shouldLaunchTUI with the TTY gate, factored out as a
// plain function over a bool so the headless decision is a unit-testable
// seam rather than living inline with the real isatty call in Execute.
func decideRoute(root *cobra.Command, args []string, tty bool) menuRoute {
	if !shouldLaunchTUI(root, args) {
		return routeDispatch
	}
	if tty {
		return routeTUI
	}
	return routeHeadlessMenu
}

// launchIntercept returns the args following a leading `launch`/`cl` command
// token — allowing only inert global flags (--no-icons) before it — or ok=false
// when this invocation isn't a launcher passthrough. A root flag such as
// --help/--version is NOT inert: encountering one disables the shortcut so fang
// can handle it, rather than skipping past it into the launcher.
//
// The "launch"/"cl" literals deliberately do NOT read launchModule — this
// intercept is host-owned dispatch-pipeline plumbing, not module surface
// (ADR-0005 §Future work). TestLaunchIntercept_MatchesLaunchModuleTokens pins
// the literals against the manifest so a GroupAliases change can't drift.
func launchIntercept(args []string) (rest []string, ok bool) {
	for i, a := range args {
		switch {
		case a == "launch" || a == "cl":
			return args[i+1:], true
		case a == "--no-icons" || strings.HasPrefix(a, "--no-icons="):
			continue
		default:
			return nil, false
		}
	}
	return nil, false
}

// firstNonFlag returns the first non-flag token and its index (or "", -1).
func firstNonFlag(args []string) (string, int) {
	for i, a := range args {
		if !isFlag(a) {
			return a, i
		}
	}
	return "", -1
}

// parentTakesArg reports whether cmd's own invocation accepts a positional
// argument, as declared by a placeholder (`<…>` or `[…]`) after the verb in its
// Use line — e.g. `pr <ref>` takes one, `projects` does not. This is what lets a
// runnable parent's positional reach Cobra instead of being menu-routed as an
// unknown subverb.
func parentTakesArg(cmd *cobra.Command) bool {
	_, rest, _ := strings.Cut(cmd.Use, " ")
	return strings.ContainsAny(rest, "<[")
}

// findChild resolves name against a command's subcommands by name or alias.
func findChild(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
		for _, a := range c.Aliases {
			if a == name {
				return c
			}
		}
	}
	return nil
}

// hasNoIcons detects the --no-icons flag in raw argv (the pre-Cobra TUI launch
// path can't read parsed flags yet). Matches both bare and --no-icons=<v> forms.
func hasNoIcons(args []string) bool {
	for _, a := range args {
		if a == "--no-icons" || strings.HasPrefix(a, "--no-icons=") {
			return true
		}
	}
	return false
}

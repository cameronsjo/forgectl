package pr

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// reviewSettingSources is the --setting-sources value the Claude reviewer
// runs with: empty, so Claude Code loads NO settings file — not the user's,
// not the project's `.claude/settings.json`, not `.claude/settings.local.json`
// — and the --settings document (reviewSettingsJSON) is the reviewer's whole
// configuration, below managed settings only.
//
// This is the structural half of forgectl#694. The workspace is the PR head,
// and a settings file there is PR-authored: array keys such as
// sandbox.filesystem.allowWrite or network.allowedDomains MERGE across every
// source the session loads, so --settings outranking a file decides booleans
// only; hooks in a loaded file run unsandboxed at session start; and `env`
// and `apiKeyHelper` are honored in -p mode. Quarantine renames a PR's
// `.claude/` aside before dispatch, but a name list is a denylist, and this
// removes the whole class instead. Measured on Claude Code 2.1.284: with
// `--setting-sources ""`, a SessionStart hook in either `.claude/settings.json`
// or `.claude/settings.local.json` did not run; without it, both did.
//
// Excluding user settings is deliberate too. The operator's own sandbox
// arrays (excludedCommands, allowWrite) would otherwise merge in and widen
// this posture, and their hooks and plugins have no place in a clean room.
// Authentication does not live in settings files, so it is unaffected; an
// operator whose user settings carry an `apiKeyHelper` or an `env` block the
// reviewer needs will find those absent here.
const reviewSettingSources = ""

// sandboxSettings is the `sandbox` block of the Claude reviewer's settings:
// Claude Code's OS sandbox (Seatbelt on macOS, bubblewrap on Linux) around
// every Bash command the reviewer runs, and every child process of one.
//
// It exists because the allow-list cannot bound what an allowed command DOES
// (forgectl#694): a read-only git subcommand can take a flag that writes to
// an arbitrary path, and git later runs commands its configuration names. A
// deny rule matches command text and cannot close that; the sandbox is
// enforced by the OS on the running process. What it enforces is exactly
// this block and no more — write denies on the workspace and a linked
// worktree's shared git dir, read denies on the operator's credential stores
// (credentialPaths), and egress limited to the PR's gh hosts. Past those
// read denies it does not narrow reads: a sandboxed command can read anything
// else the operator can, and what it reads reaches the model provider as tool
// output.
//
// Every field is emitted explicitly, false included: the posture must not
// depend on a default Claude Code may change.
//
//   - FailIfUnavailable: without it Claude Code prints a warning and runs
//     commands UNSANDBOXED when the sandbox cannot start. The review runs in
//     a detached terminal where nobody reads that warning.
//   - AllowUnsandboxedCommands false: ignore the model's
//     `dangerouslyDisableSandbox` retry, which is exactly what an injected
//     reviewer would ask for.
//   - AutoAllowBashIfSandboxed false: keep the allow-list the gate. Auto-allow
//     approves any command that runs sandboxed, and before Claude Code
//     v2.1.212 it did so in plan mode too, which would have admitted every
//     command the allow-list refuses (`rg --pre`, for one).
//   - The boolean weakening switches (EnableWeakerNestedSandbox,
//     EnableWeakerNetworkIsolation, AllowAppleEvents, and network
//     AllowLocalBinding and AllowAllUnixSockets) are written false. That is
//     not every widening key: the array ones (allowUnixSockets,
//     allowMachLookup, allowWrite, excludedCommands) are simply not emitted,
//     and with no settings file loaded nothing else supplies them — only
//     managed settings could.
//   - No excludedCommands: an excluded command runs outside the sandbox.
type sandboxSettings struct {
	Enabled                      bool              `json:"enabled"`
	FailIfUnavailable            bool              `json:"failIfUnavailable"`
	AllowUnsandboxedCommands     bool              `json:"allowUnsandboxedCommands"`
	AutoAllowBashIfSandboxed     bool              `json:"autoAllowBashIfSandboxed"`
	EnableWeakerNestedSandbox    bool              `json:"enableWeakerNestedSandbox"`
	EnableWeakerNetworkIsolation bool              `json:"enableWeakerNetworkIsolation"`
	AllowAppleEvents             bool              `json:"allowAppleEvents"`
	Filesystem                   sandboxFilesystem `json:"filesystem"`
	Network                      sandboxNetwork    `json:"network"`
}

// sandboxFilesystem narrows the sandbox's default write set, which is the
// working directory (the workspace), Claude Code's temp directory, and every
// --add-dir root. DenyWrite takes the workspace back out, and the
// claude-<uid> dirs the operator's other sessions share
// (sharedClaudeTmpDirs, forgectl#907). The temp directory the reviewer is
// meant to get is the claude-<uid> dir inside the review's own private one
// (createReviewTmpDir), whose root is not writable; the denies hold even
// where Claude Code falls back to the shared dir instead.
//
// DenyRead takes the credential stores out of the default read set, which is
// the whole host. Paths are `~/`-rooted, which the sandbox resolves against
// the home directory (measured on Claude Code 2.1.296 on Linux: `~/x`, `/x`
// and `//x` spellings of the same directory each made a sandboxed read of a
// file in it fail). A listed path that does not exist is accepted. What a
// symlink in a store leads to is listed as well, by its absolute real path
// (credentialLinkTargets).
//
// Claude Code's built-in protected paths already refuse `.git/config` and
// `.git/hooks`, but not the rest of the git directory, and git follows
// pointers in it (`commondir`, for one) to configuration elsewhere. Writes
// to the whole workspace are denied instead: a reviewer has nothing to
// write there. What stays writable is the findings dir that `pr local` adds
// with --add-dir, outside the workspace, and the claude-<uid> dir inside the
// review's private temp dir.
type sandboxFilesystem struct {
	DenyWrite []string `json:"denyWrite"`
	DenyRead  []string `json:"denyRead"`
}

// sandboxNetwork is the reviewer's egress. AllowedDomains names the hosts the
// allow-listed gh reads reach, and nothing else; a local review gets none.
// StrictAllowlist refuses any other host instead of prompting; Claude Code
// honors it only from user, managed, and --settings, which is where this
// block lives. The two boolean socket and binding switches are written false.
//
// Every key here must carry the TYPE Claude Code's schema gives it. One
// wrong-typed value makes Claude Code drop the whole --settings document
// without a word in -p mode — permissions, sandbox, and disableAllHooks
// together — and the reviewer then runs unconfined. That happened once:
// allowMachLookup is an array of macOS service names, not a boolean, and
// `false` voided the document. It is left out (absent means no extra
// lookups). TestReviewSettingsJSON_ValidatesAgainstTheSettingsSchema checks
// every emitted key against the vendored schema, and
// TestReviewSettingsJSON_ClaudeDoctorAcceptsIt against the installed claude;
// at every dispatch, claudeAcceptsReviewSettings refuses a document the
// operator's installed claude rejects.
type sandboxNetwork struct {
	AllowedDomains      []string `json:"allowedDomains"`
	StrictAllowlist     bool     `json:"strictAllowlist"`
	AllowLocalBinding   bool     `json:"allowLocalBinding"`
	AllowAllUnixSockets bool     `json:"allowAllUnixSockets"`
}

// reviewSandbox builds the sandbox block for a review of workspace, whose
// private temp dir is tmpDir ("" when none is known yet). ghHost is
// the PR's host for a remote review, or "" for a local one, which reaches no
// network at all.
func reviewSandbox(workspace, tmpDir, ghHost string) (sandboxSettings, error) {
	denyWrite, err := reviewDenyWrite(workspace, tmpDir)
	if err != nil {
		return sandboxSettings{}, err
	}
	reads := reviewCredentialPaths(ghHost)
	targets, err := credentialLinkTargets(reads)
	if err != nil {
		return sandboxSettings{}, err
	}
	shared, err := linkedWorktreeGitDir(workspace)
	if err != nil {
		return sandboxSettings{}, err
	}
	if err := refuseHeldPaths(targets, workspace, tmpDir, shared); err != nil {
		return sandboxSettings{}, err
	}
	domains := []string{}
	if ghHost != "" {
		domains = ghAPIDomains(ghHost)
	}
	return sandboxSettings{
		Enabled:                  true,
		FailIfUnavailable:        true,
		AllowUnsandboxedCommands: false,
		AutoAllowBashIfSandboxed: false,
		Filesystem:               sandboxFilesystem{DenyWrite: denyWrite, DenyRead: credentialDenyRead(append(reads, targets...))},
		Network:                  sandboxNetwork{AllowedDomains: domains, StrictAllowlist: true},
	}, nil
}

// reviewSettingsJSON renders the reviewer's whole configuration — perms, the
// sandbox block, and disableAllHooks — as the JSON document `claude
// --settings` takes. launchInline writes it to a file (writeReviewSettings). It is passed with --setting-sources reviewSettingSources, so nothing
// else is merged into it but managed settings; see reviewSettingSources.
//
// A value of the wrong type anywhere in it voids the whole document (see
// sandboxNetwork); the schema test is what stands between an edit here and
// an unconfined reviewer, and claudeAcceptsReviewSettings is what stands
// between an auto-updated claude and one.
func reviewSettingsJSON(workspace, tmpDir, ghHost string, perms permissions) (string, error) {
	sb, err := reviewSandbox(workspace, tmpDir, ghHost)
	if err != nil {
		return "", err
	}
	// termsafe:allow-raw-json a claude argv value, never command output
	data, err := json.Marshal(reviewSettings{Permissions: perms, Sandbox: sb, DisableAllHooks: true})
	if err != nil {
		return "", fmt.Errorf("marshal review settings: %w", err)
	}
	return string(data), nil
}

// ghAPIDomains are the hosts gh contacts to read a PR on host: the API host
// for github.com and GHE.com tenancies (api.HOST), and the host itself, which
// is where a GitHub Enterprise Server answers /api/v3.
func ghAPIDomains(host string) []string {
	if host == defaultGitHubHost || strings.HasSuffix(host, ".ghe.com") {
		return []string{host, "api." + host}
	}
	return []string{host}
}

// reviewDenyWrite returns the paths a reviewer must not write: the workspace;
// when the workspace is a linked worktree (`pr local` makes one), the
// repository's shared git directory; and the shared Claude Code temp dirs
// (sharedClaudeTmpDirs). Claude Code's sandbox opens that shared git
// directory for writes on its own so git works in a worktree, and it is the
// operator's real repository.
//
// Each path is listed as given and, where it differs, symlink-resolved: macOS
// temp paths live under /var, a symlink to /private/var, and a deny that
// names only one spelling must not depend on which one the sandbox compares.
// A path holding a glob character is refused rather than listed.
func reviewDenyWrite(workspace, tmpDir string) ([]string, error) {
	if workspace == "" || !filepath.IsAbs(workspace) {
		return nil, errors.New("refusing to build the review sandbox: the workspace path is not absolute")
	}
	paths := []string{filepath.Clean(workspace)}
	shared, err := linkedWorktreeGitDir(workspace)
	if err != nil {
		return nil, err
	}
	if shared != "" {
		paths = append(paths, shared)
	}
	sharedTmp, err := sharedClaudeTmpDirs(workspace, tmpDir)
	if err != nil {
		return nil, err
	}
	paths = append(paths, sharedTmp...)
	out := make([]string, 0, 2*len(paths))
	seen := make(map[string]bool, 2*len(paths))
	for _, p := range paths {
		for _, spelling := range []string{p, resolvedOrSelf(p)} {
			// On Linux the sandbox mounts concrete paths and SKIPS a write
			// entry holding a glob character, so such a deny would be
			// dropped without a word. Refuse instead.
			if strings.ContainsAny(spelling, "*?[") {
				return nil, fmt.Errorf("refusing to build the review sandbox: %q holds a glob character, which the sandbox would ignore as a write deny", spelling)
			}
			if !seen[spelling] {
				seen[spelling] = true
				out = append(out, spelling)
			}
		}
	}
	return out, nil
}

// reviewUID is the uid Claude Code names its shared temp dir after
// (claude-<uid>), a seam for tests. It is -1 off Unix.
var reviewUID = os.Getuid

// sharedClaudeTmpDirs are the claude-<uid> temp dirs the operator's other
// Claude Code sessions share, which the reviewer must not write (forgectl#907):
// the one beside the workspace (reviewWorkspaceRoot puts the workspace
// beside the shared dir when TMPDIR was inside it), the one under forgectl's
// own TMPDIR, the one under /tmp, and on macOS the /private/tmp spelling
// Seatbelt compares. The review's own claude-<uid> dir sits inside its private
// temp dir (createReviewTmpDir), whose name none of these covers.
//
// On macOS (Claude Code 2.1.289) the reviewer's Bash saw
// TMPDIR=/tmp/claude-501 and wrote there. The private dir sat under the long
// /var/folders temp dir, past claudeTmpDirMax, and the 2.1.289 bundle falls
// back to a literal /tmp/claude-<uid> past it; that this was the cause is
// unconfirmed until a live macOS re-check (see claudeTmpDirMax).
// createReviewTmpDir keeps the private dir short enough either way, and these
// denies make a write to a shared dir fail whatever the cause (the reviewer's
// commands then fail rather than write there): measured on Linux (2.1.299)
// with CLAUDE_CODE_TMPDIR unset and the dir granted by --add-dir, the write
// failed read-only, and with the pin in place the private claude-<uid> dir
// stayed writable. A listed dir that does not exist is accepted.
//
// A workspace inside one of these refuses the review: denying that dir would
// deny the review's settings dir beside the workspace, and leaving it out
// would let the reviewer write the shared one. reviewWorkspaceRoot keeps
// workspaces out of them, so this is a backstop. Containment is judged
// against each dir as spelled, not resolved: a symlink someone else put at
// /tmp/claude-<uid>, pointing at /tmp, must not make every workspace look
// inside it.
func sharedClaudeTmpDirs(workspace, tmpDir string) ([]string, error) {
	uid := reviewUID()
	if uid < 0 {
		return nil, nil
	}
	name := "claude-" + strconv.Itoa(uid)
	bases := []string{filepath.Dir(filepath.Clean(workspace)), os.TempDir(), "/tmp"}
	if sandboxGOOS == "darwin" {
		bases = append(bases, "/private/tmp")
	}
	ws := []string{filepath.Clean(workspace), resolvedViaParent(workspace)}
	// What a link at a shared dir's path must not hold: the workspace (with
	// its settings dir beside it) and the review's private temp dir. Denying
	// either would break every command the reviewer runs, silently.
	type held struct{ what, path string }
	var holds []held
	for _, w := range ws {
		holds = append(holds, held{"the workspace", w})
	}
	if tmpDir != "" {
		holds = append(holds, held{"the review's private temp dir", filepath.Clean(tmpDir)}, held{"the review's private temp dir", resolvedViaParent(tmpDir)})
	}
	var out []string
	for _, base := range bases {
		dir := filepath.Join(base, name)
		if slices.ContainsFunc(ws, func(w string) bool { return pathWithin(w, dir) }) {
			return nil, fmt.Errorf("refusing to build the review sandbox: the workspace %q is inside Claude Code's shared temp dir %q, "+
				"which the reviewer must not write; set TMPDIR to a directory outside it", workspace, dir)
		}
		// reviewDenyWrite also lists each dir's resolved spelling. A
		// claude-<uid> that is a link to a dir holding the workspace or the
		// private temp dir (a link to /tmp, say) would deny the review's own
		// dirs and break every command, so say why instead.
		if r := resolvedOrSelf(dir); r != dir {
			for _, h := range holds {
				if pathWithin(h.path, r) {
					return nil, fmt.Errorf("refusing to build the review sandbox: Claude Code's shared temp dir %q is a link to %q, "+
						"which holds %s %q; remove the link, or set TMPDIR to a directory outside it", dir, r, h.what, h.path)
				}
			}
		}
		if !slices.Contains(out, dir) {
			out = append(out, dir)
		}
	}
	return out, nil
}

// resolvedViaParent is p symlink-resolved, through its parent when p itself
// does not exist yet: on macOS /var/folders is /private/var/folders, and a
// link's target is always resolved, so containment must compare resolved
// spellings on both sides.
func resolvedViaParent(p string) string {
	clean := filepath.Clean(p)
	if r := resolvedOrSelf(clean); r != clean {
		return r
	}
	return filepath.Join(resolvedOrSelf(filepath.Dir(clean)), filepath.Base(clean))
}

// pathWithin reports whether p is dir or below it.
func pathWithin(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolvedOrSelf is filepath.EvalSymlinks, falling back to p when p cannot
// be resolved: the unresolved spelling is always listed as well, so a failed
// resolution drops nothing.
func resolvedOrSelf(p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return p
	}
	return r
}

// linkedWorktreeGitDir returns the shared (common) git directory of a linked
// worktree at workspace, or "" when workspace/.git is a directory (a clone)
// or absent. A worktree's `.git` is a file, `gitdir: <admin dir>`, and the
// admin dir's `commondir` names the shared directory relative to itself.
//
// It reads files forgectl's own `git worktree add` wrote, before the review
// agent has run: git refuses to check a `.git` path out of a commit, so the
// PR head cannot supply them. A `.git` file it cannot parse is an error
// rather than a skipped deny.
func linkedWorktreeGitDir(workspace string) (string, error) {
	dotGit := filepath.Join(workspace, ".git")
	info, err := os.Lstat(dotGit)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("inspect the workspace's .git: %w", err)
	}
	if info.IsDir() {
		return "", nil
	}
	data, err := os.ReadFile(filepath.Clean(dotGit))
	if err != nil {
		return "", fmt.Errorf("read the workspace's .git file: %w", err)
	}
	admin, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	admin = strings.TrimSpace(admin)
	if !ok || admin == "" {
		return "", errors.New("the workspace's .git file does not name a git directory")
	}
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(workspace, admin)
	}
	admin = filepath.Clean(admin)
	common, err := os.ReadFile(filepath.Clean(filepath.Join(admin, "commondir")))
	if errors.Is(err, os.ErrNotExist) {
		return admin, nil
	}
	if err != nil {
		return "", fmt.Errorf("read the worktree's commondir: %w", err)
	}
	dir := strings.TrimSpace(string(common))
	if dir == "" {
		return admin, nil
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(admin, dir)
	}
	return filepath.Clean(dir), nil
}

// Seams for claudeSandboxSupported, so its platform table is testable on one
// machine. Production values only.
var (
	sandboxGOOS     = runtime.GOOS
	sandboxLookPath = osexec.LookPath
	sandboxStat     = os.Stat
)

// seatbeltPath is the Seatbelt front end Claude Code's macOS sandbox runs.
const seatbeltPath = "/usr/bin/sandbox-exec"

// claudeSandboxSupported reports whether Claude Code's sandbox can run here,
// by the same dependency table Claude Code's own check uses: Seatbelt on
// macOS, bubblewrap and socat on Linux, and nothing elsewhere.
//
// It is the clear-message half of fail-closed. failIfUnavailable in the
// sandbox block is the authoritative half, since this cannot see every
// reason bubblewrap might fail to start (an AppArmor user-namespace
// restriction, an unprivileged container). But when failIfUnavailable fires,
// claude exits inside a detached window, where the refusal is an empty pane.
// Refusing here puts the reason in front of the operator instead.
func claudeSandboxSupported() error {
	switch sandboxGOOS {
	case "darwin":
		if _, err := sandboxStat(seatbeltPath); err != nil {
			return fmt.Errorf("the Claude reviewer runs under Claude Code's sandbox, which needs %s: %w", seatbeltPath, err)
		}
		return nil
	case "linux":
		var missing []string
		for _, bin := range []string{"bwrap", "socat"} {
			if _, err := sandboxLookPath(bin); err != nil {
				missing = append(missing, bin)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("the Claude reviewer runs under Claude Code's sandbox, which needs %s on PATH "+
				"(install bubblewrap and socat; see https://code.claude.com/docs/en/sandboxing)", strings.Join(missing, " and "))
		}
		return nil
	default:
		return fmt.Errorf("the Claude reviewer runs under Claude Code's sandbox, which does not support %s", sandboxGOOS)
	}
}

// reviewGitEnv pins git configuration for every git process in a review
// window, the reviewer's and anything it starts. It is defence in depth under
// the sandbox, not a boundary, and it narrows rather than closes:
//
//   - GIT_CONFIG_NOSYSTEM drops the system-wide config file.
//   - GIT_CONFIG_COUNT/KEY/VALUE set configuration at command scope, which
//     outranks the repository's own .git/config. core.fsmonitor=false and
//     core.hooksPath=/dev/null turn off the two settings that make an
//     ordinary read (`git status`, `git diff`) run a configured command.
//
// Other configured commands remain (diff and filter drivers, gpg.program,
// among others). Enumerating them is the deny-by-text approach forgectl#694
// rejects; the sandbox narrows what they can do. GIT_CONFIG_GLOBAL is left
// alone: it is the operator's own global config, not PR-supplied.
//
// The variables that point git at another repository or carry a parent git's
// `-c` options (GIT_DIR, GIT_CONFIG_PARAMETERS and the rest) are not pinned
// here. The herdr-core host removes them from the environment these go on top
// of (reviewEnvironment in internal/cli).
var reviewGitEnv = []string{
	"GIT_CONFIG_NOSYSTEM=1",
	"GIT_CONFIG_COUNT=2",
	"GIT_CONFIG_KEY_0=core.fsmonitor",
	"GIT_CONFIG_VALUE_0=false",
	"GIT_CONFIG_KEY_1=core.hooksPath",
	"GIT_CONFIG_VALUE_1=/dev/null",
}

// reviewProviderEnv are the operator's variables that say how Claude Code
// reaches and signs in to its model, and whether it may send anything else. A
// launch drops CLAUDE_ variables because the user settings file brings the
// configured ones back, but the reviewer loads no settings file
// (reviewSettingSources), so for it they would be lost.
//
// A variable belongs here when a review can fail without it: it picks the
// provider, signs in, or makes requests pass a company's gateway or proxy.
// Names are from https://code.claude.com/docs/en/env-vars. One that names a
// file holding a credential, as CLAUDE_CODE_CLIENT_KEY does, is also in
// relocations, which denies reading the file.
var reviewProviderEnv = []string{
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_SKIP_BEDROCK_AUTH",
	"CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_SKIP_MANTLE_AUTH",
	"CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_SKIP_ANTHROPIC_AWS_AUTH",
	"CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_SKIP_VERTEX_AUTH",
	"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_SKIP_ANTHROPIC_GOOGLE_CLOUD_AUTH",
	"CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_SKIP_FOUNDRY_AUTH",
	"CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_AWS_CHAIN_RESOLVE_TIMEOUT_MS", "CLAUDE_CODE_GOOGLE_CREDENTIAL_HOSTS",
	"CLAUDE_CODE_CLIENT_CERT", "CLAUDE_CODE_CLIENT_KEY", "CLAUDE_CODE_CLIENT_KEY_PASSPHRASE",
	"CLAUDE_CODE_CERT_STORE", "CLAUDE_CODE_DISABLE_LOOPED_CROSS_CERT_DROP",
	"CLAUDE_CODE_PROXY_RESOLVES_HOSTS",
	"CLAUDE_CODE_GZIP_REQUEST_BODIES", "CLAUDE_CODE_DISABLE_RESPONSE_COMPRESSION",
	"CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS", "CLAUDE_CODE_DISABLE_STRUCTURED_OUTPUTS",
	"CLAUDE_CODE_DISABLE_THINKING", "CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK",
	"CLAUDE_STREAM_FIRST_BYTE_TIMEOUT_MS",
	"CLAUDE_CODE_DISABLE_BEDROCK_CONTENT_TYPE_GUARD", "CLAUDE_CODE_DISABLE_BEDROCK_CONTENT_TYPE_DEFAULT",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC",
}

// pinReviewGitEnv returns env with reviewGitEnv applied: any entry env carries
// for one of those variables is dropped, then the pins are appended. env is
// not modified.
func pinReviewGitEnv(env []string) []string {
	drop := make(map[string]bool, len(reviewGitEnv))
	for _, e := range reviewGitEnv {
		key, _, _ := strings.Cut(e, "=")
		drop[key] = true
	}
	out := make([]string, 0, len(env)+len(reviewGitEnv))
	for _, e := range env {
		key, _, _ := strings.Cut(e, "=")
		// Every indexed pair goes, not only the ones reviewGitEnv sets: a
		// stale GIT_CONFIG_KEY_5 is inert under COUNT=2 today, and should
		// not become live if the pin list grows.
		if drop[key] || strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			continue
		}
		out = append(out, e)
	}
	return append(out, reviewGitEnv...)
}

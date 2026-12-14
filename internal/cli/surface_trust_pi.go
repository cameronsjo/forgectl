package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// piTrustRequiringResources are the entries under a folder's .pi directory
// that make pi ask whether to trust the folder (pi 1.7.0,
// core/trust-manager.js TRUST_REQUIRING_PROJECT_CONFIG_RESOURCES). A folder
// with none of them, and no .agents/skills in it or a parent, is trusted
// without asking.
var piTrustRequiringResources = []string{
	"settings.json",
	"mcp.json",
	"extensions",
	"skills",
	"prompts",
	"themes",
	"SYSTEM.md",
	"APPEND_SYSTEM.md",
}

// piAgentDir is the directory pi keeps its account state in, trust.json and
// settings.json included: PI_CODING_AGENT_DIR (with a leading ~ expanded),
// else ~/.pi/agent. "" when neither is known, or when the variable names a
// relative path, which pi resolves against a working directory forgectl does
// not model.
func piAgentDir(envDir, home string) string {
	if envDir != "" {
		switch {
		case envDir == "~":
			envDir = home
		case strings.HasPrefix(envDir, "~/"):
			if home == "" {
				return ""
			}
			envDir = filepath.Join(home, envDir[2:])
		}
		if !filepath.IsAbs(envDir) {
			return ""
		}
		return filepath.Clean(envDir)
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".pi", "agent")
}

// piHasTrustRequiringResources mirrors pi's hasTrustRequiringProjectResources:
// a trust-requiring entry under dir/.pi, or a .agents/skills folder in
// skillsFrom or any parent of it other than the home directory's own.
// skillsFrom is "" for dir itself; a worker passes its worktree root
// (<repo>/.claude/worktrees), since pi walks up from the worktree and so
// passes .claude/worktrees and .claude before it reaches the repository
// root. home is "" when it is unknown.
func piHasTrustRequiringResources(dir, skillsFrom, home string) bool {
	return piHasTrustRequiringResourcesIn(dir, skillsFrom, home, pathExists)
}

// piHasTrustRequiringResourcesIn is piHasTrustRequiringResources with exists
// standing in for the file system's stat, so a test can keep the walk up
// through dir's real ancestors from depending on the host.
func piHasTrustRequiringResourcesIn(dir, skillsFrom, home string, exists func(string) bool) bool {
	physical := physicalPath(dir)
	for _, entry := range piTrustRequiringResources {
		if exists(filepath.Join(physical, ".pi", entry)) {
			return true
		}
	}
	if skillsFrom == "" {
		skillsFrom = dir
	}
	userSkills := ""
	if home != "" {
		userSkills = filepath.Join(physicalPath(home), ".agents", "skills")
	}
	for d := physicalPath(skillsFrom); ; d = filepath.Dir(d) {
		skills := filepath.Join(d, ".agents", "skills")
		if skills != userSkills && exists(skills) {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

// piDefaultProjectTrust is the account's defaultProjectTrust setting from
// <agent dir>/settings.json: "always" or "never" settle trust without a
// dialog, and anything else (the "ask" default, a missing or unreadable file)
// reads as "ask", as it does for pi.
func piDefaultProjectTrust(agentDir string) string {
	data, err := os.ReadFile(filepath.Join(agentDir, "settings.json")) //nolint:gosec // G304: the harness account's own settings, read only
	if err != nil {
		return "ask"
	}
	var doc struct {
		DefaultProjectTrust string `json:"defaultProjectTrust"`
	}
	if json.Unmarshal(stripBOM(data), &doc) != nil {
		return "ask"
	}
	if doc.DefaultProjectTrust == "always" || doc.DefaultProjectTrust == "never" {
		return doc.DefaultProjectTrust
	}
	return "ask"
}

// piFolderTrust reports whether pi would open dir without its folder-trust
// dialog, for the account whose state lives in agentDir. pi 1.7.0
// (core/project-trust.js resolveProjectTrusted) asks only when all of these
// hold: the folder has trust-requiring project resources, the account's
// defaultProjectTrust is "ask", and trust.json holds no decision for the
// folder or any parent of it. Like codex, any saved decision counts, false
// included: pi then loads no project resources and does not ask again.
//
// pi compares the folder's physical path against each trust.json key and
// walks up through its parents, so the spelling given counts only through
// its physical path. An unreadable or malformed trust.json reads as unknown
// (pi itself fails on it), and so does an unknown agent dir.
//
// extraResources says the folder pi will run in has trust-requiring resources
// that dir's own working tree may lack (a worker's worktree, checked out from
// another commit); see piRefsHaveResources. skillsFrom is where the
// .agents/skills walk starts; see piHasTrustRequiringResources.
func piFolderTrust(agentDir, home, dir, skillsFrom string, extraResources bool) claudeTrustState {
	if !extraResources && !piHasTrustRequiringResources(dir, skillsFrom, home) {
		return trustTrusted
	}
	if agentDir == "" {
		return trustUnknown
	}
	if piDefaultProjectTrust(agentDir) != "ask" {
		return trustTrusted
	}
	data, err := os.ReadFile(filepath.Join(agentDir, "trust.json")) //nolint:gosec // G304: the harness account's own trust store, read only
	if os.IsNotExist(err) {
		return trustUntrusted
	}
	if err != nil {
		return trustUnknown
	}
	var store map[string]*bool
	if json.Unmarshal(stripBOM(data), &store) != nil || store == nil {
		// pi refuses a store that is not a JSON object, the literal null included.
		return trustUnknown
	}
	if piTrustDecisionCovers(store, physicalPath(dir), runtime.GOOS) {
		return trustTrusted
	}
	return trustUntrusted
}

// piTrustDecisionCovers reports whether store holds a decision for dir (a
// physical path) or any parent of it, matching keys the way pi 1.7.0 does on
// goos. pi's findNearestTrustEntry compares each key with pathsEqual
// (utils/paths.js getPathComparisonKey): path.resolve on both sides, then, on
// Windows only, toLowerCase. So on Windows a key saved with forward slashes,
// a trailing separator or another drive-letter case names the same folder.
// A null value is no decision: pi skips it and keeps walking up, so a cleared
// folder under a trusted parent is trusted.
func piTrustDecisionCovers(store map[string]*bool, dir, goos string) bool {
	decided := make(map[string]bool, len(store))
	for key, v := range store {
		if v != nil {
			decided[piPathKey(goos, key)] = true
		}
	}
	for k := piPathKey(goos, dir); ; {
		if decided[k] {
			return true
		}
		parent, ok := piPathKeyParent(goos, k)
		if !ok {
			return false
		}
		k = parent
	}
}

// piPathKey is p in the form pi compares trust.json keys in on goos. On
// Windows that is win32 path.resolve's cleaning (either slash, no trailing
// separator, . and .. resolved) folded to lower case, written here with
// forward slashes; elsewhere it is the cleaned path, case kept. It does not
// depend on the OS forgectl runs on, so both forms can be tested anywhere. A
// relative key, which pi would resolve against its own working directory,
// stays relative and matches no absolute folder.
func piPathKey(goos, p string) string {
	if goos != "windows" {
		return path.Clean(p)
	}
	vol, rest := splitWindowsVolume(strings.ReplaceAll(p, `\`, "/"))
	if rest != "" {
		rest = path.Clean(rest)
	}
	// pi uses JavaScript's toLowerCase; strings.ToLower agrees with it on
	// every rune but the few with multi-rune lower-case forms (U+0130).
	return strings.ToLower(vol + rest)
}

// piPathKeyParent is the parent of k, a piPathKey for goos, and false at a
// root (or for a path that has no absolute root to walk up to).
func piPathKeyParent(goos, k string) (string, bool) {
	if goos != "windows" {
		parent := path.Dir(k)
		return parent, parent != k
	}
	vol, rest := splitWindowsVolume(k)
	if !strings.HasPrefix(rest, "/") || rest == "/" {
		return k, false
	}
	return vol + path.Dir(rest), true
}

// splitWindowsVolume splits s, a Windows path written with forward slashes,
// into its volume ("C:", or "//server/share" for a UNC path) and the rest.
func splitWindowsVolume(s string) (vol, rest string) {
	if len(s) >= 2 && s[1] == ':' && ('a' <= s[0] && s[0] <= 'z' || 'A' <= s[0] && s[0] <= 'Z') {
		return s[:2], s[2:]
	}
	if strings.HasPrefix(s, "//") {
		parts := strings.SplitN(s[2:], "/", 3)
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			rest = "/"
			if len(parts) == 3 {
				rest += parts[2]
			}
			return "//" + parts[0] + "/" + parts[1], rest
		}
	}
	return "", s
}

// checkPiFolderTrust refuses a pi launch into dir when pi would stop at its
// folder-trust dialog for the account in piDir (PI_CODING_AGENT_DIR as the
// session gets it, "" for the default ~/.pi/agent). envHome is the HOME the
// session gets (USERPROFILE on Windows; see sessionHomeEnv), which pi resolves
// ~ and its default agent dir against; "" falls back to forgectl's own home.
// Only a definite "untrusted" refuses.
//
// The fix it names is pi's /trust command, which saves a decision for the
// folder whether or not pi asked at start: a worker refused for resources only
// its branch tracks gets no start-up dialog at the repository root.
//
// skillsFrom and extraResources are as for piFolderTrust; a plain launch
// passes "" and false.
func checkPiFolderTrust(dir, skillsFrom, piDir, envHome string, extraResources bool) error {
	home := sessionHome(envHome)
	agentDir := piAgentDir(piDir, home)
	if piFolderTrust(agentDir, home, dir, skillsFrom, extraResources) != trustUntrusted {
		return nil
	}
	// The command runs in the operator's shell, whose HOME or exported
	// PI_CODING_AGENT_DIR may not be the session's, so it always names the
	// resolved agent dir: a bare `pi` there could trust another account.
	run := "PI_CODING_AGENT_DIR=" + quoteShellWord(agentDir) + " pi"
	return fmt.Errorf("%w: %s has project resources pi asks about and no trust decision, for it or a parent, in %s; trust it once by hand: cd %s && %s, type /trust and choose \"Trust\" (answer \"Trust\" if pi asks first), then /quit",
		errUntrustedFolder, termsafe.QuotePath(dir), termsafe.QuotePath(filepath.Join(agentDir, "trust.json")), quoteShellWord(dir), run)
}

// piTreeResources are the paths, relative to a repository root, that make a
// commit's tree hold trust-requiring pi resources.
func piTreeResources() []string {
	paths := make([]string, 0, len(piTrustRequiringResources)+1)
	for _, entry := range piTrustRequiringResources {
		paths = append(paths, ".pi/"+entry)
	}
	return append(paths, ".agents/skills")
}

// piRefsHaveResources reports whether the tree of any of refs, in the
// repository at top, tracks a trust-requiring pi resource. A worker's
// worktree is checked out from its branch or the default branch's head, not
// from top's working tree, so a resource only that commit tracks still makes
// pi ask in the worktree. A ref that does not resolve says nothing.
func piRefsHaveResources(ctx context.Context, run worker.GitRunner, top string, refs ...string) bool {
	for _, ref := range refs {
		args := append([]string{"-C", top, "ls-tree", "--name-only", ref, "--"}, piTreeResources()...)
		out, err := gitenv.Run(ctx, run, gitenv.Local, args...)
		if err == nil && strings.TrimSpace(out) != "" {
			return true
		}
	}
	return false
}

// piWorkerRefs are the commits a worker's worktree may be checked out from,
// as worker.AddWorktree picks them: its local branch, else origin's, else a
// new branch from the default branch's head (origin/HEAD stands in for the
// GitHub head, which may be newer) or HEAD. Listing them all can only add
// refusals, which trusting the root once settles.
func piWorkerRefs(branch string) []string {
	refs := make([]string, 0, 4)
	if branch != "" {
		refs = append(refs, "refs/heads/"+branch, "refs/remotes/origin/"+branch)
	}
	return append(refs, "refs/remotes/origin/HEAD", "HEAD")
}

// physicalPath is dir with symlinks resolved, or dir cleaned when it cannot
// be resolved, as pi's canonicalizePath does.
func physicalPath(dir string) string {
	if p, err := filepath.EvalSymlinks(dir); err == nil {
		return p
	}
	return filepath.Clean(dir)
}

func pathExists(path string) bool {
	_, err := os.Stat(path) //nolint:gosec // G703: a fixed entry under the launch folder, only stat'd
	return err == nil
}

func stripBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
}

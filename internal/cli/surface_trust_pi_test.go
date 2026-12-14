package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
)

func writePiFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hermeticResources is piHasTrustRequiringResources with every path outside
// base reading as absent, so the walk up through base's real ancestors does
// not see a .agents/skills the host happens to have above the temp dir.
func hermeticResources(base string) func(dir, skillsFrom, home string) bool {
	return func(dir, skillsFrom, home string) bool {
		return piHasTrustRequiringResourcesIn(dir, skillsFrom, home, func(p string) bool {
			rel, err := filepath.Rel(base, p)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return false
			}
			return pathExists(p)
		})
	}
}

// TestHermeticResources_IgnoresHostAncestors pins that the stand-in stat
// hides a .agents/skills above base, as one above TMPDIR on a host would be:
// the real walk sees it, the hermetic one does not.
func TestHermeticResources_IgnoresHostAncestors(t *testing.T) {
	outer, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outer, ".agents", "skills"), 0o750); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(outer, "base")
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	if !piHasTrustRequiringResources(repo, "", "") {
		t.Fatal("the real walk misses an ancestor's .agents/skills")
	}
	if hermeticResources(base)(repo, "", "") {
		t.Error("the hermetic walk sees a .agents/skills above its base")
	}
}

// piRepo makes a folder holding .pi/extensions, a resource pi asks about,
// and returns its physical path.
func piRepo(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "projects", "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".pi", "extensions"), 0o750); err != nil {
		t.Fatal(err)
	}
	return repo
}

// TestPiFolderTrust pins pi 1.7.0's reading (core/project-trust.js): a
// folder with no project resources is never asked about, a defaultProjectTrust
// of always or never settles it, and otherwise any saved decision for the
// folder or a parent counts, false included.
func TestPiFolderTrust(t *testing.T) {
	repo := piRepo(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	q := func(p string) string { return `"` + filepath.ToSlash(p) + `"` }
	cases := []struct {
		name, trust, settings, dir string
		want                       claudeTrustState
	}{
		{name: "trusted itself", trust: `{` + q(repo) + `:true}`, dir: repo, want: trustTrusted},
		{name: "trusted parent", trust: `{` + q(filepath.Dir(repo)) + `:true}`, dir: repo, want: trustTrusted},
		{name: "saved do-not-trust", trust: `{` + q(repo) + `:false}`, dir: repo, want: trustTrusted},
		{name: "through a symlink", trust: `{` + q(repo) + `:true}`, dir: link, want: trustTrusted},
		{name: "a null entry", trust: `{` + q(repo) + `:null}`, dir: repo, want: trustUntrusted},
		{name: "a null entry under a trusted parent", trust: `{` + q(repo) + `:null,` + q(filepath.Dir(repo)) + `:true}`, dir: repo, want: trustTrusted},
		{name: "a literal null store", trust: `null`, dir: repo, want: trustUnknown},
		{name: "another folder", trust: `{"/elsewhere":true}`, dir: repo, want: trustUntrusted},
		{name: "no trust store", dir: repo, want: trustUntrusted},
		{name: "always", settings: `{"defaultProjectTrust":"always"}`, dir: repo, want: trustTrusted},
		{name: "never", settings: `{"defaultProjectTrust":"never"}`, dir: repo, want: trustTrusted},
		{name: "ask", settings: `{"defaultProjectTrust":"ask"}`, dir: repo, want: trustUntrusted},
		{name: "unreadable settings read as ask", settings: `{`, dir: repo, want: trustUntrusted},
		{name: "a malformed trust store", trust: `[`, dir: repo, want: trustUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			agentDir := t.TempDir()
			if c.trust != "" {
				writePiFile(t, agentDir, "trust.json", c.trust)
			}
			if c.settings != "" {
				writePiFile(t, agentDir, "settings.json", c.settings)
			}
			if got := piFolderTrust(agentDir, "", c.dir, "", false); got != c.want {
				t.Errorf("trust = %v, want %v", got, c.want)
			}
		})
	}
	if got := piFolderTrust("", "", repo, "", false); got != trustUnknown {
		t.Errorf("no agent dir = %v, want unknown", got)
	}
}

// TestPiHasTrustRequiringResources mirrors pi's hasTrustRequiringProjectResources:
// any listed entry under .pi counts, .agents/skills counts in the folder or a
// parent, and the home directory's own .agents/skills does not.
func TestPiHasTrustRequiringResources(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	has := hermeticResources(base)
	home := filepath.Join(base, "home")
	repo := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".pi"), 0o750); err != nil {
		t.Fatal(err)
	}
	if has(repo, "", home) {
		t.Error("an empty .pi counts")
	}
	writePiFile(t, filepath.Join(repo, ".pi"), "sessions.json", "{}")
	if has(repo, "", home) {
		t.Error("an entry pi does not list counts")
	}
	if err := os.MkdirAll(filepath.Join(home, ".agents", "skills"), 0o750); err != nil {
		t.Fatal(err)
	}
	if has(repo, "", home) {
		t.Error("the home directory's own .agents/skills counts")
	}
	if !has(repo, "", "") {
		t.Error("with no home known, a parent's .agents/skills is missed")
	}
	for _, entry := range piTrustRequiringResources {
		dir := filepath.Join(base, "r-"+entry)
		writePiFile(t, filepath.Join(dir, ".pi"), entry, "")
		if !has(dir, "", home) {
			t.Errorf(".pi/%s does not count", entry)
		}
	}
}

// TestPiFolderTrust_NoResources: a folder holding nothing pi asks about is
// opened without the dialog, whatever the trust store says.
func TestPiFolderTrust_NoResources(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	agentDir := t.TempDir()
	writePiFile(t, agentDir, "trust.json", `{}`)
	// The real home, so the home directory's own .agents/skills is excluded
	// as pi excludes it, whatever this machine has there.
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	if got := piFolderTrust(agentDir, home, dir, "", false); got != trustTrusted {
		t.Errorf("trust = %v, want trusted", got)
	}
	if got := piFolderTrust(agentDir, home, dir, "", true); got != trustUntrusted {
		t.Errorf("with resources only the worktree's commit has: trust = %v, want untrusted", got)
	}
}

func TestPiAgentDir(t *testing.T) {
	// Temporary dirs are absolute on every platform; a bare /home/u is not on Windows.
	home := t.TempDir()
	srv := filepath.Join(t.TempDir(), "pi")
	cases := []struct{ env, home, want string }{
		{"", home, filepath.Join(home, ".pi", "agent")},
		{"", "", ""},
		{srv, home, srv},
		{"~", home, home},
		{"~/alt", home, filepath.Join(home, "alt")},
		{"~/alt", "", ""},
		{"relative", home, ""},
	}
	for _, c := range cases {
		if got := piAgentDir(c.env, c.home); got != c.want {
			t.Errorf("piAgentDir(%q, %q) = %q, want %q", c.env, c.home, got, c.want)
		}
	}
}

// TestCheckPiFolderTrust_Message names the one command that fixes it, with
// the account's agent dir when it is not the default.
func TestCheckPiFolderTrust_Message(t *testing.T) {
	repo := piRepo(t)
	agentDir := t.TempDir()
	err := checkPiFolderTrust(repo, "", agentDir, "", false)
	if !errors.Is(err, errUntrustedFolder) {
		t.Fatalf("err = %v, want errUntrustedFolder", err)
	}
	if want := "cd " + repo + " && PI_CODING_AGENT_DIR=" + agentDir + " pi"; !strings.Contains(err.Error(), want) {
		t.Errorf("message %q lacks %q", err, want)
	}
	if !strings.Contains(err.Error(), "/trust") {
		t.Errorf("message %q does not name /trust", err)
	}
	writePiFile(t, agentDir, "trust.json", `{"`+filepath.ToSlash(repo)+`":true}`)
	if err := checkPiFolderTrust(repo, "", agentDir, "", false); err != nil {
		t.Errorf("trusted: %v", err)
	}
}

// TestCheckPiFolderTrust_SessionHome: with no PI_CODING_AGENT_DIR, the agent
// dir is under the HOME the session gets, and the fix names it, since the
// operator's own pi would use another.
func TestCheckPiFolderTrust_SessionHome(t *testing.T) {
	repo := piRepo(t)
	sessionHome := t.TempDir()
	agentDir := filepath.Join(sessionHome, ".pi", "agent")
	err := checkPiFolderTrust(repo, "", "", sessionHome, false)
	if !errors.Is(err, errUntrustedFolder) {
		t.Fatalf("err = %v, want errUntrustedFolder", err)
	}
	if want := "PI_CODING_AGENT_DIR=" + agentDir + " pi"; !strings.Contains(err.Error(), want) {
		t.Errorf("message %q lacks %q", err, want)
	}
	writePiFile(t, agentDir, "trust.json", `{"`+filepath.ToSlash(repo)+`":true}`)
	if err := checkPiFolderTrust(repo, "", "", sessionHome, false); err != nil {
		t.Errorf("trusted under the session's HOME: %v", err)
	}
}

// TestCheckPiFolderTrust_DefaultAgentDirNamed: a session on the default
// agent dir still gets PI_CODING_AGENT_DIR=<agent dir> in the printed fix,
// so a PI_CODING_AGENT_DIR the operator's shell exports cannot point the
// bare pi at another account.
func TestCheckPiFolderTrust_DefaultAgentDirNamed(t *testing.T) {
	repo := piRepo(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	err := checkPiFolderTrust(repo, "", "", "", false)
	if !errors.Is(err, errUntrustedFolder) {
		t.Fatalf("err = %v, want errUntrustedFolder", err)
	}
	if want := "&& PI_CODING_AGENT_DIR=" + filepath.Join(home, ".pi", "agent") + " pi,"; !strings.Contains(err.Error(), want) {
		t.Errorf("message %q lacks %q", err, want)
	}
}

// TestPiHasTrustRequiringResources_SkillsFrom: the .agents/skills walk
// starts at skillsFrom, so a worker's .claude/worktrees and .claude count,
// and a plain launch's walk from the folder itself does not see them.
func TestPiHasTrustRequiringResources_SkillsFrom(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	has := hermeticResources(repo)
	from := filepath.Join(repo, ".claude", "worktrees")
	if has(repo, from, "") {
		t.Fatal("an empty repository has resources")
	}
	for _, under := range []string{from, filepath.Join(repo, ".claude")} {
		skills := filepath.Join(under, ".agents", "skills")
		if err := os.MkdirAll(skills, 0o750); err != nil {
			t.Fatal(err)
		}
		if !has(repo, from, "") {
			t.Errorf("%s is missed from the worktree root", skills)
		}
		if has(repo, "", "") {
			t.Errorf("%s counts for a walk from the root", skills)
		}
		if err := os.RemoveAll(filepath.Join(under, ".agents")); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCheckWorkerFolderTrust_Pi is forgectl#1585: a pi worker is checked
// against the PI_CODING_AGENT_DIR it runs with, as claude and codex workers
// are against their own accounts.
func TestCheckWorkerFolderTrust_Pi(t *testing.T) {
	top := piRepo(t)
	agentDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	bin := stubHarnessBinary(t)
	pi := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "pi", PiBinaryPath: bin}}
	claude := config.LaunchConfig{Defaults: config.LaunchDefaults{BinaryPath: bin, PiBinaryPath: bin}}
	// The claude account trusts top, so --harness pi is the only refusal.
	cfgDir := t.TempDir()
	writeClaudeConfig(t, cfgDir, `{"projects":{"`+filepath.ToSlash(top)+`":{"hasTrustDialogAccepted":true}}}`)
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	if err := checkWorkerFolderTrust(t.Context(), exec.OSRunner{}, pi, top, workerSpec{name: "w"}, nil, nil); !errors.Is(err, errUntrustedFolder) {
		t.Errorf("untrusted pi worker: err = %v, want errUntrustedFolder", err)
	}
	if err := checkWorkerFolderTrust(t.Context(), exec.OSRunner{}, claude, top, workerSpec{name: "w", harness: "pi"}, nil, nil); !errors.Is(err, errUntrustedFolder) {
		t.Errorf("--harness pi: err = %v, want errUntrustedFolder", err)
	}
	other := t.TempDir()
	writePiFile(t, other, "trust.json", `{"`+filepath.ToSlash(top)+`":true}`)
	if err := checkWorkerFolderTrust(t.Context(), exec.OSRunner{}, pi, top, workerSpec{name: "w"}, map[string]string{"PI_CODING_AGENT_DIR": other}, nil); err != nil {
		t.Errorf("an injected account that trusts top: %v", err)
	}
	writePiFile(t, agentDir, "trust.json", `{"`+filepath.ToSlash(top)+`":true}`)
	if err := checkWorkerFolderTrust(t.Context(), exec.OSRunner{}, pi, top, workerSpec{name: "w"}, nil, nil); err != nil {
		t.Errorf("trusted pi worker: %v", err)
	}
}

// pi 1.7.0 matches trust.json keys with pathsEqual (utils/paths.js): on
// Windows both sides go through path.win32.resolve and toLowerCase, so a
// key's slashes, trailing separator and letter case do not matter there. On
// every other OS the cleaned path is compared case-sensitively. These run on
// every OS: the matching takes the OS to mirror as an argument.
func TestPiTrustDecisionCovers_KeyForms(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name  string
		goos  string
		store map[string]*bool
		dir   string
		want  bool
	}{
		{"windows forward slashes, other case", "windows", map[string]*bool{"C:/Users/X/Repo": &yes}, `c:\users\x\repo`, true},
		{"windows trailing separator", "windows", map[string]*bool{`C:\Users\X\Repo\`: &yes}, `C:\Users\X\Repo`, true},
		{"windows parent in another form", "windows", map[string]*bool{"c:/USERS/x": &yes}, `C:\Users\X\Repo\sub`, true},
		{"windows dot-dot in key", "windows", map[string]*bool{`C:\Users\X\Other\..\Repo`: &yes}, `C:\Users\X\Repo`, true},
		{"windows saved distrust counts", "windows", map[string]*bool{"C:/Users/X/Repo": &no}, `C:\Users\X\Repo`, true},
		{"windows null is no decision", "windows", map[string]*bool{"C:/Users/X/Repo": nil}, `C:\Users\X\Repo`, false},
		{"windows other drive", "windows", map[string]*bool{"D:/Users/X/Repo": &yes}, `C:\Users\X\Repo`, false},
		{"windows sibling", "windows", map[string]*bool{"C:/Users/X/Rep": &yes}, `C:\Users\X\Repo`, false},
		{"windows drive root", "windows", map[string]*bool{"c:/": &yes}, `C:\Users\X\Repo`, true},
		{"windows UNC share", "windows", map[string]*bool{"//Server/Share/": &yes}, `\\server\share\repo`, true},
		{"windows UNC other share", "windows", map[string]*bool{`\\server\other`: &yes}, `\\server\share\repo`, false},
		{"windows relative key", "windows", map[string]*bool{"Users/X/Repo": &yes}, `C:\Users\X\Repo`, false},
		{"linux is case-sensitive", "linux", map[string]*bool{"/Users/X/Repo": &yes}, "/users/x/repo", false},
		{"linux backslash is a name byte", "linux", map[string]*bool{`/home/x\repo`: &yes}, "/home/x/repo", false},
		{"linux trailing slash", "linux", map[string]*bool{"/home/x/repo/": &yes}, "/home/x/repo", true},
		{"linux parent", "linux", map[string]*bool{"/home/x": &yes}, "/home/x/repo/sub", true},
		{"darwin is not folded", "darwin", map[string]*bool{"/Users/X/Repo": &yes}, "/Users/x/repo", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := piTrustDecisionCovers(tc.store, tc.dir, tc.goos); got != tc.want {
				t.Errorf("piTrustDecisionCovers(%v, %q, %q) = %v, want %v", tc.store, tc.dir, tc.goos, got, tc.want)
			}
		})
	}
}

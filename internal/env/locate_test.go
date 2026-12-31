package env

// Test plan for locate.go
//
// locate == ResolveTarget + Target.Clear (Classification: filesystem safety
// rail, real temp-dir fixtures)
//   [x] Happy: a file inside the repo resolves, Exists=true (incl. a
//       non-.env name like .env.prod — ResolveTarget has no opinion on
//       filename; Clear is what holds one)
//   [x] Happy: a not-yet-existing file inside the repo resolves,
//       Exists=false, when its parent directory is inside the repo
//   [x] Happy: a worktree's .git (a FILE, not a directory) is recognized
//   [x] Refused: no .git found walking up from cwd at all
//   [x] Refused: a plain ../ escape outside the repo root
//   [x] Refused: a symlinked FILE whose target resolves outside the repo
//   [x] Refused: a symlinked intermediate DIRECTORY whose target resolves
//       outside the repo (the not-yet-existing-file path)
//   [x] Refused: an existing target that resolves to a directory, not a
//       regular file
//   [x] Refused: an existing target that resolves to a FIFO, not a regular
//       file (locate_unix_test.go: syscall.Mkfifo is unix-only)
//   [x] Target.Rel is repo-relative, never the absolute resolved path
//   [x] A containment refusal names what the caller typed, not the resolved
//       path (which is by definition outside the repo)

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// locate composes the two production halves internal/cli's resolveEnvTarget
// composes: one ResolveTarget, then Target.Clear. It carries no copy of the
// refusal wording, so a test cannot keep passing while production's message
// drifts.
//
// It deliberately has no allowAnyFile parameter. An earlier version took one
// and bypassed Clear unconditionally, which made every test using it assert
// against a fixture rather than production: the real bypass is gated behind
// isTerminal() AND an operator confirmation, neither of which a helper can
// stand in for. The --any-file path is covered where it actually lives, in
// internal/cli's TestResolveAllowAnyFile_SymlinkBindsToResolvedPath and
// TestEnvSetCmd_ConfirmedPathIsWrittenPath.
func locate(fileFlag, cwd string) (Target, error) {
	target, err := ResolveTarget(fileFlag, cwd)
	if err != nil {
		return Target{}, err
	}
	if err := target.Clear(); err != nil {
		target.Close()
		return Target{}, err
	}
	return target, nil
}

// mustTarget resolves and clears fileFlag or fails the test — the fixture
// equivalent of what the CLI hands a Client method. Tests take this route
// rather than building a Target literal so a fixture cannot assert against a
// target production would have refused.
// A Target owns an open directory descriptor, so the fixture registers its
// close the same way production defers one. Without it a package-wide test run
// retains one descriptor per resolution until the binary exits, which is a
// leak a table test can multiply well past a default ulimit.
func mustTarget(t *testing.T, fileFlag, cwd string) Target {
	t.Helper()
	target, err := locate(fileFlag, cwd)
	if err != nil {
		t.Fatalf("locate(%q): %v", fileFlag, err)
	}
	t.Cleanup(target.Close)
	return target
}

// initGitRepo makes dir a real (enough) git repo for findRepoRoot's walk-up
// — it only ever needs a .git directory to exist, no real git binary
// required. Mirrors internal/clean/clean_test.go's identical helper.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o750); err != nil {
		t.Fatalf("MkdirAll .git: %v", err)
	}
}

// resolvedPath resolves symlinks in path — t.TempDir() on macOS returns a
// path under /var/folders/... that is itself a symlink to
// /private/var/folders/..., and resolution goes through EvalSymlinks, so an
// expected-path comparison must do the same. Mirrors
// internal/clean/clean_test.go's identical helper.
func resolvedPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", path, err)
	}
	return resolved
}

func TestLocate_InRepo_OK(t *testing.T) {
	root := t.TempDir()
	initGitRepo(t, root)
	envPath := filepath.Join(root, ".env.prod")
	if err := os.WriteFile(envPath, []byte("KEY=1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	target, err := locate(".env.prod", root)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if !target.Exists {
		t.Error("Exists = false, want true")
	}
	if want := filepath.Join(resolvedPath(t, root), ".env.prod"); target.path != want {
		t.Errorf("Path = %q, want %q", target.path, want)
	}
	if want := resolvedPath(t, root); target.root != want {
		t.Errorf("Root = %q, want %q", target.root, want)
	}
}

func TestLocate_NewFileInRepo_Allowed(t *testing.T) {
	root := t.TempDir()
	initGitRepo(t, root)

	target, err := locate(".env.new", root)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if target.Exists {
		t.Error("Exists = true, want false")
	}
	if want := filepath.Join(resolvedPath(t, root), ".env.new"); target.path != want {
		t.Errorf("Path = %q, want %q", target.path, want)
	}
}

func TestLocate_WorktreeGitFile_OK(t *testing.T) {
	root := t.TempDir()
	// A worktree's .git is a plain file (a "gitdir: …" pointer), not a
	// directory.
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /elsewhere/.git/worktrees/x\n"), 0o644); err != nil {
		t.Fatalf("WriteFile .git: %v", err)
	}

	target, err := locate(".env", root)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if target.Exists {
		t.Error("Exists = true, want false (file wasn't created)")
	}
}

func TestLocate_NotARepo_Refused(t *testing.T) {
	root := t.TempDir() // no .git anywhere up from here

	_, err := locate(".env", root)
	if err == nil {
		t.Fatal("locate outside any git repo returned nil error, want a refusal")
	}
}

func TestLocate_OutsideRepo_Refused(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o750); err != nil {
		t.Fatalf("MkdirAll repo: %v", err)
	}
	initGitRepo(t, repo)
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatalf("MkdirAll outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.env"), []byte("KEY=1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_, err := locate("../outside/secret.env", repo)
	if err == nil {
		t.Fatal("locate with a ../ escape returned nil error, want a refusal")
	}
	// The refusal must name what the caller typed. filepath.Base alone would
	// render this as "secret.env", which names nothing the operator can act
	// on and does not distinguish it from an in-repo file of the same name.
	if !strings.Contains(err.Error(), "outside/secret.env") {
		t.Errorf("error = %q, want it to name the argument as typed", err.Error())
	}
	// And it must NOT name the resolved path, which is by definition outside
	// the repository and carries a machine-specific prefix (forgectl#481).
	if strings.Contains(err.Error(), resolvedPath(t, outside)) {
		t.Errorf("error = %q, want it to omit the resolved absolute path", err.Error())
	}
}

func TestLocate_SymlinkedFileEscape_Refused(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.env")
	if err := os.WriteFile(victim, []byte("KEY=1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	link := filepath.Join(repo, ".env")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	_, err := locate(".env", repo)
	if err == nil {
		t.Fatal("locate through a symlinked file escaping the repo returned nil error, want a refusal")
	}
}

func TestLocate_ExistingDirectory_Refused(t *testing.T) {
	root := t.TempDir()
	initGitRepo(t, root)
	// A directory named ".env" — EvalSymlinks resolves it fine (it's not a
	// symlink issue), but it is not a regular file: os.Open/parseFile on a
	// directory errors oddly rather than reading it as .env content.
	if err := os.Mkdir(filepath.Join(root, ".env"), 0o750); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	_, err := locate(".env", root)
	if err == nil {
		t.Fatal("locate against a directory target returned nil error, want a refusal")
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("error = %q, want it to name the regular-file rule", err.Error())
	}
}

func TestTargetRel_IsRepoRelative(t *testing.T) {
	root := t.TempDir()
	initGitRepo(t, root)
	sub := filepath.Join(root, "svc", "api")
	// Ordinary source-tree modes, deliberately: a loose-permission .env is
	// exactly the input this rail has to accept and then tighten.
	if err := os.MkdirAll(sub, 0o750); err != nil { //nolint:gosec // G301: an ordinary source subdirectory
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".env"), []byte("KEY=1\n"), 0o644); err != nil { //nolint:gosec // G306: see above
		t.Fatalf("WriteFile: %v", err)
	}

	target, err := locate(filepath.Join("svc", "api", ".env"), root)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if want := filepath.Join("svc", "api", ".env"); target.Rel() != want {
		t.Errorf("Rel() = %q, want %q", target.Rel(), want)
	}
	if filepath.IsAbs(target.Rel()) {
		t.Errorf("Rel() = %q, want a relative path", target.Rel())
	}
}

func TestIsEnvFileName_Allowlist(t *testing.T) {
	cases := []struct {
		base string
		want bool
	}{
		{".env", true},
		{".env.local", true},
		{".env.prod", true},
		{".env.staging", true},
		{".env.example", true},
		{"prod.env", true},
		{"config", false},
		{".gitconfig", false},
		{"Makefile", false},
		// .envrc starts with ".env" but not ".env." (no separating dot
		// before "rc"), and doesn't end with ".env" either — it's a real
		// RCE sink (direnv executes it) and must NOT be on the allowlist.
		{".envrc", false},
		// Byte-exact, deliberately. APFS is case-insensitive, so ".ENV"
		// names the same file as ".env" — and this refusing means the
		// allowlist errs toward refusing a legitimate file, never toward
		// admitting a non-env one. Failing in that direction is the point.
		{".ENV", false},
	}
	for _, c := range cases {
		if got := IsEnvFileName(c.base); got != c.want {
			t.Errorf("IsEnvFileName(%q) = %v, want %v", c.base, got, c.want)
		}
	}
}

func TestLocate_EnvShapedNames_Accepted(t *testing.T) {
	names := []string{".env", ".env.local", ".env.prod", "prod.env"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			initGitRepo(t, root)
			if err := os.WriteFile(filepath.Join(root, name), []byte("KEY=1\n"), 0o644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			target, err := locate(name, root)
			if err != nil {
				t.Fatalf("locate(%q): %v", name, err)
			}
			if !target.Exists {
				t.Errorf("Exists = false, want true for %q", name)
			}
		})
	}
}

func TestLocate_NonEnvFile_Refused(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	const original = "[core]\n\trepositoryformatversion = 0\n"
	gitConfig := filepath.Join(repo, ".git", "config")
	if err := os.WriteFile(gitConfig, []byte(original), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_, err := locate(".git/config", repo)
	if err == nil {
		t.Fatal("locate against .git/config returned nil error, want a refusal (not an env file)")
	}
	if !strings.Contains(err.Error(), "not an env file") {
		t.Errorf("error = %q, want it to name the not-an-env-file rule", err.Error())
	}

	got, rerr := os.ReadFile(gitConfig)
	if rerr != nil {
		t.Fatalf("ReadFile: %v", rerr)
	}
	if string(got) != original {
		t.Errorf(".git/config content changed: %q, want unchanged %q", got, original)
	}
}

// TestResolveTarget_NonEnvFile_ResolvesButDoesNotClear pins the split between
// the two halves: ResolveTarget has no opinion on the filename and resolves a
// non-env target successfully, and Clear is the only thing that refuses it.
// That separation is what lets the CLI learn WHICH path it is about to bypass
// the allowlist for before asking a human about it.
//
// This replaces a test that drove the old locate helper with allowAnyFile=true.
// That helper's bypass was unconditional while production's is gated on a tty
// and a confirmation, so the test asserted the fixture's behaviour rather than
// the command's. The bypass itself is covered in internal/cli, against the real
// command tree.
func TestResolveTarget_NonEnvFile_ResolvesButDoesNotClear(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	repoConfig := filepath.Join(repo, ".git", "config")
	if err := os.WriteFile(repoConfig, []byte("[core]\n"), 0o644); err != nil { //nolint:gosec // G306: matches the mode git itself writes
		t.Fatalf("WriteFile: %v", err)
	}

	target, err := ResolveTarget(filepath.Join(".git", "config"), repo)
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	defer target.Close()
	if !target.Exists {
		t.Error("Exists = false, want true")
	}
	if want := filepath.Join(resolvedPath(t, repo), ".git", "config"); target.path != want {
		t.Errorf("Path = %q, want %q", target.path, want)
	}
	if err := target.Clear(); err == nil {
		t.Error("Clear() returned nil, want the not-an-env-file refusal")
	}
}

// TestTargetClear_UnresolvedTarget_Refused proves the unexported path fields
// do their job: the only Target another package can construct is one with no
// path, and every entry point refuses it rather than acting on an empty string.
func TestTargetClear_UnresolvedTarget_Refused(t *testing.T) {
	if err := (Target{Exists: true}).Clear(); err == nil {
		t.Error("Clear() on an unresolved Target returned nil, want a refusal")
	}
	if _, err := OpenTarget(Target{Exists: true}); err == nil {
		t.Error("OpenTarget on an unresolved Target returned nil, want a refusal")
	}
	client := NewClient(nil)
	if _, err := client.SetValue(Target{Exists: true}, "KEY", "value"); err == nil {
		t.Error("SetValue on an unresolved Target returned nil, want a refusal")
	}
}

func TestLocate_SymlinkedDirEscape_Refused(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	outside := t.TempDir()

	link := filepath.Join(repo, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	// escape/.env doesn't exist yet — the not-yet-existing-file path, whose
	// PARENT (escape, a symlink to outside) must still be re-checked for
	// containment rather than trusted just because it's "inside" repo
	// lexically.
	_, err := locate(filepath.Join("escape", ".env"), repo)
	if err == nil {
		t.Fatal("locate through a symlinked directory escaping the repo returned nil error, want a refusal")
	}
}

// TestResolveReadTarget_NoRepo_Resolves pins forgectl#1545: the read-only
// resolution needs no repository, and renders the argument as typed rather
// than the resolved absolute path (forgectl#481). Mutation that turns it red:
// have resolveTarget return findRepoRoot's error whatever contained says.
func TestResolveReadTarget_NoRepo_Resolves(t *testing.T) {
	dir := t.TempDir() // no .git anywhere up from here
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	target, err := ResolveReadTarget(".env", dir)
	if err != nil {
		t.Fatalf("ResolveReadTarget outside any repo = %v, want it to resolve", err)
	}
	defer target.Close()
	if err := target.Clear(); err != nil {
		t.Fatalf("Clear = %v, want a .env to pass the allowlist", err)
	}
	if !target.Exists {
		t.Error("Exists = false, want true")
	}
	if got := target.Rel(); got != ".env" {
		t.Errorf("Rel() = %q, want the argument as typed", got)
	}
	if got, want := target.Abs(), resolvedPath(t, filepath.Join(dir, ".env")); got != want {
		t.Errorf("Abs() = %q, want %q", got, want)
	}
}

// TestResolveReadTarget_OutsideRepo_Resolves pins the other half of
// forgectl#1545: from inside a repository, a file outside it resolves for a
// read and renders as typed, while the write resolution still refuses it.
func TestResolveReadTarget_OutsideRepo_Resolves(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	initGitRepo(t, repo)
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatalf("MkdirAll outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.env"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	target, err := ResolveReadTarget("../outside/secret.env", repo)
	if err != nil {
		t.Fatalf("ResolveReadTarget = %v, want it to resolve", err)
	}
	defer target.Close()
	if got := target.Rel(); got != "../outside/secret.env" {
		t.Errorf("Rel() = %q, want the argument as typed", got)
	}

	if _, err := locate("../outside/secret.env", repo); err == nil {
		t.Error("ResolveTarget accepted a file outside the repository, want the write rail to hold")
	}
}

// TestResolveReadTarget_InsideRepo_RepoRelative pins that a file inside the
// repository still renders repo-relative under the read resolution, not as
// the argument typed from a subdirectory.
func TestResolveReadTarget_InsideRepo_RepoRelative(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	target, err := ResolveReadTarget("../.env", sub)
	if err != nil {
		t.Fatalf("ResolveReadTarget = %v", err)
	}
	defer target.Close()
	if got := target.Rel(); got != ".env" {
		t.Errorf("Rel() = %q, want the repo-relative %q", got, ".env")
	}
}

// TestResolveReadTarget_Directory_Refused pins that the read resolution keeps
// the regular-file check: a directory named like an env file is refused.
func TestResolveReadTarget_Directory_Refused(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "x.env"), 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if target, err := ResolveReadTarget("x.env", dir); err == nil {
		target.Close()
		t.Fatal("ResolveReadTarget accepted a directory, want a refusal")
	}
}

// TestResolveReadTarget_SymlinkOutsideRepo_RefusalNamesResolved pins that a
// read-only target outside the repository names the file it resolves to, not
// only the typed name: a ".env" symlinked to notes.txt must be refused as
// notes.txt, or a human reading the refusal (or an --any-file prompt built
// from the same rendering) would never see the real file.
func TestResolveReadTarget_SymlinkOutsideRepo_RefusalNamesResolved(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Symlink("notes.txt", filepath.Join(dir, ".env")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	target, err := ResolveReadTarget(".env", dir)
	if err != nil {
		t.Fatalf("ResolveReadTarget = %v", err)
	}
	defer target.Close()
	err = target.Clear()
	if err == nil {
		t.Fatal("Clear accepted a .env symlinked to notes.txt, want the allowlist refusal")
	}
	if !strings.Contains(err.Error(), "notes.txt") || !strings.Contains(err.Error(), "resolves to") {
		t.Errorf("refusal = %q, want it to name the resolved notes.txt", err.Error())
	}
	if got, want := target.Quoted(), `".env" (resolves to "notes.txt")`; got != want {
		t.Errorf("Quoted() = %q, want %q (relative, never absolute: forgectl#481)", got, want)
	}
}

// TestResolveReadTarget_SymlinkToDirectory_RefusalNamesResolved pins that the
// not-a-regular-file refusal also names where an outside-repo read target
// resolves, as the allowlist refusal does (forgectl#1572): a ".env"
// symlinked to a directory must be refused naming that directory.
func TestResolveReadTarget_SymlinkToDirectory_RefusalNamesResolved(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub.env"), 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if err := os.Symlink("sub.env", filepath.Join(dir, ".env")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	target, err := ResolveReadTarget(".env", dir)
	if err == nil {
		target.Close()
		t.Fatal("ResolveReadTarget accepted a .env symlinked to a directory, want a refusal")
	}
	if !strings.Contains(err.Error(), "not a regular file") || !strings.Contains(err.Error(), `(resolves to "sub.env")`) {
		t.Errorf("refusal = %q, want the not-a-regular-file refusal naming the resolved sub.env", err.Error())
	}
}

// TestReadOnlyTarget_WriteAndValueReadRefused pins that a ResolveReadTarget
// target, which never passed the containment rail, cannot reach a write or a
// value read: every exported entry point refuses it, even for a file inside
// the repository.
func TestReadOnlyTarget_WriteAndValueReadRefused(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	target, err := ResolveReadTarget(".env", repo)
	if err != nil {
		t.Fatalf("ResolveReadTarget = %v", err)
	}
	defer target.Close()

	if err := WriteTarget(target, []byte("KEY=2\n")); err == nil {
		t.Error("WriteTarget accepted a read-only target")
	}
	if err := WriteTargetTracked(target, []byte("KEY=2\n"), nil); err == nil {
		t.Error("WriteTargetTracked accepted a read-only target")
	}
	if _, err := ReadTarget(target); err == nil {
		t.Error("ReadTarget accepted a read-only target")
	}
	if err := WithFileLock(target, func() error { return nil }); err == nil {
		t.Error("WithFileLock accepted a read-only target")
	}
	client := NewClient(nil)
	if _, err := client.SetValue(target, "KEY", "2"); err == nil {
		t.Error("SetValue accepted a read-only target")
	}
	if err := client.CopyValue(context.Background(), target, "KEY"); err == nil {
		t.Error("CopyValue accepted a read-only target")
	}
	if _, err := writeAtomic(target, []byte("KEY=2\n")); err == nil {
		t.Error("writeAtomic accepted a read-only target")
	}

	got, err := os.ReadFile(filepath.Join(repo, ".env")) //nolint:gosec // G304: a path this test built inside its own t.TempDir()
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "KEY=1\n" {
		t.Errorf(".env = %q, want it untouched", got)
	}

	// The name-only read still works.
	f, err := OpenTarget(target)
	if err != nil {
		t.Fatalf("OpenTarget = %v, want the name-only read to work", err)
	}
	_ = f.Close()
}

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	fexec "github.com/cameronsjo/forgectl/internal/exec"
)

// git runs a git command in dir with a fixed identity, failing the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.email=test@example.com",
		"-c", "user.name=Test",
		"-c", "commit.gpgsign=false",
		"-C", dir,
	}, args...)
	out, err := exec.CommandContext(context.Background(), "git", full...).CombinedOutput() //nolint:gosec // fixed git args in a test
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// initSyncRepo makes a work repo tracking a bare "origin", returns the work dir,
// the bare dir, and the path of a tracked defaults file inside the work repo.
func initSyncRepo(t *testing.T) (work, bare, source string) {
	t.Helper()
	root := t.TempDir()
	work = filepath.Join(root, "work")
	bare = filepath.Join(root, "remote.git")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-b", "main", "--bare", bare)
	git(t, work, "init", "-b", "main")
	// Persist a repo-local identity so forgectl's own `git commit` (which runs
	// without -c flags) has an author even where the test env has no global one.
	git(t, work, "config", "user.email", "test@example.com")
	git(t, work, "config", "user.name", "Test")
	git(t, work, "config", "commit.gpgsign", "false")
	git(t, work, "remote", "add", "origin", bare)

	source = filepath.Join(work, "forge", "launch-defaults.toml")
	if err := os.MkdirAll(filepath.Dir(source), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("# forgectl launch defaults\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "-A")
	git(t, work, "commit", "-m", "seed")
	git(t, work, "push", "-u", "origin", "main")
	return work, bare, source
}

func TestPushDefaultsSource_CommitsAndPushesOnlyTheFile(t *testing.T) {
	work, bare, source := initSyncRepo(t)

	// A second tracked file with an unrelated uncommitted change must NOT be
	// swept into forgectl's commit.
	other := filepath.Join(work, "other.txt")
	commitFile(t, work, "other.txt", "pushed work\n")
	git(t, work, "push")
	if err := os.WriteFile(other, []byte("local work, edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate the mirror having written a new default.
	if err := os.WriteFile(source, []byte("[launch.defaults]\neffort = \"high\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
	if oc.err != nil {
		t.Fatalf("sync failed: %v", oc.err)
	}
	if !oc.pushed || !oc.committed {
		t.Fatalf("expected committed+pushed, got %+v", oc)
	}

	// The bare remote's main advanced with forgectl's commit.
	if subj := git(t, bare, "log", "-1", "--format=%s", "main"); subj != "forgectl: sync launch defaults" {
		t.Errorf("remote tip subject = %q, want forgectl commit", subj)
	}
	// The unrelated edit stayed out of the commit (still modified in the tree).
	if st := git(t, work, "status", "--porcelain", "other.txt"); !strings.Contains(st, "other.txt") {
		t.Errorf("unrelated change should remain uncommitted, status: %q", st)
	}
}

// commitFile writes one file in work and commits only it.
func commitFile(t *testing.T, work, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "--", name)
	git(t, work, "commit", "-m", "change "+name, "--", name)
}

// writeDefault stands in for the mirror having written a new default.
func writeDefault(t *testing.T, source, effort string) {
	t.Helper()
	if err := os.WriteFile(source, []byte("[launch.defaults]\neffort = \""+effort+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestPushDefaultsSource_SendsOnlyItsBranch: config that makes a bare `git push`
// send more (other branches, tags) does not widen this one.
func TestPushDefaultsSource_SendsOnlyItsBranch(t *testing.T) {
	work, bare, source := initSyncRepo(t)
	git(t, work, "config", "push.default", "matching")
	git(t, work, "config", "push.followTags", "true")
	git(t, work, "push", "origin", "main:topic")
	git(t, work, "checkout", "-b", "topic")
	commitFile(t, work, "topic.txt", "private\n")
	git(t, work, "checkout", "main")
	git(t, work, "tag", "-a", "local-tag", "-m", "not for the remote")
	before := git(t, bare, "rev-parse", "topic")

	writeDefault(t, source, "high")
	if oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source); oc.err != nil || !oc.pushed {
		t.Fatalf("expected a push, got %+v", oc)
	}
	if got, want := git(t, bare, "rev-parse", "main"), git(t, work, "rev-parse", "main"); got != want {
		t.Errorf("remote main = %s, want %s", got, want)
	}
	if got := git(t, bare, "rev-parse", "topic"); got != before {
		t.Errorf("remote topic moved to %s", got)
	}
	if tags := git(t, bare, "tag", "--list"); tags != "" {
		t.Errorf("tags reached the remote: %q", tags)
	}
}

// TestPushDefaultsSource_HoldsBackOtherCommits: a push carries every unpushed
// commit, so one that changes any other file keeps the new default local.
func TestPushDefaultsSource_HoldsBackOtherCommits(t *testing.T) {
	tests := map[string]func(t *testing.T, work string){
		"another file": func(t *testing.T, work string) { commitFile(t, work, "other.txt", "x\n") },
		"a change undone later": func(t *testing.T, work string) {
			commitFile(t, work, "other.txt", "secret\n")
			git(t, work, "revert", "--no-edit", "HEAD")
		},
		"a rename onto the defaults file": func(t *testing.T, work string) {
			git(t, work, "rm", "-q", "forge/launch-defaults.toml")
			git(t, work, "commit", "-m", "drop the defaults file")
			git(t, work, "push")
			commitFile(t, work, "other.txt", "[launch.defaults]\n")
			git(t, work, "push")
			if err := os.MkdirAll(filepath.Join(work, "forge"), 0o750); err != nil {
				t.Fatal(err)
			}
			git(t, work, "mv", "other.txt", "forge/launch-defaults.toml")
			git(t, work, "commit", "-m", "rename")
		},
	}
	for name, seed := range tests {
		t.Run(name, func(t *testing.T) {
			work, bare, source := initSyncRepo(t)
			seed(t, work)
			before := git(t, bare, "rev-parse", "main")

			writeDefault(t, source, "high")
			oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
			if !oc.committed || oc.pushed || oc.err == nil || !strings.Contains(oc.err.Error(), "other.txt") {
				t.Fatalf("expected a commit held back for other.txt, got %+v", oc)
			}
			if got := git(t, bare, "rev-parse", "main"); got != before {
				t.Errorf("remote main moved to %s", got)
			}
			if st := git(t, work, "status", "--porcelain"); st != "" {
				t.Errorf("the default was not committed, status: %q", st)
			}
		})
	}
}

// TestPushDefaultsSource_MergedUpstreamIsNotOtherWork: merging the remote's own
// commits in leaves nothing of the operator's to hold back.
func TestPushDefaultsSource_MergedUpstreamIsNotOtherWork(t *testing.T) {
	work, bare, source := initSyncRepo(t)
	peer := filepath.Join(t.TempDir(), "peer")
	git(t, work, "clone", bare, peer)
	commitFile(t, peer, "peer.txt", "from the other machine\n")
	git(t, peer, "push")

	writeDefault(t, source, "low")
	if oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source); !oc.committed || oc.pushed || oc.err == nil {
		t.Fatalf("expected a rejected push, got %+v", oc)
	}
	git(t, work, "pull", "--no-rebase", "--no-edit")
	writeDefault(t, source, "high")
	if oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source); oc.err != nil || !oc.pushed {
		t.Fatalf("expected a push after merging the upstream, got %+v", oc)
	}
}

// TestPushDefaultsSource_NoUpstream: with nothing to compare against, the push
// is not attempted and a value that never left the machine is not called synced.
func TestPushDefaultsSource_NoUpstream(t *testing.T) {
	work, _, source := initSyncRepo(t)
	git(t, work, "checkout", "-b", "local-only")
	writeDefault(t, source, "high")
	for _, run := range []string{"new value", "same value again"} {
		oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
		if !oc.committed || oc.pushed || oc.noChange || oc.err == nil || !strings.Contains(oc.err.Error(), "no upstream") {
			t.Errorf("%s: expected committed, not pushed, no upstream; got %+v", run, oc)
		}
	}
}

// TestPushDefaultsSource_OtherWorkAloneIsNoop: unpushed work that has nothing to
// do with the defaults file is not a reason to fail when the value is synced.
func TestPushDefaultsSource_OtherWorkAloneIsNoop(t *testing.T) {
	work, _, source := initSyncRepo(t)
	commitFile(t, work, "other.txt", "x\n")
	if oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source); oc.err != nil || !oc.noChange {
		t.Errorf("expected noChange, got %+v", oc)
	}
}

func TestPushDefaultsSource_NoChangeIsNoop(t *testing.T) {
	_, _, source := initSyncRepo(t)
	oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
	if oc.err != nil {
		t.Fatalf("unexpected error: %v", oc.err)
	}
	if !oc.noChange {
		t.Errorf("expected noChange with nothing to commit, got %+v", oc)
	}
}

func TestPushDefaultsSource_NotARepo(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "launch-defaults.toml")
	if err := os.WriteFile(source, []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
	if oc.err == nil {
		t.Errorf("expected an error outside a git repo, got %+v", oc)
	}
	if oc.committed || oc.pushed {
		t.Errorf("nothing should be committed or pushed outside a repo: %+v", oc)
	}
}

// TestSyncRoundTrip_TwoMachines is the end-to-end round trip: machine A runs
// `launch default set` with defaults_sync on (writing + committing + pushing
// the shared file), then machine B clones the same remote and resolves the new
// value through overlaySyncedDefaults — no config.toml rewrite on B.
func TestSyncRoundTrip_TwoMachines(t *testing.T) {
	workA, bare, sourceA := initSyncRepo(t)
	rootDir := filepath.Dir(bare)

	// Machine A: a machine-local config.toml pointing at the synced file, with
	// sync on. `set` writes A's config, mirrors to the synced file, and pushes.
	// config.ConfigPath() goes through os.UserConfigDir(), which ignores
	// XDG_CONFIG_HOME on darwin, so redirect via HOME and ask where it lands.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	aBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	aCfgDir := filepath.Join(aBase, "forgectl")
	if err := os.MkdirAll(aCfgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	aConfig := filepath.Join(aCfgDir, "config.toml")
	body := "[launch]\ndefaults_source = \"" + sourceA + "\"\ndefaults_sync = true\n"
	if err := os.WriteFile(aConfig, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, out, _ := bufCmd()
	if err := runLaunchDefaultSet(cmd, "effort", "high"); err != nil {
		t.Fatalf("machine A set: %v", err)
	}
	if !strings.Contains(out.String(), "pick it up on their next apply") {
		t.Fatalf("A did not report a push:\n%s", out.String())
	}
	_ = workA

	// Machine B: clone the same remote; its synced file now carries A's value.
	workB := filepath.Join(rootDir, "workB")
	git(t, rootDir, "clone", bare, workB)
	sourceB := filepath.Join(workB, "forge", "launch-defaults.toml")

	// B has no local effort, so it takes A's value from the synced file.
	lcB := config.LaunchConfig{DefaultsSource: sourceB}
	got := overlaySyncedDefaults(lcB)
	if got.Defaults.Effort != "high" {
		t.Errorf("machine B resolved effort %q, want high from the synced file", got.Defaults.Effort)
	}
}

// syncedLive points this process's config.toml at source with defaults_sync on.
func syncedLive(t *testing.T, source string) {
	t.Helper()
	live := writeLive(t, t.TempDir(), source)
	f, err := os.OpenFile(live, os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: a temp file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString("defaults_sync = true\n"); err != nil {
		t.Fatal(err)
	}
}

// TestLaunchDefaultSet_HeldBackPushExits1: a default that did not reach the other
// machines is a partial result (ADR-0008 rule 3), and stderr carries a command
// that finishes the job.
func TestLaunchDefaultSet_HeldBackPushExits1(t *testing.T) {
	work, bare, source := initSyncRepo(t)
	syncedLive(t, source)
	commitFile(t, work, "other.txt", "x\n")

	cmd, out, errb := bufCmd()
	err := runLaunchDefaultSet(cmd, "effort", "high")
	if err == nil || ExitCode(err) != exitFailed {
		t.Fatalf("err %v, exit %d; want exit %d", err, ExitCode(err), exitFailed)
	}
	if !strings.Contains(err.Error(), `"other.txt"`) {
		t.Errorf("the error does not name the other file: %v", err)
	}
	if strings.Contains(out.String(), "pushed") {
		t.Errorf("stdout claims a push:\n%s", out.String())
	}
	_, manual, ok := strings.Cut(errb.String(), "run:\n")
	if !ok {
		t.Fatalf("stderr gives no command:\n%s", errb.String())
	}
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", manual).CombinedOutput(); err != nil { //nolint:gosec // G204: the command under test, over temp repositories
		t.Fatalf("%s: %v\n%s", manual, err, out)
	}
	if got, want := git(t, bare, "rev-parse", "main"), git(t, work, "rev-parse", "main"); got != want {
		t.Errorf("after the printed command, remote main = %s, want %s", got, want)
	}
}

// TestLaunchDefaultSet_RetriesAFailedPush: the commit a failed push left behind
// goes out with the next set, whether or not that set changes the value.
func TestLaunchDefaultSet_RetriesAFailedPush(t *testing.T) {
	for _, retry := range []string{"high", "low"} {
		t.Run("then "+retry, func(t *testing.T) {
			work, bare, source := initSyncRepo(t)
			syncedLive(t, source)
			git(t, work, "remote", "set-url", "origin", bare+".gone")
			cmd, _, errb := bufCmd()
			if err := runLaunchDefaultSet(cmd, "effort", "high"); err == nil || ExitCode(err) != exitFailed {
				t.Fatalf("failed push: err %v, want exit %d", err, exitFailed)
			}
			if !strings.Contains(errb.String(), "git -C ") {
				t.Errorf("stderr gives no command:\n%s", errb.String())
			}

			git(t, work, "remote", "set-url", "origin", bare)
			cmd, out, _ := bufCmd()
			if err := runLaunchDefaultSet(cmd, "effort", retry); err != nil {
				t.Fatalf("retry: %v", err)
			}
			if !strings.Contains(out.String(), "Committed and pushed") {
				t.Errorf("the retry did not report a push:\n%s", out.String())
			}
			if got := git(t, bare, "show", "main:forge/launch-defaults.toml"); !strings.Contains(got, `effort = "`+retry+`"`) {
				t.Errorf("remote defaults:\n%s", got)
			}
		})
	}
}

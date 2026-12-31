package projects

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
)

// pullFixture wires a *Client whose git calls are keyed by the full repo dir:
// records supplies the porcelain-v2 records a repo's `git status
// --porcelain=v2 --branch` reports (none = clean), pullOut/pullErr control
// `git pull --rebase`'s outcome. Any dir absent from a map gets the zero value
// (clean / "" / nil), and every repo's branch header reports zero ahead unless
// overridden via ahead.
func pullFixture(records map[string][]string, pullOut map[string]string, pullErr map[string]error, ahead map[string]int) *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		args = gitenvtest.Strip(args)
		if name != "git" || len(args) < 3 || args[0] != "-C" {
			return "", nil
		}
		dir := args[1]
		switch args[2] {
		case "status":
			return v2Out(append([]string{v2Branch(ahead[dir], 0)}, records[dir]...)...), nil
		case "pull":
			return pullOut[dir], pullErr[dir]
		}
		return "", nil
	}}
}

func TestPullAll_ClassifiesEachRepo(t *testing.T) {
	tmp := t.TempDir()
	mkGitDir(t, tmp, "uptodate")
	mkGitDir(t, tmp, "updated")
	mkGitDir(t, tmp, "dirtymod")
	mkGitDir(t, tmp, "dirtyuntracked")
	mkGitDir(t, tmp, "failpull")
	mkGitDir(t, tmp, "aheadonly")

	uptodateDir := filepath.Join(tmp, "uptodate")
	updatedDir := filepath.Join(tmp, "updated")
	dirtyModDir := filepath.Join(tmp, "dirtymod")
	dirtyUntrackedDir := filepath.Join(tmp, "dirtyuntracked")
	failDir := filepath.Join(tmp, "failpull")
	aheadDir := filepath.Join(tmp, "aheadonly")

	records := map[string][]string{
		dirtyModDir:       {v2Ordinary},
		dirtyUntrackedDir: {v2Untracked},
	}
	pullOut := map[string]string{
		uptodateDir: "Already up to date.",
		updatedDir:  "Fast-forward\n file.go | 1 +",
		aheadDir:    "Already up to date.",
	}
	pullErr := map[string]error{
		failDir: errors.New("conflict"),
	}
	ahead := map[string]int{
		aheadDir: 2,
	}

	fake := pullFixture(records, pullOut, pullErr, ahead)
	c := &Client{Dir: tmp, run: fake, gitBin: "git"}

	results, err := c.PullAll(context.Background(), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	byName := make(map[string]PullResult, len(results))
	for _, r := range results {
		byName[r.Name] = r
	}

	if got := byName["uptodate"].Status; got != PullUpToDate {
		t.Errorf("uptodate status = %v, want PullUpToDate", got)
	}
	if got := byName["updated"].Status; got != PullUpdated {
		t.Errorf("updated status = %v, want PullUpdated", got)
	}
	if got := byName["dirtymod"].Status; got != PullSkippedDirty {
		t.Errorf("dirtymod status = %v, want PullSkippedDirty", got)
	}
	if got := byName["dirtyuntracked"].Status; got != PullSkippedDirty {
		t.Errorf("dirtyuntracked status = %v, want PullSkippedDirty", got)
	}
	if got := byName["failpull"].Status; got != PullFailed {
		t.Errorf("failpull status = %v, want PullFailed", got)
	}
	if byName["failpull"].Err == nil {
		t.Error("failpull result should carry the pull error")
	}
	// Ahead-only is NOT dirty — a rebase pull handles unpushed local commits,
	// so it must run (and here reports up to date on the remote side).
	if got := byName["aheadonly"].Status; got != PullUpToDate {
		t.Errorf("aheadonly status = %v, want PullUpToDate (ahead alone must not skip)", got)
	}

	// No pull call was recorded for either dirty repo.
	for _, call := range fake.Calls {
		call.Args = gitenvtest.Strip(call.Args)
		if call.Name != "git" || len(call.Args) < 3 || call.Args[2] != "pull" {
			continue
		}
		dir := call.Args[1]
		if dir == dirtyModDir || dir == dirtyUntrackedDir {
			t.Errorf("pull ran for a dirty repo: %v", call.Args)
		}
	}
}

func TestPullAll_StatusAndPullUseTheSamePinnedGitBinary(t *testing.T) {
	tmp := t.TempDir()
	mkGitDir(t, tmp, "repo")
	const pinnedGit = "/known/bin/git"
	fake := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		if name != pinnedGit {
			t.Fatalf("command binary = %q, want pinned %q", name, pinnedGit)
		}
		if gitenvtest.FilterListing(args) {
			return gitenvtest.AnswerListing(name, args)
		}
		args = gitenvtest.Strip(args)
		if len(args) >= 3 && args[2] == "status" {
			return v2Branch(0, 0), nil
		}
		return "Already up to date.", nil
	}}
	c := &Client{Dir: tmp, run: fake, gitBin: pinnedGit}

	results, err := c.PullAll(context.Background(), "")
	if err != nil {
		t.Fatalf("PullAll: %v", err)
	}
	if len(results) != 1 || results[0].Status != PullUpToDate {
		t.Fatalf("results = %+v, want one up-to-date repo", results)
	}
	if len(fake.Calls) != 4 {
		t.Fatalf("calls = %v, want the filter-driver and submodule listings, one status and one pull", fake.Calls)
	}
	for _, call := range fake.Calls {
		if call.Name != pinnedGit {
			t.Errorf("call used %q, want %q", call.Name, pinnedGit)
		}
	}
}

// TestPullAll_SkipsNonGitDir guards the discoverDir non-git-inclusion trap:
// discoverDir returns plain non-git directories (list/pick display them) with
// the same zero GitStatus as a clean repo, so PullAll must isGitRepo-gate them
// rather than shelling `git pull` into a non-repo. The fake ERRORS on any pull
// into the scratch dir, so a regression that pulls it surfaces as a real
// PullFailed here — not the fixture's rosy default-success.
func TestPullAll_SkipsNonGitDir(t *testing.T) {
	tmp := t.TempDir()
	mkGitDir(t, tmp, "realrepo")
	scratch := filepath.Join(tmp, "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}

	fake := pullFixture(nil, nil, map[string]error{scratch: errors.New("fatal: not a git repository")}, nil)
	c := &Client{Dir: tmp, run: fake, gitBin: "git"}

	results, err := c.PullAll(context.Background(), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// The non-git dir must be skipped entirely — not pulled, not in results.
	if len(results) != 1 || results[0].Name != "realrepo" {
		t.Fatalf("PullAll = %+v, want only 'realrepo' (the non-git scratch dir must be skipped)", results)
	}
	for _, call := range fake.Calls {
		if args := gitenvtest.Strip(call.Args); call.Name == "git" && len(args) >= 3 && args[2] == "pull" && args[1] == scratch {
			t.Errorf("pull ran for a non-git dir: %v", call.Args)
		}
	}
}

func TestPullAll_DirOverride_WalksOnlyThatSubtree(t *testing.T) {
	tmp := t.TempDir()
	mkGitDir(t, tmp, "outside")
	sub := filepath.Join(tmp, "sub")
	mkGitDir(t, sub, "inside")

	fake := pullFixture(nil, nil, nil, nil)
	c := &Client{Dir: tmp, run: fake, gitBin: "git"}

	results, err := c.PullAll(context.Background(), sub)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].Name != "inside" {
		t.Fatalf("PullAll(dir=%q) = %+v, want only 'inside'", sub, results)
	}
}

func TestPullAll_MissingDir_PropagatesDiscoverError(t *testing.T) {
	c := &Client{Dir: "/nonexistent/does/not/exist", run: &exec.FakeRunner{}, gitBin: "git"}
	if _, err := c.PullAll(context.Background(), ""); err == nil {
		t.Fatal("expected an error for a missing projects dir, got nil")
	}
}

// TestPullAll_SkipsUnknownStatus guards forgectl#217: a repo whose `git
// status --porcelain` invocation itself errors gets StatusUnknown from
// gitStatus (project.go), not a zero-value clean GitStatus — PullAll must
// skip it rather than pulling into a tree whose state was never read. Uses a
// standalone FakeRunner (not pullFixture) since pullFixture has no error hook
// for "status" and is shared by four other tests.
func TestPullAll_SkipsUnknownStatus(t *testing.T) {
	tmp := t.TempDir()
	mkGitDir(t, tmp, "brokenstatus")
	brokenDir := filepath.Join(tmp, "brokenstatus")

	fake := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		args = gitenvtest.Strip(args)
		if name != "git" || len(args) < 3 || args[0] != "-C" {
			return "", nil
		}
		if args[2] == "status" {
			return "", errors.New("fatal: index file corrupt")
		}
		return "", nil
	}}
	c := &Client{Dir: tmp, run: fake, gitBin: "git"}

	results, err := c.PullAll(context.Background(), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].Name != "brokenstatus" {
		t.Fatalf("PullAll = %+v, want only 'brokenstatus'", results)
	}
	if got := results[0].Status; got != PullSkippedUnknown {
		t.Errorf("brokenstatus status = %v, want PullSkippedUnknown", got)
	}

	for _, call := range fake.Calls {
		if args := gitenvtest.Strip(call.Args); call.Name == "git" && len(args) >= 3 && args[2] == "pull" && args[1] == brokenDir {
			t.Errorf("pull ran for a repo with unknown status: %v", call.Args)
		}
	}
}

// TestPullAll_StatusProcessAndSafetyBudget pairs forgectl#216's process budget
// with the safety decisions that budget must not disturb. One status probe per
// repo, no rev-list anywhere, and the three classification outcomes unchanged:
// a clean ahead-only repo still pulls, a dirty one still skips, and one whose
// status could not be read still skips. Call filtering is by dir and
// subcommand, never by index — PullAll's discovery phase fans out.
func TestPullAll_StatusProcessAndSafetyBudget(t *testing.T) {
	tmp := t.TempDir()
	for _, n := range []string{"aheadonly", "dirty", "unknown"} {
		mkGitDir(t, tmp, n)
	}
	aheadDir := filepath.Join(tmp, "aheadonly")
	dirtyDir := filepath.Join(tmp, "dirty")
	unknownDir := filepath.Join(tmp, "unknown")

	statusOut := map[string]string{
		aheadDir: v2Branch(2, 0),
		dirtyDir: v2Out(v2Branch(2, 0), v2Ordinary),
	}

	fake := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		args = gitenvtest.Strip(args)
		if name != "git" || len(args) < 3 || args[0] != "-C" {
			return "", nil
		}
		dir := args[1]
		switch args[2] {
		case "status":
			if dir == unknownDir {
				return "", errors.New("fatal: index file corrupt")
			}
			return statusOut[dir], nil
		case "pull":
			return "Already up to date.", nil
		}
		return "", nil
	}}
	c := &Client{Dir: tmp, run: fake, gitBin: "git"}

	results, err := c.PullAll(context.Background(), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	byName := make(map[string]PullResult, len(results))
	for _, r := range results {
		byName[r.Name] = r
	}

	if got := byName["aheadonly"].Status; got != PullUpToDate {
		t.Errorf("aheadonly status = %v, want PullUpToDate", got)
	}
	if got := byName["dirty"].Status; got != PullSkippedDirty {
		t.Errorf("dirty status = %v, want PullSkippedDirty", got)
	}
	if got := byName["unknown"].Status; got != PullSkippedUnknown {
		t.Errorf("unknown status = %v, want PullSkippedUnknown", got)
	}

	for dir, wantPull := range map[string]int{aheadDir: 1, dirtyDir: 0, unknownDir: 0} {
		counts := countGitSubcommands(fake.Calls, dir)
		if counts["status"] != 1 {
			t.Errorf("%s: status calls = %d, want exactly 1", filepath.Base(dir), counts["status"])
		}
		if counts["rev-list"] != 0 {
			t.Errorf("%s: rev-list calls = %d, want 0", filepath.Base(dir), counts["rev-list"])
		}
		if counts["pull"] != wantPull {
			t.Errorf("%s: pull calls = %d, want %d", filepath.Base(dir), counts["pull"], wantPull)
		}
	}
}

func TestClassifyPull_Table(t *testing.T) {
	cases := []struct {
		name string
		out  string
		err  error
		want PullStatus
	}{
		{"error wins regardless of output", "Already up to date.", errors.New("boom"), PullFailed},
		{"empty output means up to date", "", nil, PullUpToDate},
		{"explicit up-to-date message", "Already up to date.", nil, PullUpToDate},
		{"case-insensitive match", "ALREADY UP TO DATE.", nil, PullUpToDate},
		{"anything else means updated", "Fast-forward\n file | 1 +", nil, PullUpdated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyPull(tc.out, tc.err); got != tc.want {
				t.Errorf("classifyPull(%q, %v) = %v, want %v", tc.out, tc.err, got, tc.want)
			}
		})
	}
}

func TestPullAll_ConcurrentPullsPreserveDiscoveryOrder(t *testing.T) {
	tmp := t.TempDir()
	var wantNames []string
	for i := range 8 {
		name := fmt.Sprintf("repo-%02d", i)
		wantNames = append(wantNames, name)
		mkGitDir(t, tmp, name)
	}

	var active, maxActive atomic.Int32
	fake := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		args = gitenvtest.Strip(args)
		if name != "git" || len(args) < 3 || args[0] != "-C" {
			return "", nil
		}
		switch args[2] {
		case "status":
			return v2Branch(0, 0), nil
		case "pull":
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			// Reverse sleep duration by repo name so earlier repos finish after
			// later ones while overlapping in flight.
			if filepath.Base(args[1]) < "repo-04" {
				time.Sleep(35 * time.Millisecond)
			} else {
				time.Sleep(15 * time.Millisecond)
			}
			active.Add(-1)
			return "Fast-forward\n a.go | 1 +", nil
		}
		return "", nil
	}}

	c := &Client{Dir: tmp, run: fake, gitBin: "git"}
	results, err := c.PullAll(context.Background(), "")
	if err != nil {
		t.Fatalf("PullAll: %v", err)
	}
	gotNames := make([]string, len(results))
	for i, r := range results {
		gotNames[i] = r.Name
		if r.Status != PullUpdated {
			t.Errorf("%s status = %v, want PullUpdated", r.Name, r.Status)
		}
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("PullAll order = %v, want %v", gotNames, wantNames)
	}
	if peak := maxActive.Load(); peak < 2 || peak > pullConcurrency {
		t.Fatalf("peak concurrent pulls = %d, want in [2, %d]", peak, pullConcurrency)
	}
}

package merge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// fixtureGH answers the reads for #1204 from the captured fixtures.
type fixtureGH struct {
	t        *testing.T
	override map[string]string // a key's substring to a replacement body
	failOn   string
}

func (g fixtureGH) runner() *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		if name != "gh" {
			return "", errors.New("not gh")
		}
		joined := strings.Join(args, " ")
		if g.failOn != "" && strings.Contains(joined, g.failOn) {
			return "", errors.New("HTTP 502")
		}
		for k, v := range g.override {
			if strings.Contains(joined, k) {
				return v, nil
			}
		}
		file := ""
		switch {
		case strings.Contains(joined, "viewer { login databaseId }"):
			file = "discover_1204.json"
		case strings.Contains(joined, "reviews(first: 100)"):
			file = "pr_1204.json"
		case strings.Contains(joined, "checkSuites(first: 50)"):
			file = "checks_1204.json"
		default:
			g.t.Fatalf("unexpected gh call: %s", joined)
		}
		return string(readFixture(g.t, file)), nil
	}}
}

func row1204() Row {
	return Row{
		Name: "gh1175-forgectl", Branch: "worker/gh1175-forgectl", StartedAt: launched1204,
		GitHubRepo: "cameronsjo/forgectl", GitHubRepoID: forgectlID,
	}
}

func TestReaderRead1204(t *testing.T) {
	run := fixtureGH{t: t}.runner()
	snap, err := Reader{GH: run}.Read(context.Background(), row1204())
	if err != nil {
		t.Fatal(err)
	}
	f := snap.Facts
	if !snap.HasPR || f.PR.Number != 1204 || f.PR.HeadRefOid != head1204 || f.PR.State != "MERGED" || f.PR.BaseRefName != "main" ||
		f.PR.ChangedFiles != 4 || f.OperatorID != operatorID || f.Repository.DatabaseID != forgectlID {
		t.Fatalf("snapshot %+v", snap)
	}
	if len(f.Checks) == 0 || len(f.Reviews) == 0 {
		t.Fatalf("%d checks, %d reviews", len(f.Checks), len(f.Reviews))
	}
	// Discovery, the PR and its checks, and nothing else.
	if len(run.Calls) != 3 {
		t.Fatalf("%d gh calls, want 3", len(run.Calls))
	}
	for _, c := range run.Calls {
		if j := strings.Join(c.Args, " "); !strings.HasPrefix(j, "api graphql --hostname github.com ") || strings.Contains(j, "mutation") {
			t.Fatalf("not a read-only query with --hostname github.com: %q", c.Args)
		}
	}
}

func TestReaderReadRefuses(t *testing.T) {
	ctx := context.Background()
	if _, err := (Reader{GH: fixtureGH{t: t}.runner()}).Read(ctx, Row{Name: "x", Branch: "worker/x"}); !errors.Is(err, ErrNoRecordedRepo) {
		t.Fatalf("no recorded repo: %v", err)
	}
	for _, fail := range []string{"viewer { login", "reviews(first", "checkSuites(first"} {
		_, err := Reader{GH: fixtureGH{t: t, failOn: fail}.runner()}.Read(ctx, row1204())
		if !errors.Is(err, ErrRead) {
			t.Errorf("failing %q: %v, want ErrRead", fail, err)
		}
	}
	moved := strings.Replace(string(readFixture(t, "checks_1204.json")), `"headRefOid": "`+head1204, `"headRefOid": "`+base1204, 1)
	if _, err := (Reader{GH: fixtureGH{t: t, override: map[string]string{"checkSuites(first": moved}}.runner()}).Read(ctx, row1204()); !errors.Is(err, ErrRead) || !strings.Contains(err.Error(), "moved during the read") {
		t.Fatalf("head moved: %v", err)
	}
	other := row1204()
	other.GitHubRepoID = 42
	if _, err := (Reader{GH: fixtureGH{t: t}.runner()}).Read(ctx, other); !errors.Is(err, ErrRepoChanged) {
		t.Fatalf("repository id changed: %v", err)
	}
}

// TestReaderReadPicksTheWorkersPR: Read shows only the PR SelectPR picks.
func TestReaderReadPicksTheWorkersPR(t *testing.T) {
	ctx := context.Background()
	// Three open PRs on the head name (a fork, another author, a bot) are
	// dropped before the state is read.
	syn := fixtureGH{t: t, override: map[string]string{"viewer { login databaseId }": string(readFixture(t, "discover_synthetic_fork.json"))}}
	if snap, err := (Reader{GH: syn.runner()}).Read(ctx, row1204()); err != nil || snap.Facts.PR.Number != 1204 {
		t.Fatalf("synthetic fork: %+v, %v", snap, err)
	}
	branch := row1204()
	branch.Branch = "worker/other"
	snap, err := Reader{GH: fixtureGH{t: t}.runner()}.Read(ctx, branch)
	if err != nil || snap.HasPR || !strings.Contains(snap.NoPR, "no pull request") {
		t.Fatalf("no PR on the branch: %+v, %v", snap, err)
	}
	// A relaunch under the same name started after #1204 was created: the
	// merged #1204 is the earlier launch's.
	relaunch := row1204()
	relaunch.StartedAt = time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	snap, err = Reader{GH: fixtureGH{t: t}.runner()}.Read(ctx, relaunch)
	if err != nil || snap.HasPR || !strings.Contains(snap.NoPR, "no pull request") {
		t.Fatalf("an earlier launch's merged PR: %+v, %v", snap, err)
	}
}

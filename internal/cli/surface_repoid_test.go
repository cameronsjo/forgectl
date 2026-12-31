//go:build unix

package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

const identityFound = `{"data":{"repository":{"databaseId":1252924951,"nameWithOwner":"cameronsjo/forgectl"}}}`

// identityFake answers workerRepoIdentity's git and gh calls.
func identityFake(origin, ghOut string, ghErr error) *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		joined := strings.Join(args, " ")
		switch {
		case name == "gh":
			return ghOut, ghErr
		case strings.Contains(joined, "get-url origin"):
			if origin == "" {
				return "", errors.New("no such remote")
			}
			return origin + "\n", nil
		}
		return "", nil
	}}
}

func ghCalls(run *exec.FakeRunner) int {
	n := 0
	for _, c := range run.Calls {
		if c.Name == "gh" {
			n++
		}
	}
	return n
}

func TestWorkerRepoIdentity(t *testing.T) {
	ctx := context.Background()
	t.Run("github origin records GitHub's name and id", func(t *testing.T) {
		run := identityFake("git@github.com:CameronSjo/ForgeCtl.git", identityFound, nil)
		if id := workerRepoIdentity(ctx, run, io.Discard, "/top"); id != (repoIdentity{NameWithOwner: "cameronsjo/forgectl", DatabaseID: 1252924951}) {
			t.Fatalf("identity %+v", id)
		}
		var args []string
		for _, c := range run.Calls {
			if c.Name == "gh" {
				args = c.Args
			}
		}
		joined := strings.Join(args, " ")
		if !strings.HasPrefix(joined, "api graphql --hostname github.com") || !strings.Contains(joined, "owner=CameronSjo") {
			t.Fatalf("gh args %q", args)
		}
	})
	t.Run("a non-GitHub origin records nothing and asks GitHub nothing", func(t *testing.T) {
		for _, origin := range []string{"git@gitlab.com:o/r.git", ""} {
			run := identityFake(origin, identityFound, nil)
			if id := workerRepoIdentity(ctx, run, io.Discard, "/top"); id != (repoIdentity{}) || ghCalls(run) != 0 {
				t.Fatalf("origin %q: %+v, %d gh calls", origin, id, ghCalls(run))
			}
		}
	})
	failing := func() map[string]*exec.FakeRunner {
		return map[string]*exec.FakeRunner{
			"gh fails":      identityFake("git@github.com:o/r.git", "", &exec.CommandError{Name: "gh", Stderr: `Post "https://api.github.com/graphql": dial tcp: lookup api.github.com: no such host`}),
			"gh refused":    identityFake("git@github.com:o/r.git", "", &exec.CommandError{Name: "gh", Stderr: "gh: HTTP 404: Not Found (https://api.github.com/graphql)"}),
			"not gh":        identityFake("git@github.com:o/r.git", "", errors.New("HTTP 502")),
			"bad response":  identityFake("git@github.com:o/r.git", `{"data":{"repository":null}}`, nil),
			"graphql error": identityFake("git@github.com:o/r.git", `{"errors":[{"message":"nope"}]}`, nil),
		}
	}
	t.Run("a GitHub read failure warns once and goes on", func(t *testing.T) {
		for name, run := range failing() {
			var warn strings.Builder
			if id := workerRepoIdentity(ctx, run, &warn, "/top"); id != (repoIdentity{}) {
				t.Errorf("%s: %+v; want no identity", name, id)
			}
			if w := warn.String(); strings.Count(w, "\n") != 1 || !strings.HasPrefix(w, "forgectl: warning: ") || !strings.Contains(w, "which a worker launch records") || !strings.Contains(w, "surface status cannot show its PR") {
				t.Errorf("%s: warning %q; want one line", name, w)
			}
		}
	})
}

// TestWorkerLaunchRecordsIdentityAndBranchFrom checks the row carries the
// identity and BranchFrom, and that a launch wired without the identity step
// writes no row at all.
func TestWorkerLaunchRecordsIdentityAndBranchFrom(t *testing.T) {
	led := testWorkerLedger(t)
	if _, err := runWorkerSteps(context.Background(), led, "w1", "feat/w1", goodSteps(t)); err != nil {
		t.Fatal(err)
	}
	row := onlyRow(t, led)
	if row.GitHubRepo != "cameronsjo/forgectl" || row.GitHubRepoID != 1252924951 || row.BranchFrom != worker.BranchNew {
		t.Fatalf("row %+v; want the GitHub identity and branch_from new", row)
	}

	steps := goodSteps(t)
	steps.identify = nil
	led = testWorkerLedger(t)
	if _, err := runWorkerSteps(context.Background(), led, "w1", "feat/w1", steps); !errors.Is(err, errNoIdentityStep) {
		t.Fatalf("no identity step: %v", err)
	}
	if rows, err := led.Rows(); err != nil || len(rows) != 0 {
		t.Fatalf("rows %+v, %v; want none", rows, err)
	}
}

// A claude worker is titled by its name (forgectl#1455).
func TestWorkerSpecNamesTheSession(t *testing.T) {
	req := workerSpec{name: "w1"}.request(config.LaunchConfig{}, "/r", nil, nil)
	if req.SessionName != "w1" {
		t.Fatalf("request SessionName = %q, want w1", req.SessionName)
	}
}

// The launch's session-name check is a copy of worker.ValidName (launch
// cannot import worker). Every name a worker may have must also pass it, or
// a valid worker would fail at build time; and nothing the worker grammar
// refuses may reach the argv.
func TestSessionNameGrammarMatchesWorkerNames(t *testing.T) {
	names := []string{"", "a", "w1", "9", "cos-review-a", "a-", "-a", "A", "a_b", "a.b", "a b", "t7", "a--b",
		strings.Repeat("a", 47), strings.Repeat("a", 48), strings.Repeat("a", 49)}
	for _, n := range names {
		if (worker.ValidName(n) == nil) != launch.ValidSessionName(n) {
			t.Errorf("%q: worker.ValidName ok=%v, launch.ValidSessionName=%v", n, worker.ValidName(n) == nil, launch.ValidSessionName(n))
		}
	}
}

package merge

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// The canned replies below hold whatever the query asks for, so this pins what
// it does ask. Without headRepository every PR reads as a deleted fork's, and
// close would keep every squash-merged worktree.
func TestMergedAtTipAsksForWhatItChecks(t *testing.T) {
	gh := &exec.FakeRunner{}
	row := Row{Name: "x", GitHubRepo: "o/r", GitHubRepoID: 42}
	if _, err := (Reader{GH: gh}).MergedAtTip(context.Background(), row, "worker/x", strings.Repeat("a", 40)); !errors.Is(err, ErrRead) {
		t.Fatalf("an empty reply gave %v, want ErrRead", err)
	}
	if len(gh.Calls) != 1 {
		t.Fatalf("gh ran %d times, want 1", len(gh.Calls))
	}
	args := strings.Join(gh.Calls[0].Args, " ")
	for _, want := range []string{
		"headRefName: $head", "states: [MERGED]", "hasNextPage",
		"number state headRefName headRefOid headRepository { databaseId }",
		"owner=o", "name=r", "head=worker/x",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("the gh call lacks %q", want)
		}
	}
}

func TestMergedAtTip(t *testing.T) {
	const branch = "worker/x"
	tip, other := strings.Repeat("a", 40), strings.Repeat("b", 40)
	row := Row{Name: "x", Branch: branch, GitHubRepo: "o/r", GitHubRepoID: 42}
	list := func(more, nodes string) string {
		return `{"data":{"repository":{"databaseId":42,"pullRequests":{"pageInfo":{"hasNextPage":` + more + `},"nodes":[` + nodes + `]}}}}`
	}
	prFrom := func(repo, number, state, head, oid string) string {
		return `{"number":` + number + `,"state":"` + state + `","headRefName":"` + head + `","headRefOid":"` + oid + `","headRepository":` + repo + `}`
	}
	pr := func(number, state, head, oid string) string {
		return prFrom(`{"databaseId":42}`, number, state, head, oid)
	}
	cases := map[string]struct {
		row   Row
		reply string
		ghErr error
		want  int
		err   error
	}{
		"merged at the tip":                {row: row, reply: list("false", pr("7", "MERGED", branch, tip)), want: 7},
		"the branch merged twice":          {row: row, reply: list("false", pr("6", "MERGED", branch, other)+","+pr("7", "MERGED", branch, tip)), want: 7},
		"merged at another commit":         {row: row, reply: list("false", pr("7", "MERGED", branch, other))},
		"not merged":                       {row: row, reply: list("false", pr("7", "CLOSED", branch, tip)+","+pr("8", "OPEN", branch, tip))},
		"another branch":                   {row: row, reply: list("false", pr("7", "MERGED", "worker/y", tip))},
		"a fork's branch":                  {row: row, reply: list("false", prFrom(`{"databaseId":99}`, "7", "MERGED", branch, tip))},
		"a deleted fork's branch":          {row: row, reply: list("false", prFrom("null", "7", "MERGED", branch, tip))},
		"a fork's, then this repository's": {row: row, reply: list("false", prFrom(`{"databaseId":99}`, "6", "MERGED", branch, tip)+","+pr("7", "MERGED", branch, tip)), want: 7},
		"no pull request":                  {row: row, reply: list("false", "")},
		"a second page":                    {row: row, reply: list("true", pr("7", "MERGED", branch, tip)), err: ErrRead},
		"a GraphQL error":                  {row: row, reply: `{"data":null,"errors":[{"message":"no"}]}`, err: ErrRead},
		"no such repository":               {row: row, reply: `{"data":{"repository":null}}`, err: ErrRead},
		"not JSON":                         {row: row, reply: "", err: ErrRead},
		"gh fails":                         {row: row, ghErr: errors.New("HTTP 502"), err: ErrRead},
		"the repository's id changed":      {row: Row{GitHubRepo: "o/r", GitHubRepoID: 43}, reply: list("false", pr("7", "MERGED", branch, tip)), err: ErrRepoChanged},
		"the row records no repo":          {row: Row{Branch: branch}, err: ErrNoRecordedRepo},
		"the row records no repo's id":     {row: Row{GitHubRepo: "o/r"}, err: ErrNoRecordedRepo},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			gh := &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return c.reply, c.ghErr }}
			got, err := Reader{GH: gh}.MergedAtTip(context.Background(), c.row, branch, tip)
			if got != c.want || !errors.Is(err, c.err) {
				t.Fatalf("MergedAtTip = %d, %v; want %d, %v", got, err, c.want, c.err)
			}
		})
	}
}

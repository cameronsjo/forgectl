package merge

import (
	"context"
	"fmt"
)

// MergedTipQuery lists the merged PRs whose head branch is $head, each with
// the commit its head was at when it merged.
const MergedTipQuery = `query($owner: String!, $name: String!, $head: String!) {
  repository(owner: $owner, name: $name) {
    databaseId
    pullRequests(headRefName: $head, states: [MERGED], first: 100) {
      pageInfo { hasNextPage }
      nodes { number state headRefName headRefOid headRepository { databaseId } }
    }
  }
}`

// mergedTip is one PR of a MergedTipQuery response.
type mergedTip struct {
	Number      int    `json:"number"`
	State       string `json:"state"`
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
	// HeadRepository is nil when the fork the PR came from was deleted.
	HeadRepository *struct {
		DatabaseID int64 `json:"databaseId"`
	} `json:"headRepository"`
}

// MergedAtTip returns the number of a merged PR in row's recorded repository
// whose head branch is branch, in that repository and not a fork, and whose
// head commit is tip, or 0 for none.
// GitHub keeps a merged PR's head commit after the branch is deleted, so such
// a PR proves every commit up to tip is saved there, squash merge or not. It
// says nothing about a commit made after tip: the caller reads tip itself.
func (r Reader) MergedAtTip(ctx context.Context, row Row, branch, tip string) (int, error) {
	owner, name, err := SplitNameWithOwner(row.GitHubRepo)
	if row.GitHubRepo == "" || row.GitHubRepoID == 0 || err != nil {
		return 0, ErrNoRecordedRepo
	}
	data, err := r.graphQL(ctx, MergedTipQuery, "-f", "owner="+owner, "-f", "name="+name, "-f", "head="+branch)
	if err != nil {
		return 0, err
	}
	id, prs, err := decodeMergedTips(data)
	if err != nil {
		return 0, decodeErr(err)
	}
	if id != row.GitHubRepoID {
		return 0, fmt.Errorf("%w: %s is id %d on GitHub, the row recorded %d", ErrRepoChanged, row.GitHubRepo, id, row.GitHubRepoID)
	}
	return selectMergedTip(prs, id, branch, tip), nil
}

// decodeMergedTips reads a MergedTipQuery response: the repository's id and
// its PRs.
func decodeMergedTips(data []byte) (int64, []mergedTip, error) {
	var d struct {
		Repository *struct {
			DatabaseID   int64 `json:"databaseId"`
			PullRequests *struct {
				PageInfo pageInfo    `json:"pageInfo"`
				Nodes    []mergedTip `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	}
	if err := graphQLEnvelope(data, &d); err != nil {
		return 0, nil, err
	}
	if d.Repository == nil || d.Repository.PullRequests == nil {
		return 0, nil, fmt.Errorf("%w: no repository or pullRequests connection", ErrResponse)
	}
	if err := remaining("the head branch's merged pull request list", d.Repository.PullRequests.PageInfo); err != nil {
		return 0, nil, err
	}
	return d.Repository.DatabaseID, d.Repository.PullRequests.Nodes, nil
}

// selectMergedTip checks the state and branch again, though the query filters
// on both: the answer lets a worktree be deleted. headRefName matches a
// fork's branch of the same name too, so the head repository must be repoID.
func selectMergedTip(prs []mergedTip, repoID int64, branch, tip string) int {
	if branch == "" || tip == "" {
		return 0
	}
	for _, p := range prs {
		if p.HeadRepository == nil || p.HeadRepository.DatabaseID != repoID {
			continue
		}
		if p.State == "MERGED" && p.HeadRefName == branch && p.HeadRefOid == tip {
			return p.Number
		}
	}
	return 0
}

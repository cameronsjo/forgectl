package merge

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubauth"
)

// The fetch side: every read Facts needs, through one gh runner the caller
// pins to github.com (githubauth.Runner). Reads happen in this order: the
// discovery query, the PR query (which names the head), and the checks query
// at that head (which reads the PR's head and base again and refuses if
// either moved).

// ErrRead marks a GitHub read that failed; `surface status` exits 1 on it.
var ErrRead = errors.New("merge: GitHub could not be read")

// ErrNoRecordedRepo reports a ledger row with no GitHub repository: it was
// launched before the record existed, or its origin is not on github.com.
var ErrNoRecordedRepo = errors.New("merge: the worker's ledger row records no GitHub repository")

// ErrRepoChanged reports a recorded repository GitHub now gives another id:
// it was deleted and re-created, or its name now belongs to another one.
var ErrRepoChanged = errors.New("merge: the recorded repository's id changed on GitHub")

// Host is the GitHub host every read names.
const Host = "github.com"

// Reader reads Facts from GitHub. GH must be pinned to github.com.
type Reader struct {
	GH exec.Runner
}

// Snapshot is one read: the Facts, whether a PR was found, and why not.
type Snapshot struct {
	Facts Facts
	HasPR bool
	NoPR  string
}

func (r Reader) graphQL(ctx context.Context, query string, vars ...string) ([]byte, error) {
	gh := githubauth.Runner(r.GH, Host)
	out, err := gh.Run(ctx, "gh", githubauth.GraphQLArgs(Host, append([]string{"-f", "query=" + query}, vars...)...)...)
	if err != nil {
		return nil, fmt.Errorf("%w: gh api graphql: %w", ErrRead, err)
	}
	return []byte(out), nil
}

func decodeErr(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrRead, err)
}

// Read gathers Facts for row. A head branch with no PR, or more than one
// open PR, is not an error: Snapshot.NoPR says which. A repository whose id
// is no longer the recorded one is ErrRepoChanged: its PRs are not the
// worker's.
func (r Reader) Read(ctx context.Context, row Row) (Snapshot, error) {
	owner, name, err := SplitNameWithOwner(row.GitHubRepo)
	if row.GitHubRepo == "" || row.GitHubRepoID == 0 || err != nil {
		return Snapshot{}, ErrNoRecordedRepo
	}
	data, err := r.graphQL(ctx, DiscoverQuery, "-f", "owner="+owner, "-f", "name="+name, "-f", "head="+row.Branch)
	if err != nil {
		return Snapshot{}, err
	}
	disc, err := DecodeDiscovery(data)
	if err != nil {
		return Snapshot{}, decodeErr(err)
	}
	if disc.Repository.DatabaseID != row.GitHubRepoID {
		return Snapshot{}, fmt.Errorf("%w: %s is id %d on GitHub, the row recorded %d", ErrRepoChanged, row.GitHubRepo, disc.Repository.DatabaseID, row.GitHubRepoID)
	}
	snap := Snapshot{Facts: Facts{Repository: disc.Repository, OperatorID: disc.ViewerID}}
	cand, err := SelectPR(disc, row.Branch, row.StartedAt)
	if errors.Is(err, ErrNoPR) || errors.Is(err, ErrAmbiguousPR) {
		snap.NoPR = err.Error()
		return snap, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	snap.HasPR = true
	number := strconv.Itoa(cand.Number)
	data, err = r.graphQL(ctx, PRQuery, "-f", "owner="+owner, "-f", "name="+name, "-F", "number="+number)
	if err != nil {
		return Snapshot{}, err
	}
	pr, err := DecodePR(data)
	if err != nil {
		return Snapshot{}, decodeErr(err)
	}
	if pr.Repository.DatabaseID != disc.Repository.DatabaseID {
		return Snapshot{}, fmt.Errorf("%w: the repository id changed between reads (%d, then %d)", ErrRead, disc.Repository.DatabaseID, pr.Repository.DatabaseID)
	}
	head, base := pr.PR.HeadRefOid, pr.PR.BaseRefOid
	snap.Facts.PR, snap.Facts.Reviews = pr.PR, pr.Reviews
	data, err = r.graphQL(ctx, ChecksQuery, "-f", "owner="+owner, "-f", "name="+name, "-F", "number="+number, "-f", "head="+head)
	if err != nil {
		return Snapshot{}, err
	}
	checks, err := DecodeChecks(data, head)
	if err != nil {
		return Snapshot{}, decodeErr(err)
	}
	if checks.HeadRefOid != head || checks.BaseRefOid != base {
		return Snapshot{}, fmt.Errorf("%w: the PR moved during the read (head %s then %s, base %s then %s); run again", ErrRead, short(head), short(checks.HeadRefOid), short(base), short(checks.BaseRefOid))
	}
	snap.Facts.Checks = checks.Runs
	return snap, nil
}

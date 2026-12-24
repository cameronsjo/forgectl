package merge

import (
	"strconv"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

// Actor is a GitHub actor as GraphQL gives it. DatabaseID is 0 when the
// response carried none (a deleted account, a mannequin).
type Actor struct {
	Typename   string `json:"__typename"`
	Login      string `json:"login"`
	DatabaseID int64  `json:"databaseId"`
}

// Row is what the reads need from the worker's ledger row.
type Row struct {
	Name   string
	Branch string
	// StartedAt is the ledger row's started_at: SelectPR ignores a PR
	// created before it, which belongs to an earlier launch of the name.
	StartedAt    time.Time
	GitHubRepo   string
	GitHubRepoID int64
}

// Repository is the row's repository as GitHub names it now.
type Repository struct {
	NameWithOwner string
	DatabaseID    int64
}

// PullRequest is the PR's state, read in one query bound to HeadRefOid.
type PullRequest struct {
	Number           int
	URL              string
	State            string
	IsDraft          bool
	BaseRefName      string
	BaseRefOid       string
	HeadRefOid       string
	Mergeable        string
	MergeStateStatus string
	ChangedFiles     int
}

// CheckRun is one check run at the head, with the suite it belongs to.
type CheckRun struct {
	Name       string
	Conclusion string
	// HasWorkflowRun is false for a run whose suite has no workflow run
	// (a third-party app's run).
	HasWorkflowRun bool
	// WorkflowPath is the workflow's resourcePath
	// ("/<owner>/<repo>/actions/workflows/<file>"), and Event the run's
	// trigger.
	WorkflowPath string
	Event        string
}

// Review is one pull request review.
type Review struct {
	Author Actor
	URL    string
	Body   string
}

// Facts is everything read for one worker's PR at one head SHA.
type Facts struct {
	Repository Repository
	// OperatorID is the numeric id of the account gh is authenticated as.
	OperatorID int64
	PR         PullRequest
	Checks     []CheckRun
	Reviews    []Review
}

// markerPattern is a cadence-review marker: the whole first line of a
// review body, no byte-order mark, no leading space.
var markerPattern = lazyregexp.New(`^<!-- cadence-review: ([a-z0-9-]{1,40}) head=([0-9a-f]{40}) crit=(0|[1-9][0-9]{0,3}) imp=(0|[1-9][0-9]{0,3}) -->$`)

// Marker is a parsed cadence-review marker.
type Marker struct {
	Reviewer string
	Head     string
	Crit     int
	Imp      int
}

// ParseMarker reads a marker from a review body's first line.
func ParseMarker(body string) (Marker, bool) {
	line, _, _ := strings.Cut(body, "\n")
	m := markerPattern.FindStringSubmatch(line)
	if m == nil {
		return Marker{}, false
	}
	crit, err1 := strconv.Atoi(m[3])
	imp, err2 := strconv.Atoi(m[4])
	if err1 != nil || err2 != nil {
		return Marker{}, false
	}
	return Marker{Reviewer: m[1], Head: m[2], Crit: crit, Imp: imp}, true
}

func isSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// short is a commit id cut to 12 characters for an error message.
func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	if sha == "" {
		return "none"
	}
	return sha
}

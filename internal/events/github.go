// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/redact"
	"github.com/cameronsjo/forgectl/internal/sweep"
	"github.com/cameronsjo/forgectl/internal/workerwatch"
)

// citlLabel is the label cloud sessions put on a PR whose last step needs
// the operator's hands.
const citlLabel = "CITL"

// maxGHOutput bounds one gh answer; maxReviewLine cuts a review body's
// first line before the marker parse, as ghsource does.
const (
	maxGHOutput   = 4 << 20
	maxReviewLine = 300
	// maxBatchPRs bounds one aliased GraphQL query so node counts and payload
	// size stay well below GitHub's complexity limit and maxGHOutput.
	maxBatchPRs = 25
)

var loginRe = lazyregexp.New(`^[A-Za-z0-9_-]{1,64}$`)

// prQuery reads one PR by number: its state, head, the head's check rollup,
// its labels, the viewer's own last 20 reviews (only the viewer's markers
// count, the rule sweep uses), and the merge methods its repository allows.
const prQuery = `query($owner: String!, $name: String!, $number: Int!, $author: String!) {
  repository(owner: $owner, name: $name) {
    mergeCommitAllowed
    squashMergeAllowed
    rebaseMergeAllowed
    pullRequest(number: $number) {
      number
      state
      isDraft
      headRefOid
      labels(first: 100) { nodes { name } }
      commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
      reviews(last: 20, author: $author) { nodes { body author { login } } }
    }
  }
}`

const prFieldsFragment = `fragment prFields on PullRequest {
  number
  state
  isDraft
  headRefOid
  labels(first: 100) { nodes { name } }
  commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
  reviews(last: 20, author: $author) { nodes { body author { login } } }
}`

// Fetcher reads one PR's snapshot.
type Fetcher interface {
	Fetch(ctx context.Context, ref Ref) (PRState, error)
}

// BatchFetcher reads multiple PRs in batched GraphQL queries, returning the
// snapshots that could be read (in refs order) and how many were skipped.
// err is non-nil only when ctx was canceled.
type BatchFetcher interface {
	FetchBatch(ctx context.Context, refs []Ref) (snaps []PRState, skipped int, err error)
}

// GitHub is a Fetcher over gh. Run should be pinned to the GitHub host
// (githubauth.Runner). Reviewers, when set, limits which marker names count,
// as [sweep] reviewers does.
type GitHub struct {
	Run       workerwatch.Runner
	Reviewers []string
	Now       func() time.Time

	mu     sync.Mutex
	viewer string
}

type gqlPRNode struct {
	Number     int    `json:"number"`
	State      string `json:"state"`
	IsDraft    bool   `json:"isDraft"`
	HeadRefOid string `json:"headRefOid"`
	Labels     struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
	Reviews struct {
		Nodes []struct {
			Body   string `json:"body"`
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"nodes"`
	} `json:"reviews"`
}

type gqlRepoMeta struct {
	MergeCommitAllowed bool `json:"mergeCommitAllowed"`
	SquashMergeAllowed bool `json:"squashMergeAllowed"`
	RebaseMergeAllowed bool `json:"rebaseMergeAllowed"`
}

type gqlPR struct {
	Data struct {
		Repository *struct {
			gqlRepoMeta
			PullRequest *gqlPRNode `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []json.RawMessage `json:"errors"`
}

// Fetch implements Fetcher.
func (g *GitHub) Fetch(ctx context.Context, ref Ref) (PRState, error) {
	owner, name, ok := strings.Cut(ref.Repo, "/")
	if !ok {
		return PRState{}, ErrBadRef
	}
	viewer, err := g.login(ctx)
	if err != nil {
		return PRState{}, err
	}
	out, err := g.Run.Run(ctx, "gh", "api", "graphql",
		"-f", "query="+prQuery, "-f", "owner="+owner, "-f", "name="+name,
		"-F", "number="+strconv.Itoa(ref.Number), "-f", "author="+viewer)
	if err != nil {
		return PRState{}, ghFailure(ctx, "gh api graphql")
	}
	now := time.Now
	if g.Now != nil {
		now = g.Now
	}
	return parsePR(ref, viewer, g.Reviewers, out, now())
}

// parsePR turns a prQuery answer into a snapshot. Enums are matched, the
// head must be a full SHA, and only well-formed markers from the viewer's
// own reviews count.
func parsePR(ref Ref, viewer string, reviewers []string, out string, now time.Time) (PRState, error) {
	var resp gqlPR
	if len(out) > maxGHOutput || json.Unmarshal([]byte(out), &resp) != nil || len(resp.Errors) > 0 || resp.Data.Repository == nil {
		return PRState{}, errors.New("GitHub returned an unusable PR answer")
	}
	repo := resp.Data.Repository
	return parsePRNode(ref, repo.gqlRepoMeta, repo.PullRequest, viewer, reviewers, now)
}

func parsePRNode(ref Ref, repo gqlRepoMeta, n *gqlPRNode, viewer string, reviewers []string, now time.Time) (PRState, error) {
	if n == nil || n.Number != ref.Number {
		return PRState{}, errors.New("GitHub has no such PR")
	}
	s := PRState{Repo: ref.Repo, Number: ref.Number, Draft: n.IsDraft, PolledAt: now.UTC().Format(time.RFC3339)}
	if !prStates[n.State] {
		return PRState{}, errors.New("GitHub returned an unknown PR state")
	}
	s.State = n.State
	if sha40Re.MatchString(n.HeadRefOid) {
		s.Head = n.HeadRefOid
	}
	if len(n.Commits.Nodes) > 0 {
		if r := n.Commits.Nodes[0].Commit.StatusCheckRollup; r != nil && checkStates[r.State] {
			s.Checks = r.State
		}
	}
	for _, l := range n.Labels.Nodes {
		if l.Name == citlLabel {
			s.CITL = true
		}
	}
	if repo.MergeCommitAllowed {
		s.MergeMethods = append(s.MergeMethods, "merge")
	}
	if repo.RebaseMergeAllowed {
		s.MergeMethods = append(s.MergeMethods, "rebase")
	}
	if repo.SquashMergeAllowed {
		s.MergeMethods = append(s.MergeMethods, "squash")
	}
	var ms []workerwatch.Marker
	nodes := n.Reviews.Nodes
	for i := len(nodes) - 1; i >= 0; i-- {
		rv := nodes[i]
		if rv.Author == nil || !strings.EqualFold(rv.Author.Login, viewer) {
			continue
		}
		line, _, _ := strings.Cut(rv.Body, "\n")
		line = strings.TrimSpace(line)
		if len(line) > maxReviewLine {
			continue
		}
		m, ok := sweep.ParseMarker(line)
		if !ok {
			continue
		}
		ms = append(ms, workerwatch.Marker{Reviewer: m.Reviewer, Head: m.Head, Crit: m.Crit, Imp: m.Imp, AtHead: s.Head != "" && m.Head == s.Head})
	}
	if r := workerwatch.SummarizeMarkers(ms, reviewers); r != nil {
		s.Review = &Review{AtHead: r.AtHead, Stale: r.Stale, Crit: min(r.Crit, maxCount), Imp: min(r.Imp, maxCount)}
	}
	slices.Sort(s.MergeMethods)
	return s, s.Validate()
}

// FetchBatch implements BatchFetcher, batching watched PRs into aliased
// GraphQL queries (up to maxBatchPRs per call) and falling back cleanly per-PR
// whenever a batch returns partial GraphQL errors or fails.
func (g *GitHub) FetchBatch(ctx context.Context, refs []Ref) ([]PRState, int, error) {
	if len(refs) == 0 {
		return nil, 0, nil
	}
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	if len(refs) == 1 {
		s, err := g.Fetch(ctx, refs[0])
		if err != nil {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			return nil, 1, nil
		}
		return []PRState{s}, 0, nil
	}
	viewer, err := g.login(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, len(refs), nil
	}
	var snaps []PRState
	skipped := 0
	for start := 0; start < len(refs); start += maxBatchPRs {
		if ctx.Err() != nil {
			return snaps, skipped, ctx.Err()
		}
		chunk := refs[start:min(start+maxBatchPRs, len(refs))]
		got, chunkSkipped, err := g.fetchChunk(ctx, viewer, chunk)
		snaps = append(snaps, got...)
		skipped += chunkSkipped
		if err != nil {
			return snaps, skipped, err
		}
	}
	return snaps, skipped, nil
}

type batchItem struct {
	slot      int
	ref       Ref
	repoAlias string
	prAlias   string
}

type gqlBatchError struct {
	Path []any `json:"path"`
}

func (g *GitHub) fetchChunk(ctx context.Context, viewer string, chunk []Ref) ([]PRState, int, error) {
	type repoGroup struct {
		alias       string
		owner, name string
		items       []batchItem
	}
	results := make([]*PRState, len(chunk))
	invalid := make([]bool, len(chunk))
	var groups []*repoGroup
	byRepo := map[string]*repoGroup{}
	validCount := 0

	for slot, ref := range chunk {
		owner, name, ok := strings.Cut(ref.Repo, "/")
		if !ok || ref.Number <= 0 || !pr.ValidOwnerRepoPart(owner) || !pr.ValidOwnerRepoPart(name) {
			invalid[slot] = true
			continue
		}
		grp, exists := byRepo[ref.Repo]
		if !exists {
			grp = &repoGroup{alias: "r" + strconv.Itoa(len(groups)), owner: owner, name: name}
			byRepo[ref.Repo] = grp
			groups = append(groups, grp)
		}
		prAlias := "p" + strconv.Itoa(slot)
		grp.items = append(grp.items, batchItem{slot: slot, ref: ref, repoAlias: grp.alias, prAlias: prAlias})
		validCount++
	}
	if validCount == 0 {
		return nil, len(chunk), nil
	}
	if validCount == 1 {
		for slot, ref := range chunk {
			if invalid[slot] {
				continue
			}
			s, err := g.Fetch(ctx, ref)
			if err != nil {
				if ctx.Err() != nil {
					return nil, 0, ctx.Err()
				}
				return nil, len(chunk), nil
			}
			return []PRState{s}, len(chunk) - 1, nil
		}
	}

	var varDecls []string
	var body strings.Builder
	args := []string{"api", "graphql", "-f", "author=" + viewer}
	varDecls = append(varDecls, "$author: String!")
	for gi, grp := range groups {
		oVar := "o" + strconv.Itoa(gi)
		nVar := "n" + strconv.Itoa(gi)
		varDecls = append(varDecls, "$"+oVar+": String!", "$"+nVar+": String!")
		args = append(args, "-f", oVar+"="+grp.owner, "-f", nVar+"="+grp.name)
		fmt.Fprintf(&body, "  %s: repository(owner: $%s, name: $%s) {\n    mergeCommitAllowed\n    squashMergeAllowed\n    rebaseMergeAllowed\n", grp.alias, oVar, nVar)
		for _, it := range grp.items {
			varDecls = append(varDecls, "$"+it.prAlias+": Int!")
			args = append(args, "-F", it.prAlias+"="+strconv.Itoa(it.ref.Number))
			fmt.Fprintf(&body, "    %s: pullRequest(number: $%s) { ...prFields }\n", it.prAlias, it.prAlias)
		}
		body.WriteString("  }\n")
	}
	query := "query(" + strings.Join(varDecls, ", ") + ") {\n" + body.String() + "}\n" + prFieldsFragment
	args = append(args, "-f", "query="+query)

	out, runErr := g.Run.Run(ctx, "gh", args...)
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	var ce *exec.CommandError
	if out == "" && runErr != nil && errors.As(runErr, &ce) {
		out = redact.Stdout(ce.Output)
	}

	nowFn := time.Now
	if g.Now != nil {
		nowFn = g.Now
	}
	stampedAt := nowFn()

	resolved := make([]bool, len(chunk))
	for i, bad := range invalid {
		if bad {
			resolved[i] = true
		}
	}

	if len(out) > 0 && len(out) <= maxGHOutput {
		var resp struct {
			Data   map[string]json.RawMessage `json:"data"`
			Errors []gqlBatchError            `json:"errors"`
		}
		if json.Unmarshal([]byte(out), &resp) == nil && len(resp.Data) > 0 {
			topLevelErr := false
			taintedRepo := map[string]bool{}
			taintedPR := map[string]bool{}
			for _, e := range resp.Errors {
				if len(e.Path) == 0 {
					topLevelErr = true
					break
				}
				rName, ok := e.Path[0].(string)
				if !ok || rName == "" {
					topLevelErr = true
					break
				}
				if len(e.Path) == 1 {
					taintedRepo[rName] = true
					continue
				}
				pName, ok := e.Path[1].(string)
				if !ok || pName == "" {
					taintedRepo[rName] = true
					continue
				}
				taintedPR[rName+"."+pName] = true
			}
			if !topLevelErr {
				for _, grp := range groups {
					if taintedRepo[grp.alias] {
						continue
					}
					rawRepo, ok := resp.Data[grp.alias]
					if !ok || string(rawRepo) == "null" {
						continue
					}
					var fields map[string]json.RawMessage
					var meta gqlRepoMeta
					if json.Unmarshal(rawRepo, &fields) != nil || json.Unmarshal(rawRepo, &meta) != nil {
						continue
					}
					for _, it := range grp.items {
						if taintedPR[grp.alias+"."+it.prAlias] {
							continue
						}
						rawPR, exists := fields[it.prAlias]
						if !exists {
							continue
						}
						if string(rawPR) == "null" && runErr == nil && len(resp.Errors) == 0 {
							// Clean response proving this PR number does not exist.
							resolved[it.slot] = true
							continue
						}
						var node gqlPRNode
						if string(rawPR) == "null" || json.Unmarshal(rawPR, &node) != nil {
							continue
						}
						s, err := parsePRNode(it.ref, meta, &node, viewer, g.Reviewers, stampedAt)
						if err == nil {
							results[it.slot] = &s
							resolved[it.slot] = true
						}
					}
				}
			}
		}
	}

	// Any PR not cleanly resolved from the batch response (because its repo or
	// PR alias errored in GraphQL, or the batch call failed outright) falls
	// back to an isolated per-PR Fetch so one bad PR never drops its neighbors.
	for slot, ref := range chunk {
		if resolved[slot] {
			continue
		}
		if ctx.Err() != nil {
			snaps, skipped := collectBatchResults(results, invalid)
			return snaps, skipped, ctx.Err()
		}
		s, err := g.Fetch(ctx, ref)
		if err == nil {
			results[slot] = &s
		}
		resolved[slot] = true
	}
	snaps, skipped := collectBatchResults(results, invalid)
	return snaps, skipped, ctx.Err()
}

func collectBatchResults(results []*PRState, invalid []bool) ([]PRState, int) {
	var snaps []PRState
	skipped := 0
	for i, s := range results {
		if invalid[i] || s == nil {
			skipped++
			continue
		}
		snaps = append(snaps, *s)
	}
	return snaps, skipped
}

// login is the authenticated gh login, read once.
func (g *GitHub) login(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.viewer != "" {
		return g.viewer, nil
	}
	out, err := g.Run.Run(ctx, "gh", "api", "graphql", "-f", "query=query { viewer { login } }")
	if err != nil {
		return "", ghFailure(ctx, "gh api graphql (viewer)")
	}
	var resp struct {
		Data struct {
			Viewer struct {
				Login string `json:"login"`
			} `json:"viewer"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(out), &resp) != nil || !loginRe.MatchString(resp.Data.Viewer.Login) {
		return "", errors.New("gh did not say which login it is using")
	}
	g.viewer = resp.Data.Viewer.Login
	return g.viewer, nil
}

func ghFailure(ctx context.Context, what string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s failed (run it by hand to see why)", what)
}

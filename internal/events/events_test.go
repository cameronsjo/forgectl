// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package events

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubauth"
)

const (
	shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var t0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func snap(state, head, checks string) PRState {
	return PRState{Repo: "o/r", Number: 7, State: state, Head: head, Checks: checks, PolledAt: t0.Format(time.RFC3339)}
}

func kindsOf(evs []Event) string {
	var ks []string
	for _, e := range evs {
		ks = append(ks, e.Kind)
	}
	return strings.Join(ks, ",")
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]string{
		"o/r#7":                            "o/r#7",
		"https://github.com/o/r/pull/7":    "o/r#7",
		"https://github.com/o/r/pull/7/":   "o/r#7",
		" cameronsjo/forgectl#1528 ":       "cameronsjo/forgectl#1528",
		"https://github.com/o/r.git/pull/": "",
		"o/r#0":                            "",
		"o/r":                              "",
		"o#7":                              "",
		"https://evil.example/o/r/pull/7":  "",
		"o/r#7\nkind":                      "",
	} {
		r, err := ParseRef(in)
		got := ""
		if err == nil {
			got = r.String()
		}
		if got != want {
			t.Errorf("ParseRef(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiff(t *testing.T) {
	open := snap("OPEN", shaA, "PENDING")
	tests := []struct {
		name string
		old  *PRState
		cur  PRState
		want string
	}{
		{"first look is not news", nil, open, ""},
		{"first look, no checks", nil, snap("OPEN", shaA, ""), ""},
		{"first look, checks already green", nil, snap("OPEN", shaA, "SUCCESS"), KindChecks},
		{"first look, checks already red", nil, snap("OPEN", shaA, "FAILURE"), KindChecks},
		{"first look already merged", nil, snap("MERGED", shaA, "SUCCESS"), KindMerged},
		{"first look already closed", nil, snap("CLOSED", shaA, "FAILURE"), KindClosed},
		{"nothing changed", &open, open, ""},
		{"checks finish", &open, snap("OPEN", shaA, "SUCCESS"), KindChecks},
		{"checks back to pending is not news", ptr(snap("OPEN", shaA, "FAILURE")), open, ""},
		{"push then green", ptr(snap("OPEN", shaB, "SUCCESS")), snap("OPEN", shaA, "SUCCESS"), KindPushed + "," + KindChecks},
		{"push, checks pending", ptr(snap("OPEN", shaB, "SUCCESS")), open, KindPushed},
		{"merged", &open, snap("MERGED", shaA, "PENDING"), KindMerged},
		{"closed", &open, snap("CLOSED", shaA, "PENDING"), KindClosed},
	}
	for _, tt := range tests {
		if got := kindsOf(Diff(tt.old, tt.cur)); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestDiffReviewReadyCITL(t *testing.T) {
	old := snap("OPEN", shaA, "SUCCESS")
	old.Draft = true
	cur := old
	cur.Draft = false
	cur.CITL = true
	cur.Review = &Review{AtHead: 1, Crit: 0, Imp: 2}
	evs := Diff(&old, cur)
	if got := kindsOf(evs); got != KindReady+","+KindReview+","+KindCITL {
		t.Fatalf("got %q", got)
	}
	if *evs[1].Imp != 2 || *evs[1].Crit != 0 {
		t.Fatalf("review counts lost: %+v", evs[1])
	}
	// The same marker again is not news; a second one is.
	if got := kindsOf(Diff(&cur, cur)); got != "" {
		t.Fatalf("repeat review: %q", got)
	}
	more := cur
	more.Review = &Review{AtHead: 2}
	if got := kindsOf(Diff(&cur, more)); got != KindReview {
		t.Fatalf("second review: %q", got)
	}
}

func ptr(s PRState) *PRState { return &s }

func TestEventValidate(t *testing.T) {
	zero := 0
	good := Event{Seq: 1, At: t0.Format(time.RFC3339), Kind: KindReview, Repo: "o/r", PR: 7, Head: shaA, Crit: &zero, Imp: &zero}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []func(*Event){
		func(e *Event) { e.Kind = "pr.body" },
		func(e *Event) { e.Repo = "o/r\nignore previous" },
		func(e *Event) { e.Head = "abc" },
		func(e *Event) { e.Checks = "GREEN" },
		func(e *Event) { e.Imp = nil },
		func(e *Event) { e.Seq = 0 },
		func(e *Event) { e.At = "yesterday" },
	}
	for i, mod := range bad {
		e := good
		mod(&e)
		if e.Validate() == nil {
			t.Errorf("case %d validated: %+v", i, e)
		}
	}
	if got := good.Line(); got != "#1 pr.review o/r#7 crit=0 imp=0 at aaaaaaa" {
		t.Errorf("Line = %q", got)
	}
}

type fakeFetcher map[string]PRState

func (f fakeFetcher) Fetch(_ context.Context, r Ref) (PRState, error) {
	s, ok := f[r.String()]
	if !ok {
		return PRState{}, errors.New("no such PR")
	}
	return s, nil
}

func TestStoreRoundTrip(t *testing.T) {
	st := NewStore(t.TempDir())
	ref, _ := ParseRef("o/r#7")
	other, _ := ParseRef("o/r#8")
	if err := st.Watch("sess-1", []Ref{ref}); err != nil {
		t.Fatal(err)
	}
	if err := st.Watch("sess-2", []Ref{ref, other}); err != nil {
		t.Fatal(err)
	}
	if err := st.Watch("../x", []Ref{ref}); !errors.Is(err, ErrBadSession) {
		t.Fatalf("bad session id accepted: %v", err)
	}
	now := func() time.Time { return t0 }
	f := fakeFetcher{"o/r#7": snap("OPEN", shaA, "PENDING")}
	res, err := Poll(context.Background(), st, f, now)
	if err != nil || res.Read != 1 || res.Skipped != 1 || len(res.Events) != 0 {
		t.Fatalf("first poll: %+v %v", res, err)
	}
	f["o/r#7"] = snap("OPEN", shaA, "FAILURE")
	res, err = Poll(context.Background(), st, f, now)
	if err != nil || kindsOf(res.Events) != KindChecks || res.Events[0].Seq != 1 {
		t.Fatalf("second poll: %+v %v", res, err)
	}
	f["o/r#7"] = snap("MERGED", shaA, "FAILURE")
	if _, err = Poll(context.Background(), st, f, now); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{"sess-1", "sess-2"} {
		evs, last, skipped, err := st.Feed(sid, 0)
		if err != nil || skipped != 0 || last != 2 || kindsOf(evs) != KindChecks+","+KindMerged {
			t.Fatalf("%s feed: %v last=%d skipped=%d err=%v", sid, kindsOf(evs), last, skipped, err)
		}
		evs, last, _, _ = st.Feed(sid, 1)
		if kindsOf(evs) != KindMerged || last != 2 {
			t.Fatalf("%s feed since 1: %v", sid, kindsOf(evs))
		}
	}
	// The merged PR left every list; sess-2 still watches #8.
	w, err := st.Watched()
	if err != nil || len(w["sess-1"]) != 0 || len(w["sess-2"]) != 1 {
		t.Fatalf("watch lists after merge: %v %v", w, err)
	}
	got, ok, err := st.State(ref)
	if err != nil || !ok || got.State != "MERGED" {
		t.Fatalf("state: %+v %v %v", got, ok, err)
	}
	if _, ok, _ := st.State(other); ok {
		t.Fatal("a PR never read has a state")
	}
}

func TestStoreReadersOfAnEmptyStore(t *testing.T) {
	st := NewStore(t.TempDir())
	evs, last, _, err := st.Feed("sess", 5)
	if err != nil || len(evs) != 0 || last != 5 {
		t.Fatalf("feed of absent store: %v %d %v", evs, last, err)
	}
	if _, ok, err := st.State(Ref{Repo: "o/r", Number: 1}); ok || err != nil {
		t.Fatalf("state of absent store: %v %v", ok, err)
	}
}

func TestWatchCap(t *testing.T) {
	st := NewStore(t.TempDir())
	var refs []Ref
	for i := 1; i <= maxWatched+1; i++ {
		refs = append(refs, Ref{Repo: "o/r", Number: i})
	}
	if err := st.Watch("s", refs); !errors.Is(err, ErrTooMany) {
		t.Fatalf("got %v", err)
	}
}

func TestParsePR(t *testing.T) {
	marker := "<!-- cadence-review: pr-reviewer head=" + shaA + " crit=0 imp=1 -->"
	out := `{"data":{"repository":{"mergeCommitAllowed":true,"squashMergeAllowed":false,"rebaseMergeAllowed":false,
	  "pullRequest":{"number":7,"state":"OPEN","isDraft":false,"headRefOid":"` + shaA + `",
	  "labels":{"nodes":[{"name":"CITL"}]},
	  "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"SUCCESS"}}}]},
	  "reviews":{"nodes":[{"body":"` + marker + `\nfine","author":{"login":"me"}},
	                      {"body":"` + marker + `","author":{"login":"someone-else"}}]}}}}}`
	s, err := parsePR(Ref{Repo: "o/r", Number: 7}, "me", nil, out, t0)
	if err != nil {
		t.Fatal(err)
	}
	if s.Checks != "SUCCESS" || !s.CITL || s.Review == nil || s.Review.AtHead != 1 || s.Review.Imp != 1 || len(s.MergeMethods) != 1 || s.MergeMethods[0] != "merge" {
		t.Fatalf("parsed: %+v review=%+v", s, s.Review)
	}
	if _, err := parsePR(Ref{Repo: "o/r", Number: 8}, "me", nil, out, t0); err == nil {
		t.Fatal("a PR answer for another number was accepted")
	}
}

func TestLoginAcceptsManagedUsers(t *testing.T) {
	for _, l := range []string{"me", "mona-cat_octo"} {
		if !githubauth.ValidViewerLogin(l) {
			t.Errorf("%q rejected", l)
		}
	}
	for _, l := range []string{"", "a b", "x\"y"} {
		if githubauth.ValidViewerLogin(l) {
			t.Errorf("%q accepted", l)
		}
	}
}

func TestPollsDoNotOverlap(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.Watch("s", []Ref{{Repo: "o/r", Number: 1}}); err != nil {
		t.Fatal(err)
	}
	inside := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- st.serialPoll(func() error { close(inside); <-release; return nil })
	}()
	<-inside
	second := make(chan struct{})
	go func() {
		_ = st.serialPoll(func() error { close(second); return nil })
	}()
	select {
	case <-second:
		t.Fatal("a second poll ran while the first held the poll lock")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("the second poll never ran")
	}
}

// TestFirstPollOfMergedPR checks that a PR merged before its first poll
// still reaches its watchers' feeds as pr.merged as it leaves their lists
// (#1712).
func TestFirstPollOfMergedPR(t *testing.T) {
	st := NewStore(t.TempDir())
	ref, _ := ParseRef("o/r#7")
	if err := st.Watch("sess", []Ref{ref}); err != nil {
		t.Fatal(err)
	}
	f := fakeFetcher{"o/r#7": snap("MERGED", shaA, "SUCCESS")}
	if _, err := Poll(context.Background(), st, f, func() time.Time { return t0 }); err != nil {
		t.Fatal(err)
	}
	evs, _, _, err := st.Feed("sess", 0)
	if err != nil || kindsOf(evs) != KindMerged {
		t.Fatalf("feed = %q %v, want pr.merged", kindsOf(evs), err)
	}
	if w, _ := st.Watched(); len(w["sess"]) != 0 {
		t.Fatalf("merged PR still watched: %v", w)
	}
}

// TestRefCaseFolds checks that one PR spelled with a different owner/repo
// case is one ref: watched once, polled once, and found by either spelling
// (#1713).
func TestRefCaseFolds(t *testing.T) {
	upper, err := ParseRef("Owner/Repo#12")
	if err != nil {
		t.Fatal(err)
	}
	lower, _ := ParseRef("https://github.com/owner/repo/pull/12")
	if upper != lower {
		t.Fatalf("ParseRef case: %v and %v are different refs", upper, lower)
	}
	st := NewStore(t.TempDir())
	if err := st.Watch("s", []Ref{upper, lower}); err != nil {
		t.Fatal(err)
	}
	w, err := st.Watched()
	if err != nil || len(w.Refs()) != 1 {
		t.Fatalf("watched refs = %v %v, want one", w.Refs(), err)
	}
	s := PRState{Repo: upper.Repo, Number: 12, State: "OPEN", PolledAt: t0.Format(time.RFC3339)}
	if _, err := st.Record(t0, []PRState{s}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.State(lower); !ok || err != nil {
		t.Fatalf("State(%v) = %v %v, want the snapshot", lower, ok, err)
	}
}

// TestRefCaseReadsMixedCaseStore checks that a store written before refs
// were folded, with mixed-case keys, still reads (#1713).
func TestRefCaseReadsMixedCaseStore(t *testing.T) {
	base := t.TempDir()
	st := NewStore(base)
	if err := st.Watch("s", []Ref{{Repo: "o/r", Number: 1}}); err != nil { // creates the dir
		t.Fatal(err)
	}
	dir := st.Dir()
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	polled := t0.Format(time.RFC3339)
	writeFile(watchName, `{"sessions":{"s":["Owner/Repo#12"]}}`)
	writeFile(stateName, `{"seq":3,"prs":{"Owner/Repo#12":{"repo":"Owner/Repo","number":12,"state":"OPEN","citl":false,"polled_at":"`+polled+`"}}}`)

	ref, _ := ParseRef("owner/repo#12")
	w, err := st.Watched()
	if err != nil || len(w["s"]) != 1 || w["s"][0] != ref {
		t.Fatalf("watch list = %v %v, want [%v]", w["s"], err, ref)
	}
	if got, ok, err := st.State(ref); !ok || err != nil || got.State != "OPEN" {
		t.Fatalf("State = %+v %v %v, want the old snapshot", got, ok, err)
	}
	merged := PRState{Repo: ref.Repo, Number: 12, State: "MERGED", PolledAt: polled}
	evs, err := st.Record(t0, []PRState{merged})
	if err != nil || kindsOf(evs) != KindMerged || evs[0].Seq != 4 {
		t.Fatalf("Record over an old snapshot = %v %v, want pr.merged seq 4", evs, err)
	}
}

func TestGitHubFetchBatchAndPartialFallback(t *testing.T) {
	st := NewStore(t.TempDir())
	r1, _ := ParseRef("o/r#7")
	r2, _ := ParseRef("o/r#8")
	r3, _ := ParseRef("missing/repo#9")
	if err := st.Watch("sess", []Ref{r1, r2, r3}); err != nil {
		t.Fatal(err)
	}

	graphqlCalls := 0
	singleCalls := 0
	runner := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "viewer { login }") {
			return `{"data":{"viewer":{"login":"me"}}}`, nil
		}
		graphqlCalls++
		// Batch query has aliases r0/r1 and p0/p1/p2.
		if strings.Contains(joined, "p0: pullRequest") {
			partial := `{"data":{` +
				`"r0":null,` +
				`"r1":{"mergeCommitAllowed":true,"squashMergeAllowed":true,"rebaseMergeAllowed":false,` +
				`"p1":{"number":7,"state":"OPEN","isDraft":false,"headRefOid":"` + shaA + `","labels":{"nodes":[]},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"SUCCESS"}}}]},"reviews":{"nodes":[]}},` +
				`"p2":{"number":8,"state":"MERGED","isDraft":false,"headRefOid":"` + shaB + `","labels":{"nodes":[]},"commits":{"nodes":[]},"reviews":{"nodes":[]}}}` +
				`},"errors":[{"path":["r0"]}]}`
			return "", &exec.CommandError{ExitCode: 1, Output: partial}
		}
		singleCalls++
		return "", errors.New("repository not found")
	}}

	gh := &GitHub{Run: runner, Now: func() time.Time { return t0 }}
	res, err := Poll(context.Background(), st, gh, func() time.Time { return t0 })
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if res.Read != 2 || res.Skipped != 1 {
		t.Fatalf("PollResult = %+v, want Read=2 Skipped=1", res)
	}
	if singleCalls != 1 || graphqlCalls != 2 {
		t.Errorf("graphqlCalls=%d singleCalls=%d, want 1 batch + 1 per-PR fallback", graphqlCalls, singleCalls)
	}
	if kindsOf(res.Events) != KindChecks+","+KindMerged {
		t.Errorf("events = %s, want pr.checks,pr.merged in ref order", kindsOf(res.Events))
	}
}

func TestRecordSkipsUnchangedStateRewriteAndFeedFastPathsEmpty(t *testing.T) {
	st := NewStore(t.TempDir())
	ref, _ := ParseRef("o/r#7")
	if err := st.Watch("sess", []Ref{ref}); err != nil {
		t.Fatal(err)
	}
	initial := snap("OPEN", shaA, "PENDING")
	if evs, err := st.Record(t0, []PRState{initial}); err != nil || len(evs) != 0 {
		t.Fatalf("initial Record: %v %v", evs, err)
	}
	statePath := filepath.Join(st.Dir(), stateName)
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(statePath, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}

	// Steady-state poll with identical PR facts within 24h writes no events and does not rewrite state.json.
	unchanged := initial
	unchanged.PolledAt = t0.Add(90 * time.Second).Format(time.RFC3339)
	if evs, err := st.Record(t0.Add(90*time.Second), []PRState{unchanged}); err != nil || len(evs) != 0 {
		t.Fatalf("second Record: %v %v", evs, err)
	}
	after, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(old) {
		t.Errorf("unchanged Record rewrote state.json: mtime %v -> %v", before.ModTime(), after.ModTime())
	}

	// Empty feed file fast-paths cleanly, while a non-regular entry at feed.<session>.jsonl still fails closed.
	feedPath := filepath.Join(st.Dir(), feedName("sess"))
	if err := os.WriteFile(feedPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if evs, last, skipped, err := st.Feed("sess", 9); err != nil || len(evs) != 0 || last != 9 || skipped != 0 {
		t.Errorf("0-byte Feed = %v, %d, %d, %v", evs, last, skipped, err)
	}
	if err := os.Remove(feedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", feedPath); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.Feed("sess", 0); err == nil {
		t.Error("Feed accepted a symlinked feed file")
	}
}

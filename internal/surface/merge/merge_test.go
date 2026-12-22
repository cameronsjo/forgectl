package merge

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// Fixtures (testdata) are live, read-only captures from cameronsjo/forgectl
// on 2026-10-09: #1204 (a merged worker PR on worker/gh1175-forgectl), #1203
// (cadence-review markers at head d2a35ddc and earlier heads), and the #1207
// checks. They were captured with queries that are supersets of today's
// DiscoverQuery, PRQuery and ChecksQuery in decode.go. They are trimmed to
// keep them small: review bodies are cut to their first line.
// discover_synthetic_fork.json is the #1204 discovery with three PRs added
// on the same head name that the filter must drop.

const (
	head1204   = "3afe70e8bff88488d3aebd691ffb943829bf676c"
	base1204   = "a398e7258d0a755b14f2599afb277b7b8132b86e"
	head1203   = "d2a35ddc18851d85be5493211c3103b928ada66a"
	operatorID = 4084915
	forgectlID = 1252924951
)

// launched1204 is a start time before #1204 was created (16:05:34Z), so the
// fixture PR belongs to the row's launch.
var launched1204 = time.Date(2026, 10, 9, 16, 0, 0, 0, time.UTC)

func TestParseMarker(t *testing.T) {
	good := "<!-- cadence-review: polish head=" + head1204 + " crit=0 imp=12 -->"
	m, ok := ParseMarker(good + "\nbody")
	if !ok || m != (Marker{Reviewer: "polish", Head: head1204, Crit: 0, Imp: 12}) {
		t.Fatalf("%+v %v", m, ok)
	}
	for name, line := range map[string]string{
		"BOM":             "\uFEFF" + good,
		"leading space":   " " + good,
		"uppercase hex":   strings.Replace(good, head1204, strings.ToUpper(head1204), 1),
		"crit=01":         strings.Replace(good, "crit=0", "crit=01", 1),
		"imp=10000":       strings.Replace(good, "imp=12", "imp=10000", 1),
		"short head":      strings.Replace(good, head1204, head1204[:39], 1),
		"reviewer caps":   strings.Replace(good, "polish", "Polish", 1),
		"reviewer long":   strings.Replace(good, "polish", strings.Repeat("a", 41), 1),
		"carriage return": good + "\r",
		"no close":        strings.TrimSuffix(good, " -->"),
	} {
		if _, ok := ParseMarker(line); ok {
			t.Errorf("%s parsed: %q", name, line)
		}
	}
}

// The markers in the live #1203 reviews parse, and its four first-format ones
// ("cadence-review: security ...", no HTML comment) do not.
func TestParseMarkerLive1203(t *testing.T) {
	pr, err := DecodePR(readFixture(t, "pr_1203.json"))
	if err != nil || pr.PR.HeadRefOid != head1203 {
		t.Fatalf("pr_1203: head %s, %v", pr.PR.HeadRefOid, err)
	}
	atHead, old := []string{}, 0
	for _, r := range pr.Reviews {
		m, ok := ParseMarker(r.Body)
		switch {
		case !ok && strings.HasPrefix(r.Body, "cadence-review:"):
			old++
		case ok && m.Head == head1203:
			atHead = append(atHead, m.Reviewer)
		}
	}
	if old != 4 || !slices.Contains(atHead, "cadence-forge-security-reviewer") || !slices.Contains(atHead, "chief-of-staff") || slices.Contains(atHead, "polish") {
		t.Fatalf("%d first-format markers, reviewers at the head %q", old, atHead)
	}
}

// The live #1207 capture carries its ci.yml runs with their event.
func TestDecodeChecksLive1207(t *testing.T) {
	c, err := DecodeChecks(readFixture(t, "checks_1207.json"), "79c4c7f3905c8d92136b7933bed94eaa0788118f")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range c.Runs {
		if r.HasWorkflowRun && r.WorkflowPath == "/cameronsjo/forgectl/actions/workflows/ci.yml" && r.Event == "pull_request" && r.Conclusion != "" {
			n++
		}
	}
	if n < 3 {
		t.Fatalf("%d ci.yml runs in the capture, expected build-test, lint and macos-test at least", n)
	}
}

func TestSelectPR(t *testing.T) {
	d, err := DecodeDiscovery(readFixture(t, "discover_1204.json"))
	if err != nil || d.ViewerID != operatorID || d.Repository.DatabaseID != forgectlID {
		t.Fatalf("discover_1204: %+v, %v", d, err)
	}
	c, err := SelectPR(d, "worker/gh1175-forgectl", launched1204)
	if err != nil || c.Number != 1204 || c.State != "MERGED" {
		t.Fatalf("select: %+v, %v", c, err)
	}
	if _, err := SelectPR(d, "worker/other", launched1204); !errors.Is(err, ErrNoPR) {
		t.Fatalf("other branch: %v", err)
	}
	syn, err := DecodeDiscovery(readFixture(t, "discover_synthetic_fork.json"))
	if err != nil || len(syn.Candidates) != 4 {
		t.Fatalf("synthetic: %+v, %v", syn, err)
	}
	// Three open PRs on the same head name (a fork, another author, a bot)
	// are dropped before ordering, so the operator's merged #1204 is the one.
	if c, err := SelectPR(syn, "worker/gh1175-forgectl", launched1204); err != nil || c.Number != 1204 {
		t.Fatalf("synthetic fork: %+v, %v", c, err)
	}
	two := syn
	two.Candidates = slices.Clone(syn.Candidates)
	extra := two.Candidates[3]
	extra.Number, extra.State = 9100, "OPEN"
	first := two.Candidates[3]
	first.State = "OPEN"
	two.Candidates = append(two.Candidates, extra, first)
	if _, err := SelectPR(two, "worker/gh1175-forgectl", launched1204); !errors.Is(err, ErrAmbiguousPR) {
		t.Fatalf("two open: %v", err)
	}
	one := syn
	one.Candidates = []Candidate{extra}
	if c, err := SelectPR(one, "worker/gh1175-forgectl", launched1204); err != nil || c.Number != 9100 {
		t.Fatalf("one open: %+v, %v", c, err)
	}
}

// TestSelectPRBindsToLaunch pins that a PR created before the ledger row's
// started_at is an earlier launch's under the same name and is never picked,
// and that a PR SelectPR cannot date refuses the read.
func TestSelectPRBindsToLaunch(t *testing.T) {
	d, err := DecodeDiscovery(readFixture(t, "discover_1204.json"))
	if err != nil {
		t.Fatal(err)
	}
	const branch = "worker/gh1175-forgectl"
	created := time.Date(2026, 10, 9, 16, 5, 34, 0, time.UTC)
	if _, err := SelectPR(d, branch, created.Add(time.Second)); !errors.Is(err, ErrNoPR) {
		t.Fatalf("a merged PR from before the launch: %v, want ErrNoPR", err)
	}
	if c, err := SelectPR(d, branch, created); err != nil || c.Number != 1204 {
		t.Fatalf("a PR created at the launch's start: %+v, %v", c, err)
	}
	// An earlier launch's open PR does not hide this launch's merged one.
	mixed := d
	old := d.Candidates[0]
	old.Number, old.State, old.CreatedAt = 1100, "OPEN", "2026-09-01T00:00:00Z"
	mixed.Candidates = append([]Candidate{old}, d.Candidates...)
	if c, err := SelectPR(mixed, branch, launched1204); err != nil || c.Number != 1204 {
		t.Fatalf("an old open PR beside this launch's merged one: %+v, %v", c, err)
	}
	for name, at := range map[string]string{"missing": "", "unparseable": "yesterday"} {
		bad := d
		c := d.Candidates[0]
		c.CreatedAt = at
		bad.Candidates = []Candidate{c}
		if _, err := SelectPR(bad, branch, launched1204); !errors.Is(err, ErrUnboundPR) {
			t.Errorf("%s createdAt: %v, want ErrUnboundPR", name, err)
		}
	}
	if _, err := SelectPR(d, branch, time.Time{}); !errors.Is(err, ErrUnboundPR) {
		t.Fatalf("no start time: %v, want ErrUnboundPR", err)
	}
}

func TestDecodersRefuse(t *testing.T) {
	pr := string(readFixture(t, "pr_1204.json"))
	for name, body := range map[string]string{
		"reviews page": strings.Replace(pr, `"reviews": {
     "pageInfo": {
      "hasNextPage": false`, `"reviews": {
     "pageInfo": {
      "hasNextPage": true`, 1),
		"graphql error": `{"data":null,"errors":[{"message":"rate limited"}]}`,
		"no data":       `{}`,
	} {
		if body == pr {
			t.Fatalf("%s: the fixture edit did not apply", name)
		}
		if _, err := DecodePR([]byte(body)); !errors.Is(err, ErrResponse) {
			t.Errorf("%s: %v", name, err)
		}
	}
	checks := string(readFixture(t, "checks_1204.json"))
	if _, err := DecodeChecks([]byte(checks), base1204); !errors.Is(err, ErrResponse) {
		t.Errorf("checks for another commit: %v", err)
	}
	if _, err := DecodeChecks([]byte(strings.Replace(checks, `"hasNextPage": false`, `"hasNextPage": true`, 1)), head1204); !errors.Is(err, ErrResponse) {
		t.Errorf("checks page: %v", err)
	}
	disc := string(readFixture(t, "discover_1204.json"))
	if _, err := DecodeDiscovery([]byte(strings.Replace(disc, `"hasNextPage": false`, `"hasNextPage": true`, 1))); !errors.Is(err, ErrResponse) {
		t.Errorf("discovery page: %v", err)
	}
}

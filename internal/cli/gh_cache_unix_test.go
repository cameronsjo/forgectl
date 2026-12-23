//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/projects"
	"github.com/cameronsjo/forgectl/internal/status"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// cachedGH is a signed-in gh whose GitHub reads can be made to fail. reads
// counts only the calls that reach GitHub.
type cachedGH struct {
	down  atomic.Bool
	reads atomic.Int32
}

const ghDownStderr = "error connecting to api.github.com: token ghp_SECRETVALUE"

func (g *cachedGH) runner(t *testing.T) *exec.FakeRunner {
	t.Helper()
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		argv := strings.Join(args, " ")
		switch {
		case name != "gh":
			return "", nil
		case strings.HasPrefix(argv, "config get user"):
			return "octo", nil
		}
		g.reads.Add(1)
		if g.down.Load() {
			return "", &exec.CommandError{Name: "gh", Stderr: ghDownStderr, ExitCode: 1}
		}
		switch {
		case strings.HasPrefix(argv, "search prs"):
			return "[" + prSearchRow("cameronsjo/forgectl", 42) + "]", nil
		case strings.HasPrefix(argv, "api user"):
			return "octo", nil
		case strings.HasPrefix(argv, "repo list"):
			return `[{"name":"hearth","sshUrl":"git@github.com:octo/hearth.git","isPrivate":true}]`, nil
		}
		t.Errorf("unexpected gh call: %s", argv)
		return "", nil
	}}
}

func runCachedCmd(t *testing.T, cmd *cobra.Command, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd.SilenceUsage = true // as the root command does
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err = cmd.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

// Each command below is built afresh for every run, as separate forgectl
// processes would be, over one cache directory.
func TestDash_SharesItsReadsAndKeepsThemWhenGitHubFails(t *testing.T) {
	g := &cachedGH{}
	run := g.runner(t)
	base := filepath.Join(t.TempDir(), "forgectl")
	dash := func(args ...string) (string, string, error) {
		client := pr.New(run, pr.WithSessionsDir(t.TempDir()), pr.WithDashCache(ghcache.New(base)))
		return runCachedCmd(t, newPrDashCmdForClient(client, filepath.Join(t.TempDir(), "r.json"), theme.Theme{}), args...)
	}

	for range 2 {
		if _, _, err := dash("--json"); err != nil {
			t.Fatal(err)
		}
	}
	if got := g.reads.Load(); got != 2 {
		t.Errorf("two dashboards made %d GitHub reads, want the 2 of one", got)
	}

	g.down.Store(true)
	out, errOut, err := dash("--json", "--refresh")
	if ExitCode(err) != 1 {
		t.Fatalf("dash with both queries failed = %v, want exit 1 after the document", err)
	}
	var doc prDashJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.AwaitingYou) != 1 || len(doc.YourOpen) != 1 {
		t.Errorf("sections = %d and %d rows, want the earlier 1 and 1", len(doc.AwaitingYou), len(doc.YourOpen))
	}
	f := doc.Freshness.YourOpen
	if f.FetchedAt == nil || !f.Stale || f.LastError == nil || f.LastError.Cause != "unreachable" {
		t.Errorf("freshness = %+v, want a date, stale, unreachable", f)
	}
	if !regexp.MustCompile(`note: awaiting-you: refresh failed \(could not reach github\.com.*\); showing data as of \d\d:\d\d`).MatchString(errOut) {
		t.Errorf("stderr does not say why and how old: %s", errOut)
	}

	out, errOut, err = dash()
	if ExitCode(err) != 1 || !regexp.MustCompile(`awaiting your review.* \(as of \d\d:\d\d, stale\)`).MatchString(out) {
		t.Errorf("text view = %v\n%s\n%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, "SECRETVALUE") {
		t.Error("gh's stderr was rendered")
	}
}

func TestDash_WithNoEarlierResultStillFails(t *testing.T) {
	g := &cachedGH{}
	g.down.Store(true)
	client := pr.New(g.runner(t), pr.WithSessionsDir(t.TempDir()), pr.WithDashCache(ghcache.New(filepath.Join(t.TempDir(), "forgectl"))))
	out, errOut, err := runCachedCmd(t, newPrDashCmdForClient(client, filepath.Join(t.TempDir(), "r.json"), theme.Theme{}))
	if err == nil || strings.Contains(errOut, "0 open PRs") || strings.Contains(out, "as of") {
		t.Fatalf("err = %v, want a failure with no count and no date\n%s\n%s", err, out, errOut)
	}
}

// The picker and the reviewed-store prune act on PRs, so it never reads the
// dashboard's saved rows.
func TestPRs_NeverReadsTheCache(t *testing.T) {
	g := &cachedGH{}
	client := pr.New(g.runner(t), pr.WithSessionsDir(t.TempDir()), pr.WithDashCache(ghcache.New(filepath.Join(t.TempDir(), "forgectl"))))
	if _, _, err := client.Dash(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := g.reads.Load()
	if _, _, err := client.PRs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := g.reads.Load() - before; got != prQueryCount {
		t.Errorf("PRs made %d GitHub reads, want all %d", got, prQueryCount)
	}
}

func TestProjectsList_SharesItsReadsAndKeepsThemWhenGitHubFails(t *testing.T) {
	t.Setenv("PROJECTS_DIR", t.TempDir())
	g := &cachedGH{}
	run := g.runner(t)
	base := filepath.Join(t.TempDir(), "forgectl")
	client := func() *projects.Client {
		return projects.New(run, projects.WithListCache(ghcache.New(base)))
	}
	list := func(args ...string) (string, string, error) {
		return runCachedCmd(t, newProjectsListCmd(client()), args...)
	}

	_, errOut, err := list()
	if err != nil || !regexp.MustCompile(`GitHub rows as of \d\d:\d\d\n`).MatchString(errOut) {
		t.Fatalf("list = %v\n%s", err, errOut)
	}
	out, errOut, err := list("--json")
	if err != nil || !strings.Contains(out, `"hearth"`) || strings.Contains(errOut, "as of") {
		t.Fatalf("list --json = %v\n%s\n%s", err, out, errOut)
	}
	if got := g.reads.Load(); got != 2 {
		t.Errorf("two lists made %d GitHub reads, want the 2 of one", got)
	}

	g.down.Store(true)
	out, errOut, err = list("--json", "--limit", "0", "--refresh", "--strict")
	if ExitCode(err) != 1 {
		t.Errorf("--strict on a stale listing = %v, want exit 1", err)
	}
	var doc struct {
		Total  int
		GitHub ghFreshnessJSON
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Total != 1 || !doc.GitHub.Stale || doc.GitHub.LastError == nil || doc.GitHub.FetchedAt == nil {
		t.Errorf("document = %+v, want the earlier row, dated and stale", doc)
	}
	if !strings.Contains(errOut, "github(octo): refresh failed (could not reach github.com") {
		t.Errorf("stderr does not say why: %s", errOut)
	}

	// pick, clone and worktree act on a row, so they ask GitHub.
	before := g.reads.Load()
	if _, _, err := client().Inventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.reads.Load() == before {
		t.Error("Inventory was served from the cache")
	}
}

// The bare --json array cannot say its rows are stale, so it does not print
// them silently while another process holds the entry's lock to refetch them.
func TestProjectsList_BareJSONIsNeverSilentlyStale(t *testing.T) {
	t.Setenv("PROJECTS_DIR", t.TempDir())
	g := &cachedGH{}
	run := g.runner(t)
	base := filepath.Join(t.TempDir(), "forgectl")
	list := func(ctx context.Context, args ...string) (stdout, stderr string, err error) {
		var out, errOut bytes.Buffer
		cmd := newProjectsListCmd(projects.New(run, projects.WithListCache(ghcache.New(base)), projects.WithGitHubOwners([]string{"octo"})))
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		err = cmd.ExecuteContext(ctx)
		return out.String(), errOut.String(), err
	}
	if _, _, err := list(t.Context(), "--json"); err != nil {
		t.Fatal(err)
	}

	entries, err := filepath.Glob(filepath.Join(base, "gh", "repos-*.json"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v; want one", entries, err)
	}
	b, err := os.ReadFile(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	var entry map[string]any
	if err := json.Unmarshal(b, &entry); err != nil {
		t.Fatal(err)
	}
	entry["fetched_at"] = time.Now().UTC().Add(-22 * 24 * time.Hour)
	if b, err = json.Marshal(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entries[0], b, 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(strings.TrimSuffix(entries[0], ".json")+".lock", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // releasing it twice is harmless
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	// The object form says stale itself, so it still answers at once.
	out, errOut, err := list(t.Context(), "--json", "--limit", "0", "--strict")
	if err != nil || !strings.Contains(out, `"stale": true`) {
		t.Errorf("--limit 0 = %v\n%s\n%s", err, out, errOut)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	out, errOut, err = list(ctx, "--json", "--strict")
	if ExitCode(err) != 1 || !strings.Contains(out, `"hearth"`) ||
		!regexp.MustCompile(`github\(octo\): refresh failed \(.*\); showing data as of \d{4}-`).MatchString(errOut) {
		t.Errorf("stale rows after the wait = %v, want exit 1, the rows and a dated note\n%s\n%s", err, out, errOut)
	}

	before := g.reads.Load()
	time.AfterFunc(200*time.Millisecond, func() { _ = lock.Close() })
	out, errOut, err = list(t.Context(), "--json", "--strict")
	if err != nil || !strings.Contains(out, `"hearth"`) || strings.Contains(errOut, "showing data") {
		t.Errorf("list once the lock is free = %v\n%s\n%s", err, out, errOut)
	}
	if got := g.reads.Load() - before; got != 1 {
		t.Errorf("list made %d GitHub reads, want 1 for current rows", got)
	}
}

func TestStatus_RefreshAndTheCockpitsKeysAskGitHub(t *testing.T) {
	var asked []string
	src := okStatusSources()
	source := func(name string) status.Source[prDashJSON] {
		return func(context.Context) (prDashJSON, []string, error) {
			asked = append(asked, name)
			return prDashJSON{}, nil, nil
		}
	}
	src.PRs, src.PRsRefresh = source("saved"), source("github")

	for _, args := range [][]string{{"--json"}, {"--json", "--refresh"}} {
		if _, _, err := runStatus(t, src, args...); err != nil {
			t.Fatal(err)
		}
	}
	load := statusCockpitSources(src, time.Minute)[statusIdxPRs].Load
	for range 3 {
		_, done := load(t.Context())
		<-done
	}
	if got := strings.Join(asked, " "); got != "saved github saved github github" {
		t.Errorf("sources asked = %s", got)
	}
}

func TestStatusPRs_ShowTheirAgeAndTheCause(t *testing.T) {
	at := time.Now()
	src := okStatusSources()
	src.PRs = func(context.Context) (prDashJSON, []string, error) {
		f := ghFreshnessJSON{FetchedAt: &at, Stale: true}
		return prDashJSON{Freshness: prDashFreshnessJSON{AwaitingYou: f, YourOpen: f}},
			[]string{"your-open: refresh failed (github.com rate limit reached; retry in a few minutes); showing data as of 14:02"}, nil
	}
	out, _, err := runStatus(t, src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1 problem: prs (github.com rate limit reached)\n", "0 open by you (as of " + at.Format("15:04") + ", stale)"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

func TestStatusPRs_AListThatNeverLoadedHasNoCount(t *testing.T) {
	at := time.Now()
	head := statusPRsHeadline(prDashJSON{Freshness: prDashFreshnessJSON{
		AwaitingYou: ghFreshnessJSON{Stale: true, LastError: &ghLastErrorJSON{Cause: "unreachable"}},
		YourOpen:    ghFreshnessJSON{FetchedAt: &at},
	}})
	want := "0 active review(s), awaiting you not loaded, 0 open by you (as of " + at.Format("15:04") + ", stale)"
	if head != want {
		t.Errorf("headline = %q, want %q", head, want)
	}
}

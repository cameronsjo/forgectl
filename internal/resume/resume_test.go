package resume

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// fixture is a throwaway ~/.claude plus a forgectl state directory.
type fixture struct {
	t     *testing.T
	Paths Paths
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	p := Paths{
		ClaudeHome: filepath.Join(root, ".claude"),
		StoreDir:   filepath.Join(root, "forgectl", "resume-sessions"),
	}
	for _, d := range []string{p.projectsDir(), p.registryDir(), p.StoreDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	return &fixture{t: t, Paths: p}
}

// write puts arbitrary content at a path under the fixture, creating parents.
func (f *fixture) write(path, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatalf("write %s: %v", path, err)
	}
}

// history appends one prompt record to history.jsonl.
func (f *fixture) history(id, cwd, display string, at time.Time) {
	f.t.Helper()
	rec, err := json.Marshal(historyRecord{
		Display: display, Timestamp: at.UnixMilli(), Project: cwd, SessionID: id,
	})
	if err != nil {
		f.t.Fatalf("marshal history: %v", err)
	}
	path := f.Paths.historyPath()
	fh, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatalf("open history: %v", err)
	}
	defer func() { _ = fh.Close() }()
	if _, err := fh.Write(append(rec, '\n')); err != nil {
		f.t.Fatalf("append history: %v", err)
	}
}

// registryFile writes one ~/.claude/sessions/<pid>.json.
func (f *fixture) registryFile(pid int, id, cwd, name string) {
	f.t.Helper()
	body, err := json.Marshal(RegistryEntry{
		Pid: pid, SessionID: id, Cwd: cwd, Name: name,
		Version: "2.1.220", Kind: "interactive", Status: "idle",
		UpdatedAt: time.Now().UnixMilli(),
	})
	if err != nil {
		f.t.Fatalf("marshal registry: %v", err)
	}
	f.write(filepath.Join(f.Paths.registryDir(), itoa(pid)+".json"), string(body))
}

// transcript writes a per-project transcript carrying a branch and a title.
func (f *fixture) transcript(id, cwd, branch, title string) {
	f.t.Helper()
	lines := []string{
		`{"type":"user","gitBranch":"` + branch + `","cwd":"` + cwd + `"}`,
		`{"type":"ai-title","aiTitle":"` + title + `","sessionId":"` + id + `"}`,
	}
	f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"),
		strings.Join(lines, "\n")+"\n")
}

// pinPids forces the liveness probe to a fixed verdict per pid for one test.
func pinPids(t *testing.T, alive map[int]bool) {
	t.Helper()
	prev := pidAlive
	pidAlive = func(pid int) bool { return alive[pid] }
	t.Cleanup(func() { pidAlive = prev })
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func firstID(s []Session) string {
	if len(s) == 0 {
		return ""
	}
	return s[0].ID
}

// TestScan_OrdersByLastActive pins the picker's single most important
// property: the session you were just in is the first row.
func TestScan_OrdersByLastActive(t *testing.T) {
	f := newFixture(t)
	base := time.Now().Add(-72 * time.Hour)
	f.history("aaaaaaaa-0000-0000-0000-000000000001", "/repo/old", "oldest", base)
	f.history("aaaaaaaa-0000-0000-0000-000000000002", "/repo/mid", "middle", base.Add(24*time.Hour))
	f.history("aaaaaaaa-0000-0000-0000-000000000003", "/repo/new", "newest", base.Add(48*time.Hour))

	got, err := Scan(f.Paths, Opts{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	want := []string{"/repo/new", "/repo/mid", "/repo/old"}
	if len(got) != len(want) {
		t.Fatalf("Scan returned %d sessions, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Cwd != w {
			t.Errorf("row %d cwd = %q, want %q", i, got[i].Cwd, w)
		}
	}
	if got[0].Repo != "new" {
		t.Errorf("Repo = %q, want %q (filepath.Base of the cwd)", got[0].Repo, "new")
	}
	if got[0].LastPrompt != "newest" {
		t.Errorf("LastPrompt = %q, want %q", got[0].LastPrompt, "newest")
	}
}

// TestScan_NamePrecedence walks the four name sources from lowest to highest,
// asserting each one displaces the one below it.
func TestScan_NamePrecedence(t *testing.T) {
	const id = "bbbbbbbb-0000-0000-0000-000000000001"
	cwd := t.TempDir()

	t.Run("lane is the floor", func(t *testing.T) {
		f := newFixture(t)
		f.history(id, cwd, "prompt", time.Now())
		f.write(filepath.Join(cwd, ".claude", "sessions", "lane.json"),
			`{"name":"lane-name","session_id":"`+id+`"}`)
		assertName(t, f, id, "lane-name", NameFromLane)
	})

	t.Run("ai-title beats lane", func(t *testing.T) {
		f := newFixture(t)
		f.history(id, cwd, "prompt", time.Now())
		f.write(filepath.Join(cwd, ".claude", "sessions", "lane.json"),
			`{"name":"lane-name","session_id":"`+id+`"}`)
		f.transcript(id, cwd, "main", "ai-title-name")
		assertName(t, f, id, "ai-title-name", NameFromAITitle)
	})

	t.Run("custom-title beats ai-title", func(t *testing.T) {
		f := newFixture(t)
		f.history(id, cwd, "prompt", time.Now())
		lines := []string{
			`{"type":"user","gitBranch":"main","cwd":"` + cwd + `"}`,
			`{"type":"ai-title","aiTitle":"ai-title-name","sessionId":"` + id + `"}`,
			`{"type":"custom-title","customTitle":"first-custom","sessionId":"` + id + `"}`,
			`{"type":"custom-title","customTitle":"latest-custom","sessionId":"` + id + `"}`,
			`{"type":"ai-title","aiTitle":"later-ai-title","sessionId":"` + id + `"}`,
		}
		f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"),
			strings.Join(lines, "\n")+"\n")
		assertName(t, f, id, "latest-custom", NameFromCustomTitle)
	})

	t.Run("registry rename beats custom-title and ai-title", func(t *testing.T) {
		f := newFixture(t)
		pinPids(t, map[int]bool{4242: false})
		f.history(id, cwd, "prompt", time.Now())
		lines := []string{
			`{"type":"user","gitBranch":"main","cwd":"` + cwd + `"}`,
			`{"type":"custom-title","customTitle":"custom-name","sessionId":"` + id + `"}`,
			`{"type":"ai-title","aiTitle":"ai-title-name","sessionId":"` + id + `"}`,
		}
		f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"),
			strings.Join(lines, "\n")+"\n")
		f.registryFile(4242, id, cwd, "rename-name")
		assertName(t, f, id, "rename-name", NameFromRename)
	})
}

func assertName(t *testing.T, f *fixture, id, wantName, wantSource string) {
	t.Helper()
	got, err := Scan(f.Paths, Opts{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for _, s := range got {
		if s.ID != id {
			continue
		}
		if s.Name != wantName {
			t.Errorf("Name = %q, want %q", s.Name, wantName)
		}
		if s.NameSource != wantSource {
			t.Errorf("NameSource = %q, want %q", s.NameSource, wantSource)
		}
		return
	}
	t.Fatalf("session %s missing from Scan output", id)
}

func TestScan_Liveness(t *testing.T) {
	const deadID = "cccccccc-0000-0000-0000-0000000000d1"
	const liveID = "cccccccc-0000-0000-0000-0000000000e2"
	f := newFixture(t)
	pinPids(t, map[int]bool{111: false, 222: true})
	now := time.Now()
	f.history(deadID, "/repo/dead", "dead prompt", now)
	f.history(liveID, "/repo/live", "live prompt", now.Add(time.Minute))
	f.registryFile(111, deadID, "/repo/dead", "dead-session")
	f.registryFile(222, liveID, "/repo/live", "live-session")

	got, err := Scan(f.Paths, Opts{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 1 || got[0].ID != deadID {
		t.Fatalf("Scan() = %d sessions (first %q), want only the dead one", len(got), firstID(got))
	}
	if got[0].Live {
		t.Error("dead pid reported Live")
	}
	if got[0].Pid != 0 {
		t.Errorf("dead session Pid = %d, want 0 — a pid is reported only while live", got[0].Pid)
	}

	got, err = Scan(f.Paths, Opts{IncludeLive: true})
	if err != nil {
		t.Fatalf("Scan(IncludeLive): %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Scan(IncludeLive) = %d sessions, want 2", len(got))
	}
	for _, s := range got {
		if s.ID == liveID {
			if !s.Live {
				t.Error("live pid reported dead")
			}
			if s.Pid != 222 {
				t.Errorf("Pid = %d, want 222 — the refusal names it", s.Pid)
			}
		}
	}
}

func TestScan_FilterFindsBeyondThePrefilterPool(t *testing.T) {
	f := newFixture(t)
	base := time.Now()
	const wantedID = "beef0000-0000-0000-0000-000000000001"
	f.history(wantedID, "/work/needle", "the one", base.Add(-500*time.Hour))
	for i := range 40 {
		id := fmt.Sprintf("cafe0000-0000-0000-0000-%012x", i)
		f.history(id, "/work/haystack", "noise", base.Add(-time.Duration(i)*time.Minute))
	}

	got, err := Scan(f.Paths, Opts{Filter: "needle", Limit: 2})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 1 || got[0].ID != wantedID {
		t.Fatalf("filter found %d session(s) (%q), want %s", len(got), firstID(got), wantedID)
	}
}

func TestScan_FilterWithOneMatchInThePoolStillFindsTheRest(t *testing.T) {
	f := newFixture(t)
	base := time.Now()
	const n = DefaultLimit*8 + 10
	var newer, older string
	for i := range n {
		id := fmt.Sprintf("cafe0000-0000-0000-0000-%012x", i)
		cwd := "/work/haystack"
		switch i {
		case 5:
			cwd, newer = "/work/needle-new", id
		case n - 5:
			cwd, older = "/work/needle-old", id
		}
		f.history(id, cwd, "noise", base.Add(-time.Duration(i)*time.Minute))
	}

	got, err := Scan(f.Paths, Opts{Filter: "needle"})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 2 || got[0].ID != newer || got[1].ID != older {
		ids := make([]string, len(got))
		for i, s := range got {
			ids[i] = s.ID
		}
		t.Fatalf("filter found %v, want [%s %s]", ids, newer, older)
	}
}

func TestLiveEntries_IsDeterministic(t *testing.T) {
	f := newFixture(t)
	pinPids(t, map[int]bool{101: true, 102: true, 103: true})
	f.registryFile(101, "cccc0000-0000-0000-0000-000000000003", "/repo/c", "c")
	f.registryFile(102, "aaaa0000-0000-0000-0000-000000000001", "/repo/a", "a")
	f.registryFile(103, "bbbb0000-0000-0000-0000-000000000002", "/repo/b", "b")

	var first []string
	for range 8 {
		var ids []string
		for _, e := range LiveEntries(f.Paths) {
			ids = append(ids, e.SessionID)
		}
		if first == nil {
			first = ids
			continue
		}
		if !slices.Equal(ids, first) {
			t.Fatalf("LiveEntries order varies between calls: %v vs %v", ids, first)
		}
	}
	if !slices.IsSorted(first) {
		t.Errorf("LiveEntries = %v, want it sorted by session id", first)
	}
}

func TestScan_Filter(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	f.history("dddddddd-0000-0000-0000-000000000001", "/work/forgectl", "a", now)
	f.history("dddddddd-0000-0000-0000-000000000002", "/work/cadence", "b", now.Add(time.Minute))

	got, err := Scan(f.Paths, Opts{Filter: "FORGE"})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 1 || got[0].Repo != "forgectl" {
		t.Fatalf("filter %q matched %d sessions (want 1: forgectl)", "FORGE", len(got))
	}
}

func TestFirstLine_ClipsByRune(t *testing.T) {
	got := firstLine(strings.Repeat("é", promptWidth+20))
	if !utf8.ValidString(got) {
		t.Fatalf("firstLine produced invalid UTF-8: %q", got)
	}
	if n := len([]rune(got)); n != promptWidth+1 {
		t.Errorf("firstLine clipped to %d runes, want %d", n, promptWidth+1)
	}
	if got := firstLine("first line\nsecond line"); got != "first line" {
		t.Errorf("firstLine = %q, want just the first line", got)
	}
}

func TestWorkerTask_ShowsTheTask(t *testing.T) {
	launch := worker.Envelope("t1k", worker.KindLaunch, worker.Compose("Fix the login bug.", "00112233aabb", worker.ViaLaunch))
	typed := worker.TypedBrief("Run the tests.", "00112233aabb", "t1k")
	for name, c := range map[string]struct{ in, want string }{
		"launch":           {launch, "Fix the login bug."},
		"older launch":     {worker.Envelope("t1k", worker.KindLaunch, worker.LaunchPreambles()[1]+"\n\nFix the old bug."), "Fix the old bug."},
		"earlier launch":   {worker.Envelope("t1k", worker.KindLaunch, worker.LaunchPreambles()[2]+"\n\nFix the old bug."), "Fix the old bug."},
		"oldest launch":    {worker.Envelope("t1k", worker.KindLaunch, worker.LaunchPreambles()[3]+"\n\nFix the old bug."), "Fix the old bug."},
		"typed":            {typed, "Run the tests. When done"},
		"no sender":        {worker.Envelope("", worker.KindLaunch, worker.Compose("Fix the login bug.", "00112233aabb", worker.ViaLaunch)), "Fix the login bug."},
		"typed, no sender": {worker.TypedBrief("Run the tests.", "00112233aabb", ""), "Run the tests. When done"},
		"operator":         {"<forgectlx> is not ours", "<forgectlx> is not ours"},
	} {
		if got := firstLine(workerTask(c.in)); !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: picker line %q, want it to start %q", name, got, c.want)
		}
	}
}

func TestRepoName(t *testing.T) {
	if got := repoName(""); got != "" {
		t.Errorf("repoName(\"\") = %q, want empty", got)
	}
	if got := repoName("/work/forgectl"); got != "forgectl" {
		t.Errorf("repoName = %q, want forgectl", got)
	}
}

func TestReadTranscript_SurvivesAnOverlongLine(t *testing.T) {
	const id = "dddd4444-0000-0000-0000-000000000001"
	f := newFixture(t)
	cwd := t.TempDir()
	huge := `{"type":"user","pasted":"` + strings.Repeat("x", transcriptBufSize*3) + `"}`
	lines := []string{
		huge,
		`{"type":"user","gitBranch":"feat/after-the-blob"}`,
		`{"type":"ai-title","aiTitle":"found-after-the-blob","sessionId":"` + id + `"}`,
	}
	f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"),
		strings.Join(lines, "\n")+"\n")

	branch, title := readTranscript(f.Paths, id, cwd, nil)
	if branch != "feat/after-the-blob" {
		t.Errorf("branch = %q, want it read from past the over-long line", branch)
	}
	if title != "found-after-the-blob" {
		t.Errorf("title = %q, want it read from past the over-long line", title)
	}
}

func TestReadTranscript_ReportsTheCurrentBranch(t *testing.T) {
	const id = "dddd5555-0000-0000-0000-000000000001"
	pad := `{"type":"assistant","message":"` + strings.Repeat("y", 1000) + `"}`
	padding := strings.Repeat(pad+"\n", 2*transcriptTailSize/len(pad))
	cases := []struct {
		name, body, want string
	}{
		{
			name: "switched branch",
			body: `{"type":"user","gitBranch":"main"}` + "\n" +
				`{"type":"ai-title","aiTitle":"t","sessionId":"` + id + `"}` + "\n" +
				`{"type":"user","gitBranch":"feat/x"}` + "\n",
			want: "feat/x",
		},
		{
			name: "branch only before the tail",
			body: `{"type":"user","gitBranch":"main"}` + "\n" +
				`{"type":"ai-title","aiTitle":"t","sessionId":"` + id + `"}` + "\n" + padding,
			want: "main",
		},
		{
			name: "switch inside the tail of a long transcript",
			body: `{"type":"user","gitBranch":"main"}` + "\n" +
				`{"type":"ai-title","aiTitle":"t","sessionId":"` + id + `"}` + "\n" + padding +
				`{"type":"user","gitBranch":"feat/late"}` + "\n" + pad + "\n",
			want: "feat/late",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			cwd := t.TempDir()
			f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"), tc.body)
			branch, title := readTranscript(f.Paths, id, cwd, nil)
			if branch != tc.want {
				t.Errorf("branch = %q, want %q", branch, tc.want)
			}
			if title != "t" {
				t.Errorf("title = %q, want %q", title, "t")
			}
		})
	}
}

func TestMarkParked_RejectsBadSessionID(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{
		"", "../escape", "a/b", "id.with.dots", strings.Repeat("a", 65),
		"-c", "-d", "-a", "--fork-session",
	} {
		if err := MarkParked(dir, ParkedMark{ID: bad, ParkedAt: time.Now()}); err == nil {
			t.Errorf("MarkParked accepted session id %q", bad)
		}
	}
}

func TestScan_RejectsHostileIDsAtAdmission(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	f.history("../../../../etc/passwd", "/repo/evil", "traversal", now)
	f.history("-c", "/repo/flag", "flag-shaped", now)
	f.write(filepath.Join(f.Paths.projectsDir(), "-repo-flag", "-d.jsonl"), `{"type":"user","cwd":"/repo/flag"}`+"\n")
	f.history("ffffffff-0000-0000-0000-00000000900d", "/repo/good", "fine", now.Add(-time.Hour))

	got, err := Scan(f.Paths, Opts{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Scan admitted %d sessions, want only the well-formed one", len(got))
	}
	if got[0].Repo != "good" {
		t.Errorf("admitted %q, want the well-formed session", got[0].Repo)
	}
}

func TestScanHistory_SurvivesACorruptMiddleLine(t *testing.T) {
	const newest = "cafe0001-0000-0000-0000-000000000001"
	f := newFixture(t)
	now := time.Now()
	f.history("cafe0002-0000-0000-0000-000000000002", "/repo/old", "old", now.Add(-2*time.Hour))

	fh, err := os.OpenFile(f.Paths.historyPath(), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open history: %v", err)
	}
	if _, err := fh.WriteString("{\"display\":\"truncated\",\n"); err != nil {
		t.Fatalf("write corruption: %v", err)
	}
	_ = fh.Close()

	f.history(newest, "/repo/new", "newest", now)

	got, err := Scan(f.Paths, Opts{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) == 0 || got[0].ID != newest {
		t.Fatalf("first row = %q, want %q — a corrupt middle line must not hide everything after it", firstID(got), newest)
	}
}

func TestScanHistory_KeepsALongPastedPrompt(t *testing.T) {
	const a = "beef0001-0000-0000-0000-000000000001"
	const b = "beef0002-0000-0000-0000-000000000002"
	f := newFixture(t)
	now := time.Now()
	paste := strings.Repeat("x", transcriptBufSize+6<<10)
	f.history(a, "/repo/a", "short prompt", now.Add(-2*time.Hour))
	f.history(b, "/repo/b", "b "+paste, now.Add(-time.Hour))
	f.history(a, "/repo/a", "a again "+paste, now)

	got, err := scanHistory(f.Paths.historyPath())
	if err != nil {
		t.Fatalf("scanHistory: %v", err)
	}
	if _, ok := got[b]; !ok {
		t.Errorf("session %s with a long pasted prompt is missing", b)
	}
	if s := got[a]; s != nil {
		decodePrompt(s)
	}
	if s := got[a]; s == nil || !strings.HasPrefix(s.LastPrompt, "a again ") {
		t.Errorf("session %s = %+v, want its latest prompt from the long line", a, s)
	}
}

func TestForEachLineUpTo_SkipsOnlyLinesOverTheLimit(t *testing.T) {
	long := strings.Repeat("L", transcriptBufSize*2)
	over := strings.Repeat("O", transcriptBufSize*4)
	in := "one\n" + long + "\n" + over + "\nafter\nlast"
	var got []string
	forEachLineUpTo(strings.NewReader(in), transcriptBufSize*3, func(line []byte) bool {
		got = append(got, strings.TrimSuffix(string(line), "\n"))
		return false
	})
	want := []string{"one", long, "after", "last"}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %.20q (len %d), want %.20q (len %d)", i, got[i], len(got[i]), want[i], len(want[i]))
		}
	}
}

func TestForEachLineUpTo_LimitCountsTheNewline(t *testing.T) {
	const limit = transcriptBufSize + 100
	at := strings.Repeat("a", limit-1)
	over := strings.Repeat("b", limit)
	var got []int
	forEachLineUpTo(strings.NewReader(at+"\n"+over+"\nend\n"), limit, func(line []byte) bool {
		got = append(got, len(line))
		return false
	})
	if len(got) != 2 || got[0] != limit || got[1] != len("end\n") {
		t.Fatalf("line lengths = %v, want [%d %d]", got, limit, len("end\n"))
	}
}

func TestFirstLine_DoesNotPinTheWholePrompt(t *testing.T) {
	const size = 64 << 20
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	before := m.HeapAlloc
	got := firstLineOfLongPrompt(size)
	runtime.GC()
	runtime.ReadMemStats(&m)
	if got != "hi" {
		t.Fatalf("firstLine = %q, want hi", got)
	}
	if m.HeapAlloc > before+size/2 {
		t.Errorf("heap grew by %d MiB after the prompt went out of scope; firstLine kept it alive", (m.HeapAlloc-before)>>20)
	}
	runtime.KeepAlive(got)
}

//go:noinline
func firstLineOfLongPrompt(size int) string {
	return firstLine("hi\n" + strings.Repeat("x", size))
}

func TestScan_TolerantOfMissingHome(t *testing.T) {
	p := Paths{ClaudeHome: filepath.Join(t.TempDir(), "absent"), StoreDir: filepath.Join(t.TempDir(), "store")}
	got, err := Scan(p, Opts{})
	if err != nil {
		t.Fatalf("Scan with no ~/.claude: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Scan returned %d sessions from an empty home, want 0", len(got))
	}
}

func TestScan_ResumableSortsAboveLive(t *testing.T) {
	f := newFixture(t)
	pinPids(t, map[int]bool{501: true, 502: true})
	now := time.Now()

	const liveNewest = "aaaa0000-0000-0000-0000-000000000001"
	const liveOlder = "aaaa0000-0000-0000-0000-000000000002"
	const deadNewer = "bbbb0000-0000-0000-0000-000000000003"
	const deadOldest = "bbbb0000-0000-0000-0000-000000000004"

	f.history(liveNewest, "/repo/live-a", "p", now)
	f.history(liveOlder, "/repo/live-b", "p", now.Add(-time.Minute))
	f.history(deadNewer, "/repo/dead-a", "p", now.Add(-time.Hour))
	f.history(deadOldest, "/repo/dead-b", "p", now.Add(-2*time.Hour))
	f.registryFile(501, liveNewest, "/repo/live-a", "live-a")
	f.registryFile(502, liveOlder, "/repo/live-b", "live-b")

	got, err := Scan(f.Paths, Opts{IncludeLive: true})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("Scan returned %d sessions, want 4", len(got))
	}
	if got[0].ID != deadNewer || got[1].ID != deadOldest {
		t.Errorf("resumable rows = %s, %s; want %s, %s (newest first)", got[0].ID, got[1].ID, deadNewer, deadOldest)
	}
	live := map[string]bool{got[2].ID: true, got[3].ID: true}
	if !live[liveNewest] || !live[liveOlder] {
		t.Errorf("live rows = %s, %s; want the two running sessions last", got[2].ID, got[3].ID)
	}
	for i, s := range got {
		if s.Live != (i >= 2) {
			t.Errorf("row %d live=%v — every resumable row must sort above every live one", i, s.Live)
		}
	}
}

// TestScan_DiscoversExitedClearTranscriptsAndSkipsEmptyStubs verifies Rank 1:
// sessions created via /clear that exited without ever writing a prompt to
// history.jsonl are discovered directly from ~/.claude/projects/<slug>/<id>.jsonl
// (including behind symlinked project directories), while 0-turn ghost stubs
// with no cwd are skipped without starving Limit.
func TestScan_DiscoversExitedClearTranscriptsAndSkipsEmptyStubs(t *testing.T) {
	f := newFixture(t)
	now := time.Now().Truncate(time.Second)

	const clearID = "35f2ea4a-784f-4d4f-b652-9ec2684095f4"
	const linkedClearID = "44445555-0000-0000-0000-000000000004"
	const ghostID = "99990000-0000-0000-0000-000000000099"
	const histID = "11112222-0000-0000-0000-000000000001"

	clearCwd := filepath.Join(t.TempDir(), "clear-repo")
	clearPath := filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(clearCwd), clearID+".jsonl")
	f.write(clearPath, strings.Join([]string{
		`{"type":"user","cwd":` + fmt.Sprintf("%q", clearCwd) + `,"gitBranch":"feat/clear","version":"2.1.358"}`,
		`{"type":"custom-title","customTitle":"Renamed After Clear","sessionId":` + fmt.Sprintf("%q", clearID) + `}`,
	}, "\n")+"\n")
	if err := os.Chtimes(clearPath, now.Add(-10*time.Minute), now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Exited /clear transcript behind a symlinked project directory, using lane fallback name.
	linkedCwd := filepath.Join(t.TempDir(), "linked-repo")
	f.write(filepath.Join(linkedCwd, ".claude", "sessions", "lane.json"),
		`{"name":"linked-lane","session_id":"`+linkedClearID+`"}`)
	realProj := filepath.Join(t.TempDir(), "external-proj")
	linkedPath := filepath.Join(realProj, linkedClearID+".jsonl")
	f.write(linkedPath, `{"type":"user","cwd":`+fmt.Sprintf("%q", linkedCwd)+`,"gitBranch":"feat/linked"}`+"\n")
	if err := os.Chtimes(linkedPath, now.Add(-20*time.Minute), now.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realProj, filepath.Join(f.Paths.projectsDir(), "-Volumes-ext")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	// Newest file on disk is a 0-turn queue-operation ghost stub with no cwd:
	// Scan(Limit: 3) must skip it and still return all 3 real sessions.
	ghostPath := filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(clearCwd), ghostID+".jsonl")
	f.write(ghostPath, `{"type":"queue-operation","operation":"dequeue"}`+"\n")
	if err := os.Chtimes(ghostPath, now, now); err != nil {
		t.Fatal(err)
	}

	histCwd := filepath.Join(t.TempDir(), "hist-repo")
	f.history(histID, histCwd, "history prompt", now.Add(-30*time.Minute))

	got, err := Scan(f.Paths, Opts{Limit: 3})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("Scan(Limit: 3) returned %d sessions %+v, want 3 (ghost stub skipped and refilled)", len(got), got)
	}
	if got[0].ID != clearID || got[0].Cwd != clearCwd || got[0].Repo != "clear-repo" ||
		got[0].Branch != "feat/clear" || got[0].Name != "Renamed After Clear" ||
		got[0].NameSource != NameFromCustomTitle || got[0].Version != "2.1.358" {
		t.Errorf("clear session = %+v", got[0])
	}
	if got[1].ID != linkedClearID || got[1].Cwd != linkedCwd || got[1].Name != "linked-lane" || got[1].NameSource != NameFromLane {
		t.Errorf("linked clear session = %+v", got[1])
	}
	if got[2].ID != histID {
		t.Errorf("row 2 = %+v, want %s", got[2], histID)
	}

	// Ghost stub is also ignored by ExactID lookup.
	if ghostGot, err := Scan(f.Paths, Opts{Filter: ghostID, ExactID: true}); err != nil || len(ghostGot) != 0 {
		t.Errorf("ExactID on ghost stub = %+v, %v; want empty", ghostGot, err)
	}
}

func TestScan_ExactIDMatchesFullScanAndFallsBack(t *testing.T) {
	f := newFixture(t)
	now := time.Now().Truncate(time.Millisecond)
	pinPids(t, map[int]bool{4242: true, 9999: true})

	const liveID = "8c317d5e-07d9-41b3-82f8-0f6beba2625b"
	const clearLiveID = "35f2ea4a-784f-4d4f-b652-9ec2684095f4"
	const clearExitedID = "44445555-0000-0000-0000-000000000004"
	const parkedOnlyID = "26721a64-f217-4792-baaa-0a05695054c5"
	const missingUUID = "11111111-2222-3333-4444-555555555555"

	liveCwd := filepath.Join(t.TempDir(), "mailbox")
	f.history(liveID, liveCwd, "older prompt", now.Add(-2*time.Hour))
	f.history(liveID, liveCwd, "latest prompt", now.Add(-time.Hour))
	f.registryFile(1111, liveID, liveCwd, "Stale Crash Entry")
	f.registryFile(4242, liveID, liveCwd, "Vault sign-in for Claude")
	f.transcript(liveID, liveCwd, "feat/live-branch", "ignored-ai-title")

	// Exited /clear session present only as a transcript on disk.
	exitedClearCwd := filepath.Join(t.TempDir(), "exited-clear-repo")
	f.transcript(clearExitedID, exitedClearCwd, "feat/exited-clear", "Exited Clear Title")
	exitedPath := filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(exitedClearCwd), clearExitedID+".jsonl")
	if err := os.Chtimes(exitedPath, now.Add(-45*time.Minute), now.Add(-45*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Live /clear session: in the live registry + transcript, absent from history.jsonl.
	clearCwd := filepath.Join(t.TempDir(), "clear-repo")
	f.registryFile(9999, clearLiveID, clearCwd, "")
	f.transcript(clearLiveID, clearCwd, "feat/clear", "Clear AI Title")

	// Session only in parked marks.
	parkedCwd := filepath.Join(t.TempDir(), "parked-repo")
	if err := MarkParked(f.Paths.StoreDir, ParkedMark{
		ID: parkedOnlyID, Cwd: parkedCwd, ParkedAt: now.Add(-3 * time.Hour), Pid: 1234, ProcStart: "old",
	}); err != nil {
		t.Fatalf("MarkParked: %v", err)
	}

	const totalDead = DefaultLimit*8 + 15
	for i := range totalDead {
		id := fmt.Sprintf("cafe0000-0000-0000-0000-%012x", i)
		cwd := fmt.Sprintf("/work/haystack-%d", i)
		switch i {
		case 0:
			cwd = "/work/ decoy-" + liveID
		case 1:
			cwd = "/work/holds-" + missingUUID
		}
		f.history(id, cwd, "dead prompt", now.Add(-time.Duration(i)*time.Second))
	}

	all, err := Scan(f.Paths, Opts{IncludeLive: true, Limit: totalDead + 10})
	if err != nil {
		t.Fatalf("full Scan: %v", err)
	}
	byID := map[string]Session{}
	for _, s := range all {
		byID[s.ID] = s
	}

	for _, id := range []string{liveID, clearLiveID, clearExitedID, parkedOnlyID} {
		got, err := Scan(f.Paths, Opts{Filter: id, IncludeLive: true, ExactID: true})
		if err != nil {
			t.Fatalf("ExactID Scan(%s): %v", id, err)
		}
		if len(got) != 1 {
			t.Fatalf("ExactID Scan(%s) returned %d rows, want 1", id, len(got))
		}
		want, ok := byID[id]
		if !ok {
			t.Fatalf("reference full Scan missing %s", id)
		}
		if !reflect.DeepEqual(got[0], want) {
			t.Errorf("ExactID Scan(%s) mismatch:\n got: %+v\nwant: %+v", id, got[0], want)
		}
	}

	parkedGot, err := Scan(f.Paths, Opts{Filter: parkedOnlyID, ParkedOnly: true, ExactID: true})
	if err != nil || len(parkedGot) != 1 || parkedGot[0].ID != parkedOnlyID {
		t.Fatalf("ParkedOnly ExactID = %+v, %v; want %s", parkedGot, err, parkedOnlyID)
	}
	if nonParked, err := Scan(f.Paths, Opts{Filter: liveID, ParkedOnly: true, ExactID: true}); err != nil || len(nonParked) != 0 {
		t.Fatalf("ParkedOnly ExactID on live unparked session = %+v, %v; want empty", nonParked, err)
	}

	withoutLive, err := Scan(f.Paths, Opts{Filter: liveID, IncludeLive: false, ExactID: true})
	if err != nil || len(withoutLive) != 1 || withoutLive[0].ID == liveID {
		t.Fatalf("ExactID with IncludeLive=false = %+v, %v; want only the dead folder match", withoutLive, err)
	}

	prefixGot, err := Scan(f.Paths, Opts{Filter: "cafe0000", IncludeLive: true, ExactID: true, Limit: 5})
	if err != nil || len(prefixGot) != 5 {
		t.Fatalf("hex prefix ExactID returned %d rows (err=%v), want 5", len(prefixGot), err)
	}

	folderGot, err := Scan(f.Paths, Opts{Filter: missingUUID, IncludeLive: true, ExactID: true})
	if err != nil || len(folderGot) != 1 || !strings.Contains(folderGot[0].Cwd, missingUUID) {
		t.Fatalf("folder-only UUID ExactID = %+v, %v; want the folder match", folderGot, err)
	}
}

func TestScan_FallbackProjectIndexResolvesMovedTranscripts(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	const idA = "abcd1111-0000-0000-0000-000000000001"
	const idB = "abcd2222-0000-0000-0000-000000000002"
	pinPids(t, map[int]bool{3333: false})

	origA := filepath.Join(t.TempDir(), "orig-a")
	origB := filepath.Join(t.TempDir(), "orig-b")
	f.transcript(idA, origA, "feat/moved-a", "Title A")
	f.transcript(idB, origB, "feat/moved-b", "Title B")

	earlierDir := filepath.Join(f.Paths.projectsDir(), "---earlier")
	if err := os.MkdirAll(earlierDir, 0o700); err != nil {
		t.Fatalf("mkdir earlier: %v", err)
	}
	_ = os.Symlink(filepath.Join(t.TempDir(), "missing.jsonl"), filepath.Join(earlierDir, idB+".jsonl"))
	dirTarget := filepath.Join(t.TempDir(), "not-a-file")
	if err := os.MkdirAll(dirTarget, 0o700); err != nil {
		t.Fatalf("mkdir dirTarget: %v", err)
	}
	_ = os.Symlink(dirTarget, filepath.Join(earlierDir, idA+".jsonl"))

	f.history(idA, "/moved/elsewhere-a", "p1", now)
	f.history(idB, "/moved/elsewhere-b", "p2", now.Add(-time.Minute))
	f.registryFile(3333, idA, "/moved/elsewhere-a", "Renamed A")

	got, err := Scan(f.Paths, Opts{Filter: "elsewhere"})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Scan returned %d rows, want 2", len(got))
	}
	if got[0].ID != idA || got[0].Name != "Renamed A" || got[0].Branch != "feat/moved-a" {
		t.Errorf("row 0 = %+v, want Renamed A on feat/moved-a", got[0])
	}
	if got[1].ID != idB || got[1].Name != "Title B" || got[1].Branch != "feat/moved-b" {
		t.Errorf("row 1 = %+v, want Title B on feat/moved-b", got[1])
	}
}

func TestReadTranscript_TailTitlesAndBoundedHeadFallback(t *testing.T) {
	const id = "dddd6666-0000-0000-0000-000000000001"
	pad := `{"type":"assistant","message":"` + strings.Repeat("m", 1000) + `"}`
	block := strings.Repeat(pad+"\n", 2*transcriptHeadSize/len(pad))

	t.Run("tail custom-title outranks head and tail ai-title", func(t *testing.T) {
		f := newFixture(t)
		cwd := t.TempDir()
		body := `{"type":"user","gitBranch":"main"}` + "\n" +
			`{"type":"ai-title","aiTitle":"early-ai"}` + "\n" +
			block +
			`{"type":"ai-title","aiTitle":"late-ai"}` + "\n" +
			`{"type":"custom-title","customTitle":"renamed-in-tail"}` + "\n" +
			`{"type":"user","gitBranch":"feat/tail"}` + "\n"
		f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"), body)
		branch, title, src := readTranscriptNeeds(f.Paths, id, cwd, nil, true, true)
		if branch != "feat/tail" || title != "renamed-in-tail" || src != NameFromCustomTitle {
			t.Fatalf("got (%q, %q, %q), want (feat/tail, renamed-in-tail, %s)", branch, title, src, NameFromCustomTitle)
		}
	})

	t.Run("tail re-emitted ai-title wins without reading middle", func(t *testing.T) {
		f := newFixture(t)
		cwd := t.TempDir()
		body := block +
			`{"type":"ai-title","aiTitle":"older-tail-ai"}` + "\n" +
			`{"type":"ai-title","aiTitle":"newest-tail-ai"}` + "\n" +
			`{"type":"user","gitBranch":"feat/reemit"}` + "\n"
		f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"), body)
		branch, title, src := readTranscriptNeeds(f.Paths, id, cwd, nil, true, true)
		if branch != "feat/reemit" || title != "newest-tail-ai" || src != NameFromAITitle {
			t.Fatalf("got (%q, %q, %q), want (feat/reemit, newest-tail-ai, %s)", branch, title, src, NameFromAITitle)
		}
	})

	t.Run("middle turns past transcriptHeadSize and before tail are not streamed", func(t *testing.T) {
		f := newFixture(t)
		cwd := t.TempDir()
		body := `{"type":"user","gitBranch":"main"}` + "\n" +
			block +
			`{"type":"ai-title","aiTitle":"middle-only-decoy"}` + "\n" +
			block +
			`{"type":"user","gitBranch":"feat/no-title"}` + "\n"
		f.write(filepath.Join(f.Paths.projectsDir(), claudeproject.Slug(cwd), id+".jsonl"), body)
		branch, title, src := readTranscriptNeeds(f.Paths, id, cwd, nil, true, true)
		if branch != "feat/no-title" || title != "" || src != "" {
			t.Fatalf("got (%q, %q, %q), want (feat/no-title, \"\", \"\") — middle turns must not be streamed", branch, title, src)
		}
	})
}

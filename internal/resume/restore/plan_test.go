// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const (
	sidA = "9cd66dc7-1670-48ec-ad0f-f48726c49ea8"
	sidB = "a17d47f8-3381-4cc8-b9df-021692acb674"
	sidC = "01a26668-e13c-71db-b174-9b57f660d915"
	sidD = "e4242a65-f2e3-41c5-852a-5092f8f147eb"
)

var now = time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)

func ms(d time.Duration) int64 { return now.Add(-d).UnixMilli() }

func transcript(id string) string {
	return "/Users/x/.claude/projects/-Users-x-p/" + id + ".jsonl"
}

// killed is a finished terminal ended by a kill, shown in space/tab.
func killed(addr, cwd string, ago time.Duration, labels map[string]string) Terminal {
	return Terminal{Address: addr, State: "finished", Reason: "killed", Cwd: cwd, FinishedMS: ms(ago), Labels: labels}
}

func labels(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func okLaunch(kind, session, cwd string) (Launch, error) {
	return Launch{Argv: []string{"/bin/" + kind, "--resume", session}, Cwd: cwd, Mode: "plan"}, nil
}

func okCwd(string) error { return nil }

func plan(terms []Terminal, inflight map[string]time.Time) []Row {
	return Plan(Inputs{Terminals: terms, Now: now, InFlight: inflight, Launch: okLaunch, CheckCwd: okCwd})
}

func TestPlanCandidates(t *testing.T) {
	claudeKilled := killed("t10", "/w/a", time.Hour, labels("transcript_path", transcript(sidA), "where", "Projects / drift", "herdr.space", "spaaa", "herdr.tab", "tbaaa"))
	codexKilled := killed("t11", "/w/b", time.Hour, labels("agent.kind", "codex", "agent.session", sidB))
	for name, tc := range map[string]struct {
		terms  []Terminal
		want   map[string]string // session -> action
		reason string            // substring of the one row's reason
	}{
		"killed claude from its transcript label": {
			terms: []Terminal{claudeKilled},
			want:  map[string]string{sidA: ActionRestore},
		},
		"killed codex from mark labels": {
			terms: []Terminal{codexKilled},
			want:  map[string]string{sidB: ActionRestore},
		},
		"lost with the core": {
			terms: []Terminal{{Address: "t12", State: "finished", Reason: "lost", Cwd: "/w", FinishedMS: ms(time.Minute), Labels: labels("agent.kind", "pi", "agent.session", sidC)}},
			want:  map[string]string{sidC: ActionRestore},
		},
		"exited on its own is not a candidate": {
			terms: []Terminal{{Address: "t13", State: "finished", Reason: "exited", Cwd: "/w", Labels: labels("agent.kind", "pi", "agent.session", sidC)}},
			want:  map[string]string{},
		},
		"post-reboot: kept terminal reset to a login shell": {
			terms: []Terminal{{Address: "t14", State: "live", Cwd: "/w", Argv: []string{"/bin/zsh", "-l"}, Foreground: []string{"/bin/zsh", "-l"}, StatusMS: ms(time.Minute), Labels: labels("agent.kind", "agy", "agent.session", sidD)}},
			want:  map[string]string{sidD: ActionRestore},
		},
		"a live shell that was not reset is not a candidate": {
			terms: []Terminal{{Address: "t15", State: "live", Cwd: "/w", Argv: []string{"/bin/zsh", "-lic", "agy; exec zsh -i"}, Foreground: []string{"zsh"}, Labels: labels("agent.kind", "agy", "agent.session", sidD)}},
			want:  map[string]string{},
		},
		"ended, restored and dismissed are done": {
			terms: []Terminal{
				killed("t16", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", sidA, "agent.state", "ended")),
				killed("t17", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", sidB, "agent.state", "restored")),
				killed("t18", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", sidC, "agent.state", "dismissed")),
			},
			want: map[string]string{},
		},
		"an old ended mark does not hide a later claude session": {
			terms: []Terminal{killed("t19", "/w", time.Hour, labels("agent.kind", "claude", "agent.session", sidB, "agent.state", "ended", "transcript_path", transcript(sidA)))},
			want:  map[string]string{sidA: ActionRestore},
		},
		"no identity": {
			terms: []Terminal{killed("t20", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", "not-a-uuid"))},
			want:  map[string]string{},
		},
		"skipped live: the same claude session runs elsewhere": {
			terms: []Terminal{claudeKilled, {Address: "t21", State: "live", Foreground: []string{"/Users/x/.local/bin/claude", "--resume", sidA}, Labels: labels("transcript_path", transcript(sidA))}},
			want:  map[string]string{sidA: ActionSkippedLive},
		},
		"skipped live: argv carries the agy conversation": {
			terms: []Terminal{killed("t22", "/w", time.Hour, labels("agent.kind", "agy", "agent.session", sidD)), {Address: "t23", State: "live", Foreground: []string{"agy", "--conversation=" + sidD}}},
			want:  map[string]string{sidD: ActionSkippedLive},
		},
		"skipped live: codex resume argv": {
			terms: []Terminal{codexKilled, {Address: "t24", State: "live", Foreground: []string{"/opt/bin/codex", "resume", sidB}}},
			want:  map[string]string{sidB: ActionSkippedLive},
		},
		"skipped live: an npm codex shows as node": {
			terms: []Terminal{codexKilled, {Address: "t28", State: "live", Foreground: []string{"node", "/opt/lib/codex/bin/codex.js", "resume", sidB}}},
			want:  map[string]string{sidB: ActionSkippedLive},
		},
		"skipped live: a held session is still a live terminal": {
			terms: []Terminal{killed("t25", "/w", time.Hour, labels("agent.kind", "pi", "agent.session", sidC)), {Address: "t26", State: "live", Agent: "pi", Foreground: []string{"pi", "", "", ""}, Labels: labels("agent.kind", "pi", "agent.session", sidC)}},
			want:  map[string]string{sidC: ActionSkippedLive},
		},
		"a live terminal of another harness does not count": {
			terms: []Terminal{codexKilled, {Address: "t27", State: "live", Foreground: []string{"pi"}, Labels: labels("agent.kind", "codex", "agent.session", sidB)}},
			want:  map[string]string{sidB: ActionRestore},
		},
		"another machine's terminal is ignored": {
			terms: []Terminal{killed("m5/t1", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", sidB))},
			want:  map[string]string{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows := plan(tc.terms, nil)
			if len(rows) != len(tc.want) {
				t.Fatalf("rows = %+v, want %d", rows, len(tc.want))
			}
			for _, r := range rows {
				if tc.want[r.Session] != r.Action {
					t.Errorf("%s: action %q (%s), want %q", r.Session, r.Action, r.Reason, tc.want[r.Session])
				}
			}
		})
	}
}

func TestPlanRefusalRows(t *testing.T) {
	base := killed("t30", "/w/a", time.Hour, labels("agent.kind", "codex", "agent.session", sidB))
	for name, tc := range map[string]struct {
		launch LaunchFunc
		check  func(string) error
		reason string
	}{
		"cwd refused": {
			launch: okLaunch, check: func(string) error { return errors.New("cwd refused: it is outside resume.restore_roots") },
			reason: "outside resume.restore_roots",
		},
		"harness not installed": {
			launch: func(string, string, string) (Launch, error) {
				return Launch{}, errors.New("no resume argv: codex is not installed")
			},
			check: okCwd, reason: "not installed",
		},
		"resolver cwd disagrees": {
			launch: func(kind, s, _ string) (Launch, error) {
				return Launch{Argv: []string{"/bin/claude"}, Cwd: "/elsewhere"}, nil
			},
			check: okCwd, reason: "another cwd",
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows := Plan(Inputs{Terminals: []Terminal{base}, Now: now, Launch: tc.launch, CheckCwd: tc.check})
			if len(rows) != 1 {
				t.Fatalf("rows = %+v", rows)
			}
			r := rows[0]
			if r.Action != ActionRefused || r.Selected || r.Restorable() || len(r.Argv) != 0 {
				t.Errorf("row = %+v, want refused, unselected, no argv", r)
			}
			if !strings.Contains(r.Reason, tc.reason) {
				t.Errorf("reason %q, want %q", r.Reason, tc.reason)
			}
		})
	}
}

func TestPlanOldRowsStartUnselected(t *testing.T) {
	rows := plan([]Terminal{
		killed("t31", "/w", 2*time.Hour, labels("agent.kind", "codex", "agent.session", sidA)),
		killed("t32", "/w", 25*time.Hour, labels("agent.kind", "codex", "agent.session", sidB)),
	}, nil)
	sel := map[string]bool{}
	for _, r := range rows {
		sel[r.Session] = r.Selected
	}
	if !sel[sidA] || sel[sidB] {
		t.Errorf("selected = %v, want only the fresh row", sel)
	}
}

func TestPlanInFlightMarkerCountsAsLive(t *testing.T) {
	term := killed("t33", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", sidA))
	for name, tc := range map[string]struct {
		age  time.Duration
		want string
	}{
		"fresh marker": {30 * time.Second, ActionSkippedLive},
		"old marker":   {3 * time.Minute, ActionRestore},
	} {
		t.Run(name, func(t *testing.T) {
			rows := plan([]Terminal{term}, map[string]time.Time{Key("codex", sidA): now.Add(-tc.age)})
			if rows[0].Action != tc.want {
				t.Errorf("action %q, want %q", rows[0].Action, tc.want)
			}
		})
	}
}

func TestPlanNewestTerminalWinsAndAllSourcesKept(t *testing.T) {
	rows := plan([]Terminal{
		killed("t40", "/w/old", 5*time.Hour, labels("transcript_path", transcript(sidA))),
		killed("t41", "/w/new", time.Hour, labels("transcript_path", transcript(sidA))),
	}, nil)
	if len(rows) != 1 || rows[0].Terminal != "t41" || rows[0].Cwd != "/w/new" || strings.Join(rows[0].Sources, ",") != "t40,t41" {
		t.Fatalf("rows = %+v", rows)
	}
}

// A rerun after a restore plans zero launches: the restored session now runs
// in a new terminal, and its old terminal carries agent.state=restored.
func TestPlanRerunPlansNoLaunch(t *testing.T) {
	terms := []Terminal{
		killed("t50", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", sidA, "agent.state", "restored")),
		{Address: "t51", State: "live", Foreground: []string{"/opt/bin/codex", "resume", sidA}, Labels: labels("agent.kind", "codex", "agent.session", sidA)},
	}
	for _, r := range plan(terms, nil) {
		if r.Restorable() {
			t.Errorf("rerun would launch %+v", r)
		}
	}
}

func TestLocationFromLabels(t *testing.T) {
	term := killed("t60", "/w", time.Hour, labels("where", "Projects / drift: review", "herdr.space", "spa549be", "herdr.tab", "tbfbaf4e"))
	l := term.Location()
	if l.SpaceID != "spa549be" || l.TabID != "tbfbaf4e" || l.SpaceName != "Projects" || l.TabName != "drift: review" {
		t.Errorf("location = %+v", l)
	}
	bad := killed("t61", "/w", time.Hour, labels("where", "Pi / 1", "herdr.space", "../x", "herdr.tab", "TB1"))
	l = bad.Location()
	if l.SpaceID != "" || l.TabID != "" || l.SpaceName != "Pi" || l.TabName != "" {
		t.Errorf("location = %+v, want ids dropped and the numbered tab unnamed", l)
	}
	esc := killed("t62", "/w", time.Hour, labels("where", "evil\x1b]0;x\x07 / tab"))
	if got := esc.Location().SpaceName; got != "" {
		t.Errorf("space name with escapes kept: %q", got)
	}
}

func TestHarnessArgvTable(t *testing.T) {
	for _, tc := range []struct {
		kind, bin, session string
		want               string
		ok                 bool
	}{
		{"codex", "/opt/bin/codex", sidA, "/opt/bin/codex resume " + sidA, true},
		{"pi", "/opt/bin/pi", sidA, "/opt/bin/pi --session " + sidA, true},
		{"agy", "/opt/bin/agy", sidA, "/opt/bin/agy --conversation=" + sidA, true},
		{"claude", "/opt/bin/claude", sidA, "", false}, // Claude goes through the resume resolver
		{"bash", "/bin/bash", sidA, "", false},
		{"codex", "codex", sidA, "", false},
		{"pi", "/opt/bin/pi", "--help", "", false},
		{"pi", "/opt/bin/pi", "../../etc/passwd", "", false},
	} {
		argv, err := HarnessArgv(tc.kind, tc.bin, tc.session)
		if (err == nil) != tc.ok || strings.Join(argv, " ") != tc.want {
			t.Errorf("HarnessArgv(%s, %s, %s) = %q, %v", tc.kind, tc.bin, tc.session, argv, err)
		}
	}
}

func TestCheckPathShape(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{"/Users/x", true},
		{"/Users/x/Projects/a", true},
		{"~/Projects", false},
		{"Projects", false},
		{"/Users/x/a/../b", false},
		{"/Users/x/a/", false},
		{"/Users/x/a\x1b[2J", false},
		{"/Users/x/\xff", false},
		{"", false},
	} {
		if err := checkPathShape(tc.in); (err == nil) != tc.ok {
			t.Errorf("checkPathShape(%q) = %v", tc.in, err)
		}
	}
}

func TestUnderAny(t *testing.T) {
	roots := []string{"/Users/x"}
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{"/Users/x", true},
		{"/Users/x/Projects/a", true},
		{"/Users/xy/a", false},
		{"/Users", false},
		{"/tmp", false},
	} {
		if got := underAny(tc.in, roots); got != tc.ok {
			t.Errorf("underAny(%q) = %v, want %v", tc.in, got, tc.ok)
		}
	}
	if !underAny("/anything", []string{"/"}) || underAny("/a", []string{"", "rel"}) {
		t.Error("underAny: \"/\" must hold everything, and empty or relative roots nothing")
	}
}

func TestCheckWriters(t *testing.T) {
	terms := []Terminal{
		{Address: "t1", State: "live", Foreground: []string{"/x/claude"}, Labels: labels("transcript_path", transcript(sidA))},
		{Address: "t2", State: "live", Foreground: []string{"/x/codex"}},
		{Address: "t3", State: "live", Foreground: []string{"/x/codex"}},
		{Address: "t4", State: "live", Agent: "pi", Foreground: []string{"pi", ""}, Labels: labels("agent.kind", "pi", "agent.session", sidB)},
		{Address: "t5", State: "finished", Foreground: nil, Labels: labels("agent.kind", "agy", "agent.session", sidC)},
	}
	got := map[string]WriterStatus{}
	for _, w := range CheckWriters(terms) {
		got[w.Harness] = w
	}
	if w := got["claude"]; w.Running != 1 || w.Labeled != 1 || !w.Wired() {
		t.Errorf("claude = %+v", w)
	}
	if w := got["codex"]; w.Running != 2 || w.Labeled != 0 || w.Wired() {
		t.Errorf("codex = %+v, want not wired", w)
	}
	if w := got["pi"]; !w.Wired() || w.Labeled != 1 {
		t.Errorf("pi = %+v", w)
	}
	if w := got["agy"]; w.Running != 0 || !w.Wired() {
		t.Errorf("agy = %+v, want nothing running", w)
	}
}

func TestDecodeGet(t *testing.T) {
	raw := []byte(`{"address":"t2b6","argv":["/bin/zsh","-l"],"created_ms":1,"cwd":"/w","exit_code":null,"finished_ms":null,"foreground":{"argv":["agy","--conversation=` + sidD + `"],"cwd":"/w","name":"agy","pid":2},"labels":{"agent.kind":"agy"},"reason":null,"state":"live","status_ms":5}`)
	term, err := DecodeGet(raw)
	if err != nil {
		t.Fatal(err)
	}
	if term.RunningKind() != "agy" || term.StatusMS != 5 || term.Reason != "" || len(term.RunningSessions()) != 1 {
		t.Errorf("terminal = %+v", term)
	}
	if _, err := DecodeGet([]byte(`{"address":"m5/t1","state":"live"}`)); err == nil {
		t.Error("a remote address decoded")
	}
}

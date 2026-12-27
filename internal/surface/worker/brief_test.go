package worker

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

const testMarker = "0a1b2c3d4e5f"

func TestNewMarkerShape(t *testing.T) {
	a, err := NewMarker()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewMarker()
	if err != nil {
		t.Fatal(err)
	}
	if !validMarker(a) || !validMarker(b) {
		t.Fatalf("markers %q, %q do not have the marker shape", a, b)
	}
	if a == b {
		t.Fatalf("two markers are equal: %q", a)
	}
}

func TestCheckBrief(t *testing.T) {
	long := strings.Repeat("x", MaxTypedBrief)
	cases := []struct {
		name string
		text string
		via  string
		ok   bool
	}{
		{"plain launch", "Fix the login bug.", ViaLaunch, true},
		{"launch keeps newlines and tabs", "Step 1\n\tStep 2", ViaLaunch, true},
		{"launch may start with a dash", "- item one", ViaLaunch, true},
		{"plain typed", "Now run the tests.", ViaTyped, true},
		{"empty", "  ", ViaTyped, false},
		{"typed newline is Enter", "one\ntwo", ViaTyped, false},
		{"typed carriage return", "one\rtwo", ViaTyped, false},
		{"typed tab", "one\ttwo", ViaTyped, false},
		{"escape sequence", "a\x1b[31mred", ViaLaunch, false},
		{"bidi override", "a\u202eb", ViaLaunch, false},
		{"zero width space", "a\u200bb", ViaTyped, false},
		{"invalid utf8", "a\xffb", ViaLaunch, false},
		{"typed leading dash", "-h", ViaTyped, false},
		{"typed slash command", "/review the diff", ViaTyped, false},
		{"typed slash command behind a space", " /clear", ViaTyped, false},
		{"typed bash mode", "!rm -rf x", ViaTyped, false},
		{"typed file picker", "@main.go read it", ViaTyped, false},
		{"launch may start with a slash", "/review the diff", ViaLaunch, true},
		{"typed too long with instruction", long, ViaTyped, false},
		{"launch too long", strings.Repeat("x", MaxLaunchBrief+1), ViaLaunch, false},
		{"unknown via", "x", "carrier-pigeon", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckBrief(c.text, c.via)
			if c.ok && err != nil {
				t.Fatalf("CheckBrief(%q, %s) = %v, want nil", c.text, c.via, err)
			}
			if !c.ok && !errors.Is(err, ErrInvalidBrief) {
				t.Fatalf("CheckBrief(%q, %s) = %v, want ErrInvalidBrief", c.text, c.via, err)
			}
		})
	}
}

func TestComposeTypedStaysOneLine(t *testing.T) {
	got := Compose("Run the tests.", testMarker, ViaTyped)
	if strings.ContainsAny(got, "\n\r\t") {
		t.Fatalf("typed brief %q holds a line break", got)
	}
	if err := CheckBrief(got, ViaTyped); err != nil {
		t.Fatalf("the composed typed brief fails its own check: %v", err)
	}
}

// The brief's own instruction, echoed on the worker's screen, must never
// read as the worker's report.
func TestFindReportIgnoresTheEcho(t *testing.T) {
	for _, via := range []string{ViaLaunch, ViaTyped} {
		brief := Compose("Fix the login bug.", testMarker, via)
		screen := "❯ " + strings.ReplaceAll(brief, "\n", "\n  ") + "\n\n⏺ Working on it.\n"
		if r, ok := FindReport(screen, testMarker); ok {
			t.Fatalf("%s: echo alone yielded report %q", via, r)
		}
	}
}

func TestFindReport(t *testing.T) {
	echo := "❯ " + Compose("Fix it.", testMarker, ViaTyped)
	cases := []struct {
		name   string
		screen string
		want   string
		ok     bool
	}{
		{
			name:   "claude bullet",
			screen: echo + "\n\n⏺ REPORT " + testMarker + ": fixed on feat/x, commit abc\n\n✻ Brewed for 2s\n",
			want:   "fixed on feat/x, commit abc", ok: true,
		},
		{
			name:   "indented last line of a longer message",
			screen: echo + "\n\n⏺ Done.\n\n  REPORT " + testMarker + ": opened PR #12\n",
			want:   "opened PR #12", ok: true,
		},
		{
			name:   "codex bullet and bold",
			screen: echo + "\n• **REPORT " + testMarker + ":** tests pass\n",
			want:   "tests pass", ok: true,
		},
		{
			name:   "wrapped onto indented lines",
			screen: echo + "\n\n⏺ REPORT " + testMarker + ": fixed the bug and\n  pushed feat/x\n\n─────\n❯ \n",
			want:   "fixed the bug and pushed feat/x", ok: true,
		},
		{
			name:   "banner rows after the report are not part of it",
			screen: echo + "\n\n⏺ REPORT " + testMarker + ": no PR\n  ▄ ▀ ▄ ▄ ▄▀▀▀▀▀▀▀▀▀▄▀▀▄▀▀▄ ▀▀\n",
			want:   "no PR", ok: true,
		},
		{
			name:   "a row indented past the text column is not a wrap",
			screen: echo + "\n\n⏺ REPORT " + testMarker + ": no PR\n      Claude Code v2.1.289\n",
			want:   "no PR", ok: true,
		},
		{
			name:   "codex wrap under bold report",
			screen: echo + "\n• **REPORT " + testMarker + ":** tests pass\n  on feat/x\n› \n",
			want:   "tests pass on feat/x", ok: true,
		},
		{
			name:   "last report wins",
			screen: echo + "\n⏺ REPORT " + testMarker + ": first\n⏺ REPORT " + testMarker + ": second\n",
			want:   "second", ok: true,
		},
		{
			name:   "another brief's marker",
			screen: echo + "\n⏺ REPORT ffffffffffff: not ours\n",
			ok:     false,
		},
		{
			name:   "a report before the echo is an earlier turn",
			screen: "⏺ REPORT " + testMarker + ": stale\n" + echo + "\n⏺ thinking\n",
			ok:     false,
		},
		{
			name:   "user echo line is not a report",
			screen: "❯ REPORT " + testMarker + ": typed by the user\n",
			ok:     false,
		},
		{
			name:   "no report yet",
			screen: echo + "\n⏺ Working.\n",
			ok:     false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := FindReport(c.screen, testMarker)
			if ok != c.ok || got != c.want {
				t.Fatalf("FindReport = %q, %v; want %q, %v", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestFindReportRefusesABadMarker(t *testing.T) {
	if _, ok := FindReport("⏺ REPORT .*: x\n", ".*"); ok {
		t.Fatal("a marker that is a regular expression matched")
	}
}

func TestFindReportCapsLength(t *testing.T) {
	screen := "⏺ REPORT " + testMarker + ": " + strings.Repeat("y", 3*maxReportRunes) + "\n"
	got, ok := FindReport(screen, testMarker)
	if !ok || len([]rune(got)) != maxReportRunes {
		t.Fatalf("report length %d, ok %v; want %d", len([]rune(got)), ok, maxReportRunes)
	}
}

func TestFindReport_StaticMarkerWidthAndShortCircuit(t *testing.T) {
	if 2*markerBytes != 12 {
		t.Fatalf("2*markerBytes = %d, want 12 to match reportLine's hex quantifier", 2*markerBytes)
	}
	noReportScreen := strings.Repeat("⏺ Running go test ./...\n", 40)
	allocs := testing.AllocsPerRun(50, func() {
		if _, ok := FindReport(noReportScreen, testMarker); ok {
			t.Fatal("unexpected report match")
		}
	})
	if allocs != 0 {
		t.Errorf("FindReport without marker allocated %.1f objects/call, want 0", allocs)
	}
}

// TestComposeLaunchCarriesTheWorkerRules pins forgectl's rule in every launch
// brief: never post a review marker, approve, or merge. It sits between the
// task and the report instruction.
func TestComposeLaunchCarriesTheWorkerRules(t *testing.T) {
	got := Compose("Fix the login bug.", testMarker, ViaLaunch)
	for _, want := range []string{"Never post a review marker", "Never approve or merge a pull request"} {
		if !strings.Contains(got, want) {
			t.Fatalf("launch brief lacks %q:\n%s", want, got)
		}
	}
	instruction, ok := strings.CutPrefix(got, LaunchPreamble+"\n\nFix the login bug.\n\n"+WorkerRules+"\n\n")
	if !ok || !strings.HasPrefix(instruction, "When you finish") {
		t.Fatalf("launch brief shape:\n%s", got)
	}
	if err := CheckBrief(got, ViaLaunch); err != nil {
		t.Fatalf("the composed launch brief fails its own check: %v", err)
	}
	// A typed follow-up goes to a worker given the rules at launch, and must
	// fit MaxTypedBrief: it carries the report instruction only.
	if typed := Compose("Run the tests.", testMarker, ViaTyped); strings.Contains(typed, WorkerRules) {
		t.Fatalf("typed brief carries the rules: %q", typed)
	}
}

// TestCommandRulesInEveryLaunchBrief pins the #1220 rule: a launch brief asks
// for commands an acceptEdits worker can run without a prompt, and a typed
// follow-up does not repeat it.
func TestCommandRulesInEveryLaunchBrief(t *testing.T) {
	got := Compose("Fix the login bug.", testMarker, ViaLaunch)
	for _, want := range []string{"no $(...), backticks or heredocs", "nothing under /tmp", "--trailer", "file-writing tool inside this worktree"} {
		if !strings.Contains(got, want) {
			t.Fatalf("launch brief lacks %q:\n%s", want, got)
		}
	}
	if typed := Compose("Run the tests.", testMarker, ViaTyped); strings.Contains(typed, CommandRules) {
		t.Fatalf("typed brief carries the command rules: %q", typed)
	}
	if n := utf8.RuneCountInString(Compose("x", strings.Repeat("0", 16), ViaTyped)); n > MaxTypedBrief {
		t.Fatalf("typed brief is %d characters", n)
	}
}

func TestProvenanceNote(t *testing.T) {
	const id = "0a1b2c3d-4e5f-4a6b-8c9d-0e1f2a3b4c5d"
	tests := []struct {
		name, id, machine string
		want              []string
		absent            []string
	}{
		{"both", id, "904dbab7f3dd", []string{`--trailer "Session-Id: ` + id + `"`, `--trailer "Machine: 904dbab7f3dd"`, "never run a command", "does not own"}, nil},
		{"machine only (no session id for the harness)", "", "904dbab7f3dd", []string{`--trailer "Machine: 904dbab7f3dd"`}, []string{"Session-Id"}},
		{"session only (host name unknown)", id, "", []string{`--trailer "Session-Id: ` + id + `"`}, []string{"Machine:"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ProvenanceNote(tt.id, tt.machine)
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Fatalf("note lacks %q: %s", w, got)
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(got, a) {
					t.Fatalf("note has %q: %s", a, got)
				}
			}
		})
	}
	if ProvenanceNote("", "") != "" {
		t.Fatal("a note with nothing known is not empty")
	}
}

// TestMachineDigest pins the cadence producer-tuple salt: the digest of
// a made-up host name: the first 12 hex of sha256("host.example" + salt).
func TestMachineDigest(t *testing.T) {
	if got := MachineDigest("host.example"); got != "904dbab7f3dd" {
		t.Fatalf("MachineDigest = %q", got)
	}
	if MachineDigest("") != "" {
		t.Fatal("an empty host name gave a digest")
	}
}

//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	netpkg "github.com/cameronsjo/forgectl/internal/net"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// scriptedHC is an hc for tests: a shell script that answers the argv the
// adapter sends in the shapes docs/measurements/hc-0.1.21.md records, and that
// really runs the command it is given, so a review here goes through the
// production runner, the bootstrap socket and the built forgectl binary. It
// proves nothing about a real hc beyond those recorded shapes.
//
// Each terminal is a directory under dir/t; dir/core holds the core id, and
// dir/calls gets one line per call.
const scriptedHC = `#!/bin/sh
D='@DIR@'
printf '%s\n' "$*" >> "$D/calls"
[ -e "$D/down" ] && { echo '{"error":{"kind":"internal","message":"no core"}}' >&2; exit 1; }
missing() { echo '{"error":{"kind":"not_found","message":"no terminal"}}' >&2; exit 3; }
for last in "$@"; do :; done
T="$D/t/$last"
record() {
	s=live; [ -e "$1/finished" ] && s=finished
	printf '{"address":"%s","created_ms":%s,"state":"%s","status":null,"turn":0,"labels":{%s}}' \
		"${1##*/}" "$(cat "$1/created")" "$s" "$(sed 's/^\([^=]*\)=\(.*\)$/"\1":"\2"/' "$1/labels" | paste -sd, -)"
}
case "$1" in
server) printf '{"core":{"id":"%s","name":"m"}}\n' "$(cat "$D/core")" ;;
run)
	n=$(( $(ls "$D/t" | wc -l) + 1 )); T="$D/t/t$n"; mkdir "$T"
	echo "170000000000$n" > "$T/created"; : > "$T/labels"
	while [ "$1" != -- ]; do
		case "$1" in --label) echo "$2" >> "$T/labels" ;; --cwd) cwd=$2 ;; esac; shift
	done
	( cd "$cwd" && env -i PATH="$PATH" CORE_ONLY=1 GH_TOKEN=the-cores sh -c "$2"; touch "$T/finished" ) </dev/null >/dev/null 2>&1 &
	echo $! > "$T/pid"
	printf '{"address":"t%s"}\n' "$n" ;;
get)
	case "$last" in */*) echo '{"error":{"kind":"internal","message":"no such machine"}}' >&2; exit 1 ;; esac
	[ -d "$T" ] || missing; record "$T" ;;
ls)
	printf '{"hidden_finished":0,"terminals":['; sep=
	for t in "$D"/t/*; do
		[ -d "$t" ] && grep -qxF "$last" "$t/labels" && { printf '%s' "$sep"; record "$t"; sep=,; }
	done
	[ -e "$D/remote" ] && printf '%s{"address":"m5/t7"}' "$sep"
	printf ']}\n' ;;
read) [ -d "$T" ] || missing; cat "$D/screen" ;;
kill) [ -d "$T" ] || missing; touch "$T/finished"; echo '{}' ;;
rm) [ -d "$T" ] || missing; mv "$T" "$D/removed-$last-$$"; echo '{}' ;;
*) echo "unscripted: $*" >&2; exit 9 ;;
esac
`

// hcBench is one scripted hc and the host that drives it.
type hcBench struct {
	dir  string
	host *hcReviewHost
	// attached is every address the host attached to, and attachPath the hc it ran.
	attached   []string
	attachPath string
	out        bytes.Buffer
}

// benchHcRunner reads through the real scrubbed runner and records an attach,
// which would need a terminal.
type benchHcRunner struct {
	exec.OSRunner
	b *hcBench
}

func (r benchHcRunner) RunInteractiveScrubbed(_ context.Context, name string, args ...string) error {
	if len(args) != 2 || args[0] != "attach" {
		return errors.New("unexpected interactive command: " + strings.Join(args, " "))
	}
	r.b.attachPath = name
	r.b.attached = append(r.b.attached, args[1])
	return nil
}

func newHcBench(t *testing.T) *hcBench {
	t.Helper()
	b := &hcBench{dir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(b.dir, "t"), 0o700); err != nil {
		t.Fatal(err)
	}
	b.write(t, "core", "core-1")
	bin := filepath.Join(t.TempDir(), "hc")
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(scriptedHC, "@DIR@", b.dir)), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	b.host = &hcReviewHost{
		adapter: func() (*hcadapter.Adapter, error) {
			return hcadapter.New(exec.NewOSSensitiveRunner(), bin, os.Getenv)
		},
		answers: func(context.Context) bool { return true },
		environ: os.Environ,
		space:   func(context.Context) string { return "sp1" },
		hc:      benchHcRunner{b: b},
		out:     &b.out,
		isTTY:   func() bool { return true },
		self:    builtBinPath,
	}
	return b
}

func (b *hcBench) write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (b *hcBench) read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(b.dir, name)) //nolint:gosec // G304: test-owned temp dir
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// terminals is the addresses hc holds.
func (b *hcBench) terminals(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(b.dir, "t"))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func (b *hcBench) waitFinished(t *testing.T, address string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !onDisk(filepath.Join(b.dir, "t", address, "finished")) {
		if time.Now().After(deadline) {
			t.Fatalf("terminal %s did not finish", address)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func onDisk(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// start starts a review that runs command.
func (b *hcBench) start(t *testing.T, name, command string) (pr.HostedReview, string) {
	t.Helper()
	ctx := context.Background()
	target, err := b.host.Target(ctx)
	if err != nil {
		t.Fatal(err)
	}
	review, err := b.host.Start(ctx, pr.ReviewSpec{Name: name, Target: target, Dir: t.TempDir(), Command: []string{"/bin/sh", "-c", command}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return review, target
}

const hcReviewName = "pr-v2-r-some-owner-some-repository-42-abcdefghijklmnopqrstuvwxyz234567"

func states(rows []pr.HostedReview) map[string]pr.ReviewState {
	out := map[string]pr.ReviewState{}
	for _, r := range rows {
		out[r.ID] = r.State
	}
	return out
}

func TestHcReviewHost_StartListFocusFinishEnd(t *testing.T) {
	ctx := context.Background()
	b := newHcBench(t)
	hold := filepath.Join(b.dir, "hold")
	b.write(t, "hold", "")
	review, target := b.start(t, hcReviewName, "while [ -e '"+hold+"' ]; do sleep 0.05; done")

	calls := b.read(t, "calls")
	var run string
	for _, line := range strings.Split(calls, "\n") {
		if strings.HasPrefix(line, "run ") {
			run = line
		}
	}
	for _, want := range []string{
		"--bg", "--outlive-parent", "--no-notify", "--label forgectl.review=abcdefghijklmnopqrstuvwxyz234567 ",
		"--label herdr.space=sp1 ", "--label forgectl.role=clean-room ",
	} {
		if !strings.Contains(run, want) {
			t.Errorf("hc run = %q, want %q", run, want)
		}
	}
	if strings.Contains(run, "--parent") || strings.Contains(run, "agent.") || strings.Contains(run, hold) {
		t.Errorf("hc run = %q, want no parent, no agent labels, and nothing of the reviewer's argv", run)
	}

	key := pr.ReviewKey{Name: hcReviewName, ID: review.ID}
	for name, known := range map[string][]pr.ReviewKey{
		"recorded": {key}, "crashed before the record": {{Name: hcReviewName, ID: target}}, "no record": nil,
	} {
		rows, err := b.host.List(ctx, known)
		if err != nil || len(rows) != 1 || rows[0].ID != review.ID || rows[0].State != pr.StateLive || !strings.HasPrefix(rows[0].Name, "pr-") {
			t.Errorf("List, %s = %+v, %v; want the one live review", name, rows, err)
		}
	}
	if err := b.host.Focus(ctx, review); err != nil || !slices.Equal(b.attached, []string{"t1"}) {
		t.Errorf("Focus = %v, attached %v", err, b.attached)
	}
	if !filepath.IsAbs(b.attachPath) || filepath.Base(b.attachPath) != "hc" {
		t.Errorf("attach ran %q, want the hc path the adapter resolved", b.attachPath)
	}
	b.host.isTTY = func() bool { return false }
	if err := b.host.Focus(ctx, review); err == nil || !strings.Contains(err.Error(), "hc attach t1") || len(b.attached) != 1 {
		t.Errorf("Focus off a terminal = %v, attached %v; want a refusal naming the command", err, b.attached)
	}

	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	b.waitFinished(t, "t1")
	found, err := b.host.Find(ctx, key)
	if err != nil || found.State != pr.StateFinished {
		t.Fatalf("Find = %+v, %v; want finished", found, err)
	}
	// hc attaches only to a live terminal. A finished review is printed, all of
	// it, with nothing in it able to drive this terminal, and off a terminal too.
	b.write(t, "screen", "Finding 1\n\x1b[31mFinding 2 é\n\n")
	if err := b.host.Focus(ctx, found); err != nil || b.out.String() != "Finding 1\n\\x1b[31mFinding 2 é\n" || len(b.attached) != 1 {
		t.Errorf("Focus on a finished review = %v, printed %q, attached %v; want its text", err, b.out.String(), b.attached)
	}
	if calls := b.read(t, "calls"); !strings.Contains(calls, "read --lines "+hcadapter.HistoryLines+" -- t1\n") {
		t.Errorf("calls:\n%s\nwant hc read with the history", calls)
	}
	if err := b.host.End(ctx, found); err != nil || len(b.terminals(t)) != 0 {
		t.Errorf("End = %v, terminals left %v", err, b.terminals(t))
	}
	if err := b.host.End(ctx, found); !errors.Is(err, pr.ErrReviewGone) {
		t.Errorf("End again = %v, want gone", err)
	}
	if _, err := b.host.Find(ctx, key); !errors.Is(err, pr.ErrReviewGone) {
		t.Errorf("Find = %v, want gone", err)
	}
}

// TestHcReviewHost_OnlyTheRecordedCoreProvesGone covers each answer that is not
// proof. None of them may read as gone.
func TestHcReviewHost_OnlyTheRecordedCoreProvesGone(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		change func(*testing.T, *hcBench)
		gone   bool
	}{
		"core has a new id, terminal still there": {func(t *testing.T, b *hcBench) { b.write(t, "core", "core-2") }, false},
		"core has a new id and no terminal": {func(t *testing.T, b *hcBench) {
			b.write(t, "core", "core-2")
			b.drop(t)
		}, false},
		"core does not answer":     {func(t *testing.T, b *hcBench) { b.write(t, "down", "") }, false},
		"every label rewritten":    {func(t *testing.T, b *hcBench) { b.write(t, "t/t1/labels", "x=y\n") }, false},
		"terminal removed":         {func(t *testing.T, b *hcBench) { b.drop(t) }, true},
		"address handed out again": {func(t *testing.T, b *hcBench) { b.write(t, "t/t1/created", "1800000000000") }, true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newHcBench(t)
			review, _ := b.start(t, hcReviewName, "exit 0")
			b.waitFinished(t, "t1")
			tc.change(t, b)
			key := pr.ReviewKey{Name: hcReviewName, ID: review.ID}
			_, err := b.host.Find(ctx, key)
			if err == nil || errors.Is(err, pr.ErrReviewGone) != tc.gone {
				t.Errorf("Find = %v, want gone = %v", err, tc.gone)
			}
			rows, err := b.host.List(ctx, []pr.ReviewKey{key})
			state, listed := states(rows)[review.ID]
			if unknown := err != nil || (listed && state == pr.StateUnknown); unknown == tc.gone {
				t.Errorf("List = %+v, %v; want gone = %v", rows, err, tc.gone)
			}
			if tc.gone {
				return
			}
			if err := b.host.End(ctx, review); err == nil || errors.Is(err, pr.ErrReviewGone) {
				t.Errorf("End = %v, want a refusal", err)
			}
		})
	}
}

// TestReviewEnvironment_TheReviewsOwnSettingsWin: a variable kept for the
// reviewer is still the caller's, so what the review sets or removes beats it.
func TestReviewEnvironment_TheReviewsOwnSettingsWin(t *testing.T) {
	got := envMap(reviewEnvironment(
		[]string{"CLAUDE_KEPT=caller", "CLAUDE_PINNED=caller", "CLAUDE_REMOVED=caller", "CLAUDE_OTHER=caller"},
		pr.ReviewSpec{
			Dir: "/w", Env: []string{"CLAUDE_PINNED=review"}, Unset: []string{"CLAUDE_REMOVED"},
			Keep: []string{"CLAUDE_KEPT", "CLAUDE_PINNED", "CLAUDE_REMOVED"},
		}))
	want := map[string]string{"PWD": "/w", "CLAUDE_KEPT": "caller", "CLAUDE_PINNED": "review"}
	if !maps.Equal(got, want) {
		t.Errorf("environment = %v, want %v", got, want)
	}
}

// drop removes t1 as `hc rm` would.
func (b *hcBench) drop(t *testing.T) {
	t.Helper()
	if err := os.Rename(filepath.Join(b.dir, "t", "t1"), filepath.Join(b.dir, "dropped")); err != nil {
		t.Fatal(err)
	}
}

// TestHcReviewHost_TwoReviewsWithOneName: a finished review and a new one for
// the same PR. The recorded one is picked; with nothing recorded, two refuse.
func TestHcReviewHost_TwoReviewsWithOneName(t *testing.T) {
	ctx := context.Background()
	b := newHcBench(t)
	first, _ := b.start(t, hcReviewName, "exit 0")
	b.waitFinished(t, "t1")
	second, secondTarget := b.start(t, hcReviewName, "sleep 5")
	if first.ID == second.ID {
		t.Fatal("two reviews share an identity")
	}
	for id, want := range map[string]string{first.ID: first.ID, second.ID: second.ID, secondTarget: second.ID} {
		if got, err := b.host.Find(ctx, pr.ReviewKey{Name: hcReviewName, ID: id}); err != nil || got.ID != want {
			t.Errorf("Find(%s) = %s, %v; want %s", id, got.ID, err, want)
		}
	}
	if _, err := b.host.Find(ctx, pr.ReviewKey{Name: hcReviewName}); !errors.Is(err, pr.ErrReviewAmbiguous) {
		t.Errorf("Find with nothing recorded = %v, want a refusal", err)
	}
	// A launch that crashed before hc created anything: neither terminal is its.
	unborn, err := b.host.Target(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.host.Find(ctx, pr.ReviewKey{Name: hcReviewName, ID: unborn}); !errors.Is(err, pr.ErrReviewGone) {
		t.Errorf("Find for a launch that created nothing = %v, want gone", err)
	}
}

func TestHcReviewHost_FindWithRecordedTerminalSkipsListing(t *testing.T) {
	ctx := context.Background()
	b := newHcBench(t)
	const otherA = "pr-v2-r-some-owner-some-repository-43-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const otherB = "pr-v2-r-some-owner-some-repository-44-cccccccccccccccccccccccccccccccc"
	r1, _ := b.start(t, hcReviewName, "exit 0")
	r2, _ := b.start(t, otherA, "exit 0")
	r3, _ := b.start(t, otherB, "exit 0")
	b.waitFinished(t, "t1")
	b.waitFinished(t, "t2")
	b.waitFinished(t, "t3")

	// Clear call log before Find: with a non-pending recorded ID, Find must
	// run only `server status --json` and `get --json -- t2` (2 hc calls, no ls).
	b.write(t, "calls", "")
	got, err := b.host.Find(ctx, pr.ReviewKey{Name: otherA, ID: r2.ID})
	if err != nil || got.ID != r2.ID || got.State != pr.StateFinished {
		t.Fatalf("Find = %+v, %v; want %s finished", got, err, r2.ID)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(b.read(t, "calls")), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "server ") || !strings.HasPrefix(lines[1], "get ") {
		t.Fatalf("Find ran %d hc call(s): %q; want [server ..., get ...]", len(lines), lines)
	}

	// List across multiple terminals fetches them concurrently via Reviews() and
	// preserves every terminal's record.
	rows, err := b.host.List(ctx, nil)
	if err != nil || len(rows) != 3 {
		t.Fatalf("List = %+v, %v; want 3 finished reviews", rows, err)
	}
	gotIDs := states(rows)
	for _, wantID := range []string{r1.ID, r2.ID, r3.ID} {
		if gotIDs[wantID] != pr.StateFinished {
			t.Errorf("List missing finished review %s in %+v", wantID, rows)
		}
	}
}

func TestHcReviewHost_StartRefusesAnotherCoreThanTheRecorded(t *testing.T) {
	ctx := context.Background()
	b := newHcBench(t)
	target, err := b.host.Target(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b.write(t, "core", "core-2")
	_, err = b.host.Start(ctx, pr.ReviewSpec{Name: hcReviewName, Target: target, Dir: t.TempDir(), Command: []string{"/bin/sh"}})
	if !errors.Is(err, pr.ErrReviewNotStarted) || len(b.terminals(t)) != 0 {
		t.Errorf("Start = %v, terminals %v; want nothing started", err, b.terminals(t))
	}
}

// TestHcReviewHost_AFailedStartIsNotStartedOnlyWhenTheTerminalIsGone: hc made
// the terminal but the reviewer never ran. The launch closes it, and says so.
func TestHcReviewHost_AFailedStartLeavesNoTerminal(t *testing.T) {
	ctx := context.Background()
	b := newHcBench(t)
	target, err := b.host.Target(ctx)
	if err != nil {
		t.Fatal(err)
	}
	notABinary := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(notABinary, []byte("\x00not a program"), 0o700); err != nil { //nolint:gosec // G306: executable on purpose
		t.Fatal(err)
	}
	_, err = b.host.Start(ctx, pr.ReviewSpec{Name: hcReviewName, Target: target, Dir: t.TempDir(), Command: []string{notABinary}})
	if !errors.Is(err, pr.ErrReviewNotStarted) || len(b.terminals(t)) != 0 {
		t.Errorf("Start = %v, terminals left %v; want the terminal closed and nothing started", err, b.terminals(t))
	}
}

func TestHcReviewHost_OpenShellTakesNoSlot(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SHELL", "/bin/sh")
	b := newHcBench(t)
	if err := b.host.OpenShell(ctx, hcReviewName, t.TempDir()); err != nil || !slices.Equal(b.attached, []string{"t1"}) {
		t.Fatalf("OpenShell = %v, attached %v", err, b.attached)
	}
	if rows, err := b.host.List(ctx, nil); err != nil || len(rows) != 0 {
		t.Errorf("List = %+v, %v; want a shell left out", rows, err)
	}
	b.host.isTTY = func() bool { return false }
	if err := b.host.OpenShell(ctx, hcReviewName, t.TempDir()); err == nil || len(b.terminals(t)) != 1 {
		t.Errorf("OpenShell off a terminal = %v, terminals %v; want a refusal that starts nothing", err, b.terminals(t))
	}
}

// TestHcReviewHost_ListNeverStartsACore: every hc command starts a core when
// none runs, so with none running `pr list` must run no hc command at all.
func TestHcReviewHost_ListNeverStartsACore(t *testing.T) {
	ctx := context.Background()
	recorded := pr.ReviewKey{Name: hcReviewName, ID: statusID}
	b := newHcBench(t)
	b.host.answers = func(context.Context) bool { return false }
	missing := &hcReviewHost{adapter: func() (*hcadapter.Adapter, error) { return nil, errHcNotOnPath }}
	for name, host := range map[string]*hcReviewHost{"no core": b.host, "no hc": missing} {
		rows, err := host.List(ctx, []pr.ReviewKey{recorded, {Name: "pr-never-started"}})
		if err != nil || len(rows) != 1 || rows[0].State != pr.StateUnknown {
			t.Errorf("%s: List = %+v, %v; want only the recorded review, as could not tell", name, rows, err)
		}
	}
	if onDisk(filepath.Join(b.dir, "calls")) {
		t.Errorf("hc was run: %s", b.read(t, "calls"))
	}
	if err := missing.Check(ctx); err == nil || !strings.Contains(err.Error(), "install herdr-core") {
		t.Errorf("Check without hc = %v, want how to install it", err)
	}
}

// TestHcReviewHost_IgnoresOtherMachinesTerminals: `hc ls` also lists the
// terminals of connected machines, as machine/t7. No record here can name one,
// so one that cannot be read must take no slot and block no teardown.
func TestHcReviewHost_IgnoresOtherMachinesTerminals(t *testing.T) {
	ctx := context.Background()
	b := newHcBench(t)
	b.write(t, "remote", "")
	if rows, err := b.host.List(ctx, nil); err != nil || len(rows) != 0 {
		t.Errorf("List = %+v, %v; want no review", rows, err)
	}
	crashed, err := b.host.Target(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.host.Find(ctx, pr.ReviewKey{Name: hcReviewName, ID: crashed}); !errors.Is(err, pr.ErrReviewGone) {
		t.Errorf("Find for a launch that created nothing = %v, want gone", err)
	}
	if calls := b.read(t, "calls"); strings.Contains(calls, "m5/t7") {
		t.Errorf("hc was asked about another machine's terminal:\n%s", calls)
	}
}

// TestHcReviewHost_FindsTheSpaceBeforeTheLaunch: the record says "launching"
// from right before Start until hc has the terminal, and a teardown in that gap
// reads the review as gone. The space lookup can take seconds, so Target does it.
func TestHcReviewHost_FindsTheSpaceBeforeTheLaunch(t *testing.T) {
	ctx := context.Background()
	b := newHcBench(t)
	asked := 0
	b.host.space = func(context.Context) string { asked++; return "sp1" }
	target, err := b.host.Target(ctx)
	if err != nil || asked != 1 {
		t.Fatalf("Target = %v, having looked up the space %d times; want once", err, asked)
	}
	if _, err := b.host.Start(ctx, pr.ReviewSpec{Name: hcReviewName, Target: target, Dir: t.TempDir(), Command: []string{"/bin/sh", "-c", "exit 0"}}); err != nil {
		t.Fatal(err)
	}
	if asked != 1 || !strings.Contains(b.read(t, "calls"), "--label herdr.space=sp1 ") {
		t.Errorf("space looked up %d times, calls:\n%s\nwant one lookup and its label on hc run", asked, b.read(t, "calls"))
	}
}

// TestPrCmd_WithNoHcRefusesBeforeAnything drives `forgectl pr` as it is wired.
func TestPrCmd_WithNoHcRefusesBeforeAnything(t *testing.T) {
	fakeClaudeBin(t)
	t.Setenv("PATH", t.TempDir())
	run := prepareRunner()
	sessions := t.TempDir()
	client := newPrClient(run, pr.WithSessionsDir(sessions))
	cmd := newPrCmdForClient(config.Config{}, client, netpkg.New(run), filepath.Join(t.TempDir(), "reviewed.json"), theme.Theme{})
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{"cameronsjo/forgectl#42"})
	err := cmd.ExecuteContext(context.Background())
	if !errors.Is(err, errHcNeededForReviews) {
		t.Fatalf("err = %v, want how to install herdr-core", err)
	}
	if entries, _ := os.ReadDir(sessions); len(entries) != 0 {
		t.Errorf("session dir holds %v, want nothing recorded", entries)
	}
	for _, call := range run.Calls {
		if call.Name == "git" || (call.Name == "gh" && slices.Contains(call.Args, "clone")) {
			t.Errorf("ran %s %v before refusing", call.Name, call.Args)
		}
	}
}

// TestPrClients_AllUseTheHcHost: pr.New without a host refuses every review, so
// no command may call it directly.
func TestPrClients_AllUseTheHcHost(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	direct := regexp.MustCompile(`\bpr\.New\(`)
	uses := map[string]int{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file) //nolint:gosec // G304: this package's own source
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if direct.MatchString(line) && file != "pr_host_hc.go" {
				t.Errorf("%s builds a pr client directly; use newPrClient", file)
			}
			if strings.Contains(line, "newPrClient(") && file != "pr_host_hc.go" {
				uses[file]++
			}
		}
	}
	for _, file := range []string{"pr.go", "status.go", "hub_header.go"} {
		if uses[file] == 0 {
			t.Errorf("%s does not use newPrClient", file)
		}
	}
}

// reviewerSaw is what one launch handed the reviewer.
type reviewerSaw struct {
	argv  []string
	dir   string
	set   map[string]string // what the launch sets
	unset []string          // what it removes
}

// TestHcLaunch_GivesTheReviewerWhatTheSpecSays launches each reviewer twice and
// compares the two. One half is the ReviewSpec a host is asked to start; the
// other is what the reviewer process itself found under hc, written down by the
// stub that stands in for it.
func TestHcLaunch_GivesTheReviewerWhatTheSpecSays(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			out := t.TempDir()
			dump := "env -0 > '" + out + "/env'; pwd -P > '" + out + "/pwd'; printf '%s\\0' \"$0\" \"$@\" > '" + out + "/argv'; touch '" + out + "/done'"
			bin := filepath.Join(t.TempDir(), agent)
			writeFakeClaude(t, bin, dump)
			t.Setenv("FORGECTL_"+strings.ToUpper(agent)+"_BIN", bin)

			// The caller's shell. The core the script starts has another GH_TOKEN.
			home := t.TempDir()
			for k, v := range map[string]string{
				"HOME": home, "GH_TOKEN": "gho_callers", "GH_ENTERPRISE_TOKEN": "ghe_callers", "ANTHROPIC_API_KEY": "sk-callers",
				"XDG_CONFIG_HOME": "relative/unusable", "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB": "0", "CLAUDE_CODE_SESSION_ID": "the-callers",
				"CLAUDECODE": "1", "HC_TERMINAL_ID": "t99", "FORGECTL_WORKER": "me", "FORGECTL_INBOX": "/in", "FORGECTL_LEDGER": "/led",
				"FORGECTL_DRAIN_WORKER": "1", "PWD": "/callers", "GIT_CONFIG_GLOBAL": os.DevNull,
			} {
				t.Setenv(k, v)
			}
			// What describes the launching session, or points git at its
			// repository. None of it may reach the reviewer.
			launchers := []string{
				"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_KEY_7", "GIT_EXTERNAL_DIFF",
				"GIT_EXEC_PATH", "GIT_ATTR_SOURCE", "GIT_NAMESPACE", "GIT_DIFF_OPTS",
				"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS",
				"OSC7577_TOKEN", "HC_SESSION", "HC_SOCKET", "HC_SCOPE", "HC_TERMINAL_SOCKET",
				"HERDR_ENV", "HERDR_SOCKET_PATH", "HERDR_SESSION", "HERDR_PANE_ID", "CMUX_SOCKET_PATH", "TMUX", "TMUX_PANE",
				"REX_SESSION", "REX_SERVER", "REX_BIN_DIR",
				"CODEX_THREAD_ID", "CODEX_SESSION_ID", "PI_SESSION_ID", "AI_AGENT",
				"FORGECTL_DESK_ITEM", "FORGECTL_DESK_ASKER", "FORGECTL_SESSIONS_DSN",
			}
			for _, k := range launchers {
				t.Setenv(k, "the-callers")
			}
			t.Setenv(paneMarkerEnv, "hc")
			t.Setenv(legacyHerdrPaneMarkerEnv, "1")
			// How the Claude reviewer reaches its model. It loads no settings
			// file that could bring these back, and no other reviewer needs them.
			providers := []string{
				"CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_SKIP_FOUNDRY_AUTH", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC",
				"CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_SKIP_MANTLE_AUTH", "CLAUDE_CODE_CLIENT_CERT", "CLAUDE_CODE_CLIENT_KEY_PASSPHRASE",
				"CLAUDE_CODE_PROXY_RESOLVES_HOSTS", "CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS", "CLAUDE_STREAM_FIRST_BYTE_TIMEOUT_MS",
			}
			shared := []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"}
			for _, k := range slices.Concat(providers, shared) {
				t.Setenv(k, "provider-setting")
			}
			// Kept only as a path the review can also deny reading.
			const clientKey = "/callers/client.key"
			t.Setenv("CLAUDE_CODE_CLIENT_KEY", clientKey)
			windowEnv := pr.WithWindowEnv(func() ([]string, error) { return []string{"HTTPS_PROXY=http://proxy:1", "NO_PROXY="}, nil })
			b := newHcBench(t)

			launch := func(host pr.ReviewHost) pr.Session {
				t.Helper()
				run := prLocalFakeRunner()
				if agent == "claude" {
					run = prepareRunner()
				}
				c := pr.New(run, pr.WithSessionsDir(t.TempDir()), pr.WithFindingsDir(t.TempDir()), windowEnv, pr.WithReviewHost(host))
				ctx := context.Background()
				var sess pr.Session
				var err error
				if agent == "claude" {
					sess, err = c.Prepare(ctx, pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 42}, pr.PrepareOpts{Agent: agent, Provenance: pr.ReviewProvenanceThirdParty})
				} else {
					sess, err = c.PrepareLocal(ctx, t.TempDir(), pr.PrepareLocalOpts{Agent: agent, Provenance: pr.ReviewProvenanceOperatorAuthored})
				}
				if err != nil {
					t.Fatalf("prepare: %v", err)
				}
				if _, err := c.Launch(ctx, sess, config.Config{}); err != nil {
					t.Fatalf("Launch: %v", err)
				}
				return sess
			}

			ledger := newReviewLedger()
			specSess := launch(ledger)
			want := specReviewer(ledger.started[0])
			hcSess := launch(b.host)
			deadline := time.Now().Add(10 * time.Second)
			for !onDisk(filepath.Join(out, "done")) {
				if time.Now().After(deadline) {
					t.Fatal("the reviewer never ran")
				}
				time.Sleep(10 * time.Millisecond)
			}
			b.waitFinished(t, "t1")
			env := envMap(strings.Split(readTestFile(t, filepath.Join(out, "env")), "\x00"))
			argv := strings.Split(strings.TrimSuffix(readTestFile(t, filepath.Join(out, "argv")), "\x00"), "\x00")

			// Random paths differ between two launches; name them alike.
			mask := func(s string, sess pr.Session, tmp string) string {
				for path, name := range map[string]string{sess.Workspace: "<workspace>", sess.FindingsDir: "<findings>", tmp: "<tmp>"} {
					if path != "" {
						s = strings.ReplaceAll(s, path, name)
					}
				}
				return regexp.MustCompile(`/\S+/review-settings\.json`).ReplaceAllString(s, "<settings>")
			}
			maskAll := func(args []string, sess pr.Session, tmp string) []string {
				masked := make([]string, 0, len(args))
				for _, a := range args {
					masked = append(masked, mask(a, sess, tmp))
				}
				return masked
			}
			specTmp, hcTmp := want.set["CLAUDE_CODE_TMPDIR"], env["CLAUDE_CODE_TMPDIR"]

			if g, w := maskAll(argv, hcSess, hcTmp), maskAll(want.argv, specSess, specTmp); !slices.Equal(g, w) {
				t.Errorf("argv under hc:\n%q\nin the spec:\n%q", g, w)
			}
			if got := strings.TrimSpace(readTestFile(t, filepath.Join(out, "pwd"))); got != hcSess.Workspace || want.dir != specSess.Workspace {
				t.Errorf("ran in %q, want the workspace %q", got, hcSess.Workspace)
			}
			for _, k := range slices.Sorted(maps.Keys(want.set)) {
				got, ok := env[k]
				if g, w := mask(got, hcSess, hcTmp), mask(want.set[k], specSess, specTmp); !ok || g != w {
					t.Errorf("%s = %q (set %v) under hc, %q in the spec", k, g, ok, w)
				}
			}
			for _, k := range want.unset {
				if v, ok := env[k]; ok {
					t.Errorf("%s = %q under hc; the spec unsets it", k, v)
				}
			}
			if agent == "claude" && (len(want.unset) == 0 || !slices.Contains(want.unset, "XDG_CONFIG_HOME") || specTmp == "" || want.set["CLAUDE_CODE_SUBPROCESS_ENV_SCRUB"] != "1") {
				t.Errorf("the spec unsets %v and sets %v: the comparison covers nothing", want.unset, want.set)
			}

			// The rest comes from the caller's shell, and only from there.
			for k, v := range map[string]string{
				"PATH": os.Getenv("PATH"), "HOME": home, "GH_TOKEN": "gho_callers", "ANTHROPIC_API_KEY": "sk-callers",
				"FORGECTL_DRAIN_WORKER": "1", "PWD": hcSess.Workspace, "GIT_CONFIG_GLOBAL": os.DevNull,
			} {
				if env[k] != v {
					t.Errorf("%s = %q, want the caller's %q", k, env[k], v)
				}
			}
			for _, k := range slices.Concat(providers, shared) {
				if want := agent == "claude" || slices.Contains(shared, k); (env[k] == "provider-setting") != want {
					t.Errorf("%s = %q, want the caller's = %v", k, env[k], want)
				}
			}
			if want := agent == "claude"; (env["CLAUDE_CODE_CLIENT_KEY"] == clientKey) != want {
				t.Errorf("CLAUDE_CODE_CLIENT_KEY = %q, want the caller's = %v", env["CLAUDE_CODE_CLIENT_KEY"], want)
			}
			for _, k := range append(launchers,
				"CORE_ONLY", "CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "HC_TERMINAL_ID", "FORGECTL_WORKER", "FORGECTL_INBOX", "FORGECTL_LEDGER",
				paneMarkerEnv, legacyHerdrPaneMarkerEnv,
			) {
				if v, ok := env[k]; ok {
					t.Errorf("%s = %q reached the reviewer", k, v)
				}
			}
			for _, secret := range []string{"_callers", "sk-callers", "provider-setting", "the-callers", "proxy:1", "--settings", bin} {
				if strings.Contains(b.read(t, "calls"), secret) {
					t.Errorf("an hc command line holds %q", secret)
				}
			}
		})
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: test-owned temp file
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func envMap(entries []string) map[string]string {
	out := map[string]string{}
	for _, e := range entries {
		if k, v, ok := strings.Cut(e, "="); ok {
			out[k] = v
		}
	}
	return out
}

// specReviewer is what spec asks a host to hand the reviewer.
func specReviewer(spec pr.ReviewSpec) reviewerSaw {
	return reviewerSaw{argv: spec.Command, dir: spec.Dir, set: envMap(spec.Env), unset: spec.Unset}
}

func TestReviewDisplayName_FitsHcAndKeepsTheNumber(t *testing.T) {
	tag := strings.Repeat("0123456789abcdef", 2)
	for _, name := range []string{
		hcReviewName,
		"pr-v2-l-local-deadbeef-abcdefghijklmnopqrstuvwxyz234567",
		"pr-v2-r-x-abcdefghijklmnopqrstuvwxyz234567",
	} {
		got := reviewDisplayName(name, tag)
		if err := hcadapter.CheckName(got); err != nil || !strings.HasSuffix(got, "-012345") {
			t.Errorf("reviewDisplayName(%q) = %q: %v", name, got, err)
		}
	}
	if got := reviewDisplayName(hcReviewName, tag); !strings.Contains(got, "repository-42") {
		t.Errorf("display name = %q, want the repository and number", got)
	}
}

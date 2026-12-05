// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/desk"
)

const testSessionID = "1e5af1a4-336d-4dd8-98a3-72947b0d8b02"

// deskDetailOf runs `desk status NAME --json [extra...]` and decodes it, both as
// the struct and as raw keys, so a null can be told from a zero value.
func deskDetailOf(t *testing.T, name string, extra ...string) (deskDetailJSON, map[string]json.RawMessage) {
	t.Helper()
	args := append([]string{"status", name, "--json"}, extra...)
	out, stderr, err := deskRun(t, deskDeps(), args...)
	wantExit(t, err, 0)
	var res deskDetailJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("detail: %v\n%s\nstderr %s", err, out, stderr)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	return res, raw
}

// wantNull asserts each key is present in raw with the value null.
func wantNull(t *testing.T, raw map[string]json.RawMessage, keys ...string) {
	t.Helper()
	for _, k := range keys {
		v, ok := raw[k]
		if !ok || string(v) != "null" {
			t.Errorf("%s = %s (present %v), want null", k, v, ok)
		}
	}
}

func stubGetwd(t *testing.T, dir string) {
	t.Helper()
	prev := deskGetwd
	deskGetwd = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deskGetwd = prev })
}

// treeSnapshot is every path under dir with its mode, size and mtime.
func treeSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %s %d %d\n", p, fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// A waiting item: the script fields are filled with or without --script, and
// only --script fills script itself.
func TestDeskDetail_ScriptIsOptIn(t *testing.T) {
	newDeskDir(t)
	name, sha := queueItem(t, "wait.sh", "echo wait\n")

	res, raw := deskDetailOf(t, name)
	wantNull(t, raw, "script", "output", "output_utf8")
	if res.ScriptSHA256 == nil || *res.ScriptSHA256 != sha {
		t.Errorf("script_sha256 = %v, want %s", res.ScriptSHA256, sha)
	}
	if res.ScriptUTF8 == nil || !*res.ScriptUTF8 || res.ScriptHiddenRunes == nil || *res.ScriptHiddenRunes != 0 {
		t.Errorf("script_utf8 %v hidden %v", res.ScriptUTF8, res.ScriptHiddenRunes)
	}
	if res.HashMatches == nil || !*res.HashMatches {
		t.Errorf("hash_matches = %v, want true", res.HashMatches)
	}
	if res.OutputCut {
		t.Error("output_cut true for a waiting item")
	}

	res, _ = deskDetailOf(t, name, "--script")
	if res.Script == nil || !strings.Contains(*res.Script, "# WHAT: a test item\n") || !strings.Contains(*res.Script, "echo wait\n") {
		t.Errorf("script = %v", res.Script)
	}
	if res.ScriptSHA256 == nil || *res.ScriptSHA256 != res.Item.SHA256 {
		t.Errorf("script_sha256 %v, item.sha256 %s", res.ScriptSHA256, res.Item.SHA256)
	}
}

// --script is for one item's JSON: without NAME or --json it is a usage error.
func TestDeskDetail_ScriptNeedsNameAndJSON(t *testing.T) {
	newDeskDir(t)
	name, _ := queueItem(t, "wait.sh", "echo wait\n")
	_, _, err := deskRun(t, deskDeps(), "status", "--json", "--script")
	wantExit(t, err, deskExitUsage)
	_, _, err = deskRun(t, deskDeps(), "status", name, "--script")
	wantExit(t, err, deskExitUsage)
}

// A U+202E counts as a hidden rune; an invalid byte makes script_utf8 false
// and shows as U+FFFD in script.
func TestDeskDetail_HiddenRunesAndInvalidUTF8(t *testing.T) {
	newDeskDir(t)
	bidi, _ := queueItem(t, "bidi.sh", "echo \u202eolleh\n")
	res, _ := deskDetailOf(t, bidi)
	if res.ScriptHiddenRunes == nil || *res.ScriptHiddenRunes == 0 {
		t.Errorf("script_hidden_runes = %v, want > 0", res.ScriptHiddenRunes)
	}
	if res.ScriptUTF8 == nil || !*res.ScriptUTF8 {
		t.Errorf("script_utf8 = %v, want true (U+202E is valid UTF-8)", res.ScriptUTF8)
	}
	bad, _ := queueItem(t, "bad.sh", "echo \xff\n")
	res, _ = deskDetailOf(t, bad, "--script")
	if res.ScriptUTF8 == nil || *res.ScriptUTF8 {
		t.Errorf("script_utf8 = %v, want false", res.ScriptUTF8)
	}
	if res.Script == nil || !strings.Contains(*res.Script, "echo \uFFFD\n") || !utf8.ValidString(*res.Script) {
		t.Errorf("script = %q", derefString(res.Script))
	}
}

func derefString(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// hash_matches per state: true for waiting and held, false for an item edited
// after it was queued (which stays in pending/), null for running, done,
// skipped and a hand-dropped item with no recorded hash.
func TestDeskDetail_HashMatchesByState(t *testing.T) {
	dir := newDeskDir(t)
	held, _ := queueItem(t, "held.sh", "# AFTER: 90-missing\necho held\n")
	edited, editedSHA := queueItem(t, "edited.sh", "echo edited\n")
	running, runningSHA := queueItem(t, "running.sh", "echo running\n")
	done, doneSHA := queueItem(t, "done.sh", "echo done\n")
	skipped, _ := queueItem(t, "skipped.sh", "echo skipped\n")

	d := openTestDesk(t, dir)
	_ = startRun(t, d, running, runningSHA, os.Getpid())
	finishRun(t, d, done, doneSHA, 0)
	_, _, err := deskRun(t, deskDeps(), "skip", skipped, "--reason", "not now")
	wantExit(t, err, 0)
	// Edited after every writable scan above, so status, which only reads,
	// sees it refused rather than a scan moving it to skipped/.
	editedPath := filepath.Join(dir, desk.DirPending, edited+".sh")
	if err := os.WriteFile(editedPath, []byte("# WHAT: a test item\n# WHY: a test\necho evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropped := "60-dropped"
	if err := os.WriteFile(filepath.Join(dir, desk.DirPending, dropped+".sh"), []byte("# WHAT: x\n# WHY: y\necho dropped\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, _ := deskDetailOf(t, held)
	if res.Item.State != string(desk.StateHeld) || res.HashMatches == nil || !*res.HashMatches {
		t.Errorf("held: state %s hash_matches %v, want held/true", res.Item.State, res.HashMatches)
	}
	res, _ = deskDetailOf(t, edited)
	if res.Item.State != string(desk.StateRefused) || res.HashMatches == nil || *res.HashMatches {
		t.Errorf("edited: state %s hash_matches %v, want refused/false", res.Item.State, res.HashMatches)
	}
	if res.Item.SHA256 != editedSHA {
		t.Errorf("edited: item.sha256 %s, want the queued %s", res.Item.SHA256, editedSHA)
	}
	if _, err := os.Stat(editedPath); err != nil {
		t.Errorf("status moved the edited item: %v", err)
	}
	for _, n := range []string{running, done, skipped, dropped} {
		_, raw := deskDetailOf(t, n)
		wantNull(t, raw, "hash_matches")
	}
	// A hand-dropped item has bytes to describe but no recorded hash.
	res, raw := deskDetailOf(t, dropped)
	wantNull(t, raw, "hash_matches")
	if res.ScriptSHA256 == nil {
		t.Error("hand-dropped: script_sha256 is null, want the bytes' hash")
	}
	// A skipped item's bytes are not described.
	_, raw = deskDetailOf(t, skipped)
	wantNull(t, raw, "script", "script_sha256", "script_utf8", "script_hidden_runes", "output", "output_utf8")
}

// A finished item: output is the log's tail, capped at 64 KiB and cut on a
// rune boundary, and script is the run record.
func TestDeskDetail_OutputIsTheCappedLogTail(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "long.sh", "echo long\n")
	finishRun(t, openTestDesk(t, dir), name, sha, 0)
	// Two-byte runes, then an odd-length tail, so the 64 KiB cut lands in
	// the middle of a rune.
	log := strings.Repeat("é", 100000) + "EN\n"
	if err := os.WriteFile(filepath.Join(dir, desk.DirDone, name+".log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	if (len(log)-deskOutputMax)%2 == 0 {
		t.Fatal("fixture: the cut lands on a rune start; the test proves nothing")
	}
	res, _ := deskDetailOf(t, name, "--script")
	if res.Output == nil || !res.OutputCut || res.OutputUTF8 == nil || !*res.OutputUTF8 {
		t.Fatalf("output %d bytes cut %v utf8 %v", len(derefString(res.Output)), res.OutputCut, res.OutputUTF8)
	}
	out := *res.Output
	if len(out) > deskOutputMax || len(out) != deskOutputMax-1 || !strings.HasPrefix(out, "é") || !strings.HasSuffix(out, "éEN\n") || !utf8.ValidString(out) {
		t.Errorf("output: %d bytes, starts %q, ends %q", len(out), out[:min(4, len(out))], out[max(0, len(out)-6):])
	}
	if res.Script == nil || !strings.Contains(*res.Script, "echo long\n") {
		t.Errorf("script = %q, want the run record", derefString(res.Script))
	}

	short, shortSHA := queueItem(t, "short.sh", "echo short\n")
	finishRun(t, openTestDesk(t, dir), short, shortSHA, 3)
	res, _ = deskDetailOf(t, short)
	if res.Output == nil || res.OutputCut || !strings.HasSuffix(*res.Output, "EXIT=3\n") {
		t.Errorf("short output %q cut %v", derefString(res.Output), res.OutputCut)
	}
}

// The cut boundary is exact: a log of exactly 64 KiB is whole (output_cut
// false), and one byte more is cut to the last 64 KiB.
func TestDeskDetail_OutputCutBoundary(t *testing.T) {
	dir := newDeskDir(t)
	for _, tc := range []struct {
		file    string
		size    int
		wantCut bool
	}{
		{"exact.sh", deskOutputMax, false},
		{"over.sh", deskOutputMax + 1, true},
	} {
		name, sha := queueItem(t, tc.file, "true\n")
		finishRun(t, openTestDesk(t, dir), name, sha, 0)
		log := "H" + strings.Repeat("x", tc.size-1)
		if err := os.WriteFile(filepath.Join(dir, desk.DirDone, name+".log"), []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		res, _ := deskDetailOf(t, name)
		if res.Output == nil || res.OutputCut != tc.wantCut || len(*res.Output) != deskOutputMax {
			t.Errorf("%d-byte log: output %d bytes, cut %v; want %d bytes, cut %v",
				tc.size, len(derefString(res.Output)), res.OutputCut, deskOutputMax, tc.wantCut)
		}
		if got := strings.HasPrefix(derefString(res.Output), "H"); got == tc.wantCut {
			t.Errorf("%d-byte log: first byte kept = %v, want %v", tc.size, got, !tc.wantCut)
		}
	}
}

// output reads done/NAME.log only: a batch step's private log under
// done/NAME.d/steps/ never reaches it.
func TestDeskDetail_OutputSkipsPrivateStepLogs(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "batchish.sh", "echo ok\n")
	finishRun(t, openTestDesk(t, dir), name, sha, 0)
	steps := filepath.Join(dir, desk.DirDone, name+".d", "steps")
	if err := os.MkdirAll(steps, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(steps, "p.log"), []byte("PRIVATE-STEP-LINE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, _ := deskDetailOf(t, name)
	if res.Output == nil || strings.Contains(*res.Output, "PRIVATE-STEP-LINE") {
		t.Errorf("output = %q", derefString(res.Output))
	}
}

// An item skipped as name-reused shows no output: done/NAME.log belongs to
// an earlier run of the same name.
func TestDeskDetail_NoOutputForANameReusedItem(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "reused.sh", "echo reused\n")
	d := openTestDesk(t, dir)
	run := startRun(t, d, name, sha, os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, desk.DirDone, name+".log"), []byte("EARLIER-RUN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run.Abandon(desk.SkipReused); err != nil {
		t.Fatal(err)
	}
	// A scan lists the earlier run's log as a done item too, and status NAME
	// finds that one first; build the skipped item's detail directly.
	ro, err := desk.OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })
	snap, err := ro.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Skipped) != 1 || snap.Skipped[0].Meta.SkipReason != desk.SkipReused {
		t.Fatalf("skipped = %+v", snap.Skipped)
	}
	only := &desk.Snapshot{Dir: snap.Dir, Taken: snap.Taken, Skipped: snap.Skipped}
	res, err := deskDetail(ro, only, name, deskNow().UTC(), true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != nil || res.OutputCut || res.OutputUTF8 != nil {
		t.Errorf("output %q cut %v utf8 %v; want null, false, null", derefString(res.Output), res.OutputCut, res.OutputUTF8)
	}
}

// staged carries what add recorded: the folder from getwd and a UUID-shaped
// session id; "" when they are not well-formed. The text form prints them.
func TestDeskDetail_Staged(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "desk")
	stubDeskEnv(t, map[string]string{"DESK_DIR": dir, "CLAUDE_CODE_SESSION_ID": testSessionID})
	stubGetwd(t, "/work/app")
	name, _ := queueItem(t, "staged.sh", "echo staged\n")
	res, raw := deskDetailOf(t, name)
	if res.Staged.Folder != "/work/app" || res.Staged.Session != testSessionID {
		t.Errorf("staged = %+v", res.Staged)
	}
	if got := jsonKeys(t, raw["staged"]); strings.Join(got, ",") != "folder,pane,session,terminal,terminal_core" {
		t.Errorf("staged keys = %v", got)
	}
	out, _, err := deskRun(t, deskDeps(), "status", name)
	wantExit(t, err, 0)
	for _, want := range []string{"staged_folder=/work/app\n", "staged_session=" + testSessionID + "\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("text detail lacks %q:\n%s", want, out)
		}
	}

	stubDeskEnv(t, map[string]string{"DESK_DIR": dir, "CLAUDE_CODE_SESSION_ID": "not-a-uuid"})
	stubGetwd(t, "relative/dir")
	name, _ = queueItem(t, "unstaged.sh", "echo unstaged\n")
	res, _ = deskDetailOf(t, name)
	if res.Staged != (deskStagedJSON{}) {
		t.Errorf("staged = %+v, want every field empty", res.Staged)
	}
	stubGetwd(t, "/work/\u202eppa")
	name, _ = queueItem(t, "bidi.sh", "echo bidi\n")
	if res, _ = deskDetailOf(t, name); res.Staged.Folder != "" {
		t.Errorf("staged.folder = %q, want empty for a bidi override", res.Staged.Folder)
	}
}

// item.run_by is the claim's run_by; "" for an item claimed with none.
func TestDeskDetail_RunBy(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "cli.sh", "echo cli\n")
	d := openTestDesk(t, dir)
	d.SetRunBy(desk.RunByCLI)
	finishRun(t, d, name, sha, 0)
	res, _ := deskDetailOf(t, name)
	if res.Item.RunBy != "cli" {
		t.Errorf("run_by = %q, want cli", res.Item.RunBy)
	}
	out, _, err := deskRun(t, deskDeps(), "status", name)
	wantExit(t, err, 0)
	if !strings.Contains(out, "run_by=cli\n") {
		t.Errorf("text detail lacks run_by=cli:\n%s", out)
	}

	plain, plainSHA := queueItem(t, "plain.sh", "echo plain\n")
	finishRun(t, openTestDesk(t, dir), plain, plainSHA, 0)
	if res, _ = deskDetailOf(t, plain); res.Item.RunBy != "" {
		t.Errorf("run_by = %q, want empty", res.Item.RunBy)
	}
}

// `desk status NAME --json --script` creates, moves and writes nothing, in
// every state.
func TestDeskDetail_StatusIsReadOnly(t *testing.T) {
	dir := newDeskDir(t)
	waiting, _ := queueItem(t, "wait.sh", "echo wait\n")
	edited, _ := queueItem(t, "edited.sh", "echo edited\n")
	done, doneSHA := queueItem(t, "done.sh", "echo done\n")
	finishRun(t, openTestDesk(t, dir), done, doneSHA, 0)
	if err := os.WriteFile(filepath.Join(dir, desk.DirPending, edited+".sh"), []byte("# WHAT: a\n# WHY: b\necho evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, desk.DirPending, "70-dropped.sh"), []byte("# WHAT: x\n# WHY: y\necho dropped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := treeSnapshot(t, dir)
	for _, n := range []string{waiting, edited, done, "70-dropped"} {
		deskDetailOf(t, n, "--script")
		if after := treeSnapshot(t, dir); after != before {
			t.Fatalf("status %s changed the desk:\nbefore\n%s\nafter\n%s", n, before, after)
		}
	}
}

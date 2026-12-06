//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
)

const (
	sessionMine   = "11111111-aaaa-4bbb-8ccc-000000000001"
	sessionTheirs = "22222222-aaaa-4bbb-8ccc-000000000002"
)

// asSession points DESK_DIR at dir and sets the Claude session id (none
// when sid is "").
func asSession(t *testing.T, dir, sid string, extra map[string]string) {
	t.Helper()
	env := map[string]string{"DESK_DIR": dir}
	if sid != "" {
		env["CLAUDE_CODE_SESSION_ID"] = sid
	}
	maps.Copy(env, extra)
	stubDeskEnv(t, env)
}

func askItem(t *testing.T, id string) ask.Item {
	t.Helper()
	out, _, err := deskRun(t, deskDeps(), "asks", "--json", id)
	wantExit(t, err, 0)
	var it ask.Item
	if err := json.Unmarshal([]byte(out), &it); err != nil {
		t.Fatalf("asks --json %s: %v\n%s", id, err, out)
	}
	return it
}

func TestDeskWithdraw_OwnAskClosesWithoutAnAnswer(t *testing.T) {
	dir := newDeskDir(t)
	n := stubAskNotifier(t)
	asSession(t, dir, sessionMine, map[string]string{"HC_TERMINAL_ID": "t9z"})
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "Approve the deploy", "--notify", "self")
	wantExit(t, err, 0)
	id := askID(t, out)
	// The output shows a 12-digit prefix, never the full token withdraw
	// checks (the store test pins what is stored).
	if it := askItem(t, id); it.Ask.Asker != ask.AskerToken(sessionMine)[:12]+"…" || ask.ValidAskerToken(it.Ask.Asker) {
		t.Fatalf("shown asker %q, want the session token's 12-digit prefix", it.Ask.Asker)
	}

	// Another session is refused (exit 4) and the ask stays open.
	asSession(t, dir, sessionTheirs, nil)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "not mine")
	wantExit(t, err, exitRefused)
	if !strings.Contains(err.Error(), "--from-other") {
		t.Fatalf("refusal %q does not name --from-other", err)
	}
	if it := askItem(t, id); it.State != ask.StateOpen {
		t.Fatalf("state after a refused withdraw: %s", it.State)
	}

	asSession(t, dir, sessionMine, map[string]string{"HC_TERMINAL_ID": "t9z"})
	out, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "finished in PR 12")
	wantExit(t, err, 0)
	if !strings.Contains(out, "state=withdrawn") {
		t.Fatalf("withdraw out %q", out)
	}
	if len(n.sends) != 0 {
		t.Fatalf("a withdraw notified the asker: %q", n.sends)
	}

	// No answer can follow.
	_, _, err = deskRun(t, deskDeps(), "respond", id, "done")
	wantExit(t, err, 1)
	_, _, err = deskRun(t, deskDeps(), "respond", id, "withdrawn")
	wantExit(t, err, deskExitUsage)

	// The open list drops it; --all shows it with the reason.
	out, _, err = deskRun(t, deskDeps(), "asks")
	wantExit(t, err, 0)
	if strings.Contains(out, id) {
		t.Fatalf("asks still lists a withdrawn ask:\n%s", out)
	}
	out, _, err = deskRun(t, deskDeps(), "asks", "--all")
	wantExit(t, err, 0)
	if !strings.Contains(out, id) || !strings.Contains(out, "withdrawn: finished in PR 12") {
		t.Fatalf("asks --all does not show the withdrawal:\n%s", out)
	}
	it := askItem(t, id)
	if it.State != ask.StateWithdrawn || it.Answer != nil || it.Withdrawal == nil || it.Withdrawal.Text != "finished in PR 12" || it.Withdrawal.FromOther {
		t.Fatalf("item %+v", it)
	}
}

// Every output path shows a prefix of the asker token, never the full value
// desk withdraw checks.
func TestDeskAskOutputsNeverPrintTheFullToken(t *testing.T) {
	dir := newDeskDir(t)
	stubAskNotifier(t)
	asSession(t, dir, sessionMine, nil)
	full := ask.AskerToken(sessionMine)
	check := func(what, out string) {
		t.Helper()
		if strings.Contains(out, full) {
			t.Fatalf("%s printed the full asker token:\n%s", what, out)
		}
		if !strings.Contains(out, full[:12]) {
			t.Fatalf("%s lacks the token prefix:\n%s", what, out)
		}
	}
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "one", "--json")
	wantExit(t, err, 0)
	check("ask --json", out)
	var a ask.Ask
	if jerr := json.Unmarshal([]byte(out), &a); jerr != nil {
		t.Fatal(jerr)
	}
	out, _, err = deskRun(t, deskDeps(), "respond", "--json", a.ID, "snooze", "1h")
	wantExit(t, err, 0)
	check("respond --json", out)
	out, _, err = deskRun(t, deskDeps(), "asks", "--all", "--json")
	wantExit(t, err, 0)
	check("asks --all --json", out)
	out, _, err = deskRun(t, deskDeps(), "withdraw", "--json", a.ID, "--reason", "done")
	wantExit(t, err, 0)
	check("withdraw --json", out)
	out, _, err = deskRun(t, deskDeps(), "watch", "--responses", a.ID, "--deadline", "5")
	wantExit(t, err, deskExitWithdrawn)
	check("watch --responses", out)
}

func TestDeskWatchResponses_WithdrawnFailsClosed(t *testing.T) {
	dir := newDeskDir(t)
	stubAskNotifier(t)
	asSession(t, dir, sessionMine, nil)
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "Approve the deploy")
	wantExit(t, err, 0)
	id := askID(t, out)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "no longer needed")
	wantExit(t, err, 0)

	out, _, err = deskRun(t, deskDeps(), "watch", "--responses", id, "--deadline", "5")
	wantExit(t, err, deskExitWithdrawn)
	var line askWatchLine
	if jerr := json.Unmarshal([]byte(strings.TrimSpace(out)), &line); jerr != nil {
		t.Fatalf("watch line %q: %v", out, jerr)
	}
	if line.Ask != id || line.Response.Kind != ask.KindWithdrawn || line.State != ask.StateWithdrawn || line.Response.Text != "no longer needed" {
		t.Fatalf("watch line = %+v", line)
	}
	if !strings.Contains(err.Error(), "withdrawn") || !strings.Contains(err.Error(), "not an answer") {
		t.Fatalf("watch error %q", err)
	}
}

func TestDeskWithdraw_FromOtherIsLogged(t *testing.T) {
	dir := newDeskDir(t)
	stubAskNotifier(t)
	asSession(t, dir, sessionMine, nil)
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "x")
	wantExit(t, err, 0)
	id := askID(t, out)
	asSession(t, dir, sessionTheirs, nil)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "orchestrator cleanup", "--from-other")
	wantExit(t, err, 0)
	out, _, err = deskRun(t, deskDeps(), "asks", id)
	wantExit(t, err, 0)
	if !strings.Contains(out, "state=withdrawn") || !strings.Contains(out, "orchestrator cleanup") || !strings.Contains(out, "from another session") {
		t.Fatalf("detail lacks the from-other withdrawal:\n%s", out)
	}
}

func TestDeskWithdraw_AskWithNoTokenNeedsFromOther(t *testing.T) {
	dir := newDeskDir(t)
	stubAskNotifier(t)
	asSession(t, dir, "", nil)
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "made before withdraw existed")
	wantExit(t, err, 0)
	id := askID(t, out)
	asSession(t, dir, sessionMine, nil)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "done")
	wantExit(t, err, exitRefused)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "done", "--from-other")
	wantExit(t, err, 0)
}

func TestDeskWithdraw_NoSessionIDNeedsFromOther(t *testing.T) {
	dir := newDeskDir(t)
	stubAskNotifier(t)
	asSession(t, dir, sessionMine, nil)
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "x")
	wantExit(t, err, 0)
	id := askID(t, out)
	asSession(t, dir, "", nil)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "done")
	wantExit(t, err, exitRefused)
}

func TestDeskWithdraw_Usage(t *testing.T) {
	dir := newDeskDir(t)
	stubAskNotifier(t)
	asSession(t, dir, sessionMine, nil)
	out, _, err := deskRun(t, deskDeps(), "ask", "--title", "x")
	wantExit(t, err, 0)
	id := askID(t, out)
	for _, args := range [][]string{
		{"withdraw", id},
		{"withdraw", id, "--reason", "  "},
		{"withdraw", id, "--reason", "two\nlines"},
		{"withdraw", "Not An Id", "--reason", "x"},
	} {
		_, _, err := deskRun(t, deskDeps(), args...)
		if ExitCode(err) != deskExitUsage {
			t.Errorf("%q: err %v (exit %d), want usage", args, err, ExitCode(err))
		}
	}
	// A malformed token in the transport variable is refused, never ignored.
	asSession(t, dir, "", map[string]string{deskAskerEnv: "zz"})
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "x")
	wantExit(t, err, deskExitUsage)
}

// stubDeskHost stands in for ssh by running the remote command in-process
// against a host desk: a real /bin/sh splits the quoted words (so quoting
// is tested, not assumed), the leading env assignments become the host's
// environment, and the rest runs as "forgectl desk ...". No real ssh runs.
func stubDeskHost(t *testing.T, hostDir string) *[][]string {
	t.Helper()
	calls := &[][]string{}
	prev := deskRemoteRun
	deskRemoteRun = func(_ context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		i := slices.Index(argv, "m5")
		if i < 0 {
			t.Fatalf("argv %q has no host", argv)
		}
		script := `for a in ` + strings.Join(argv[i+1:], " ") + `; do printf '%s\0' "$a"; done`
		raw, err := osexec.CommandContext(t.Context(), "/bin/sh", "-c", script).Output() //nolint:gosec // G204: the words are quoted by the code under test; the test asserts nothing in them runs
		if err != nil {
			t.Fatal(err)
		}
		words := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
		*calls = append(*calls, words)
		if words[0] != "env" {
			t.Fatalf("remote command %q does not start with env", words)
		}
		env := map[string]string{"DESK_DIR": hostDir}
		j := 1
		for ; j < len(words) && strings.Contains(words[j], "=") && !strings.HasPrefix(words[j], "-"); j++ {
			k, v, _ := strings.Cut(words[j], "=")
			env[k] = v
		}
		if words[j] != "forgectl" || words[j+1] != "desk" {
			t.Fatalf("remote command %q", words)
		}
		prevGet := deskGetenv
		deskGetenv = func(k string) string { return env[k] }
		defer func() { deskGetenv = prevGet }()
		cmd := newDeskCmd(deskDeps())
		cmd.SetOut(stdout)
		cmd.SetErr(stderr)
		cmd.SetIn(stdin)
		cmd.SetArgs(words[j+2:])
		// The real binary prints its error on stderr; so does this stand-in.
		err = cmd.ExecuteContext(t.Context())
		if err == nil {
			return 0, nil
		}
		if err.Error() != "" {
			_, _ = io.WriteString(stderr, err.Error()+"\n")
		}
		return ExitCode(err), nil
	}
	t.Cleanup(func() { deskRemoteRun = prev })
	return calls
}

func TestDeskWithdraw_RemoteChecksTheTokenOnTheHost(t *testing.T) {
	stubAskNotifier(t)
	hostDir := filepath.Join(t.TempDir(), "hostdesk")
	calls := stubDeskHost(t, hostDir)
	client := func(sid string) {
		env := map[string]string{deskAsksHostEnv: "m5"}
		if sid != "" {
			env["CLAUDE_CODE_SESSION_ID"] = sid
		}
		stubDeskEnv(t, env)
	}
	client(sessionMine)
	out, errOut, err := deskRun(t, deskDeps(), "ask", "--title", "Approve the deploy")
	if err != nil {
		t.Fatalf("remote ask: %v\n%s", err, errOut)
	}
	id := askID(t, out)
	if got := (*calls)[0]; !slices.Contains(got, deskAskerEnv+"="+ask.AskerToken(sessionMine)) || slices.Contains(got, sessionMine) {
		t.Fatalf("remote ask words %q: want the token in the env, never the session id", got)
	}

	// Another session, through ssh: the host refuses it.
	client(sessionTheirs)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "not mine")
	wantExit(t, err, exitRefused)
	// No session at all, through ssh: refused too.
	client("")
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", "not mine")
	wantExit(t, err, exitRefused)

	// The asker, with a hostile reason: it arrives byte for byte, and nothing
	// in it runs on the host's shell.
	marker := filepath.Join(t.TempDir(), "pwned")
	reason := "it's \"done\"; $(touch " + marker + ") `touch " + marker + "` ; rm -rf ~ --from-other"
	client(sessionMine)
	_, _, err = deskRun(t, deskDeps(), "withdraw", id, "--reason", reason)
	wantExit(t, err, 0)
	if _, serr := os.Stat(marker); serr == nil {
		t.Fatal("the reason ran on the host's shell")
	}
	words := (*calls)[len(*calls)-1]
	if !slices.Contains(words, "--reason="+reason) {
		t.Fatalf("remote words %q lack the reason", words)
	}

	var buf bytes.Buffer
	err = deskRunTo(t, deskDeps(), &buf, io.Discard, "asks", "--json", id)
	wantExit(t, err, 0)
	var it ask.Item
	if jerr := json.Unmarshal(buf.Bytes(), &it); jerr != nil {
		t.Fatal(jerr)
	}
	if it.State != ask.StateWithdrawn || it.Withdrawal == nil || it.Withdrawal.Text != reason || it.Withdrawal.FromOther {
		t.Fatalf("host item %+v", it)
	}

	// The watcher through ssh fails closed too.
	_, _, err = deskRun(t, deskDeps(), "watch", "--responses", id, "--deadline", "5")
	wantExit(t, err, deskExitWithdrawn)
}

func TestDeskWithdraw_RemoteRefusesBadInputLocally(t *testing.T) {
	stubAskNotifier(t)
	for _, args := range [][]string{
		{"withdraw", "$(id)", "--reason", "x"},
		{"withdraw", "ask-1a2b3c4d"},
	} {
		stubDeskEnv(t, map[string]string{deskAsksHostEnv: "m5", "CLAUDE_CODE_SESSION_ID": sessionMine})
		calls := stubDeskRemote(t, 0, "")
		_, _, err := deskRun(t, deskDeps(), args...)
		if ExitCode(err) != deskExitUsage {
			t.Fatalf("%q: err %v, want a usage error", args, err)
		}
		if len(*calls) != 0 {
			t.Fatalf("%q reached ssh", args)
		}
	}
}

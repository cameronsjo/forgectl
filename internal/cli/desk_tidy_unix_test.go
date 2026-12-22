// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
)

// tidyDeps answers gh api for pull requests from merged; one not in it fails.
func tidyDeps(merged map[string]bool) (module.Deps, *exec.FakeRunner) {
	run := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		if name != "gh" || len(args) != 4 || args[0] != "api" || args[2] != "--jq" || args[3] != ".merged" {
			return "", fmt.Errorf("unexpected %s %v", name, args)
		}
		v, ok := merged[args[1]]
		if !ok {
			return "", errors.New("HTTP 404")
		}
		return fmt.Sprintln(v), nil
	}}
	return module.Deps{Runner: run}, run
}

func askUntil(t *testing.T, title string, refs ...string) string {
	t.Helper()
	args := []string{"ask", "--title", title}
	for _, r := range refs {
		args = append(args, "--until-merged", r)
	}
	out, _, err := deskRun(t, deskDeps(), args...)
	wantExit(t, err, 0)
	return askID(t, out)
}

func askState(t *testing.T, id string) ask.Item {
	t.Helper()
	out, _, err := deskRun(t, deskDeps(), "asks", id, "--json")
	wantExit(t, err, 0)
	var it ask.Item
	if err := json.Unmarshal([]byte(out), &it); err != nil {
		t.Fatalf("asks --json %q: %v", out, err)
	}
	return it
}

// Only an ask whose every named pull request has merged closes, as withdrawn
// and never as answered; nobody is notified and its watcher exits 79.
func TestDeskTidy_WithdrawsOnlyWhatMerged(t *testing.T) {
	newDeskDir(t)
	n := stubAskNotifier(t)
	stubDeskEnv(t, map[string]string{"DESK_DIR": deskDirFromEnv(t), "HC_TERMINAL_ID": "t9z"})
	done := askUntil(t, "Approve the merge", "acme/widget#1")
	both := askUntil(t, "Two parts", "acme/widget#1", "acme/widget#2")
	closed := askUntil(t, "Closed unmerged", "acme/widget#3")
	gone := askUntil(t, "Unreadable", "acme/widget#4")
	plain := askUntil(t, "No pull request")
	answered := askUntil(t, "Answered already", "acme/widget#1")
	_, _, err := deskRun(t, deskDeps(), "respond", answered, "done")
	wantExit(t, err, 0)

	deps, run := tidyDeps(map[string]bool{"repos/acme/widget/pulls/1": true, "repos/acme/widget/pulls/2": false, "repos/acme/widget/pulls/3": false})
	out, _, err := deskRun(t, deps, "tidy", "--json")
	wantExit(t, err, 1) // #4 could not be read
	var got deskTidyJSON
	if jerr := json.Unmarshal([]byte(out), &got); jerr != nil {
		t.Fatalf("tidy --json %q: %v", out, jerr)
	}
	if len(got.Withdrawn) != 1 || got.Withdrawn[0].Ask != done || got.Waiting != 3 || !slices.Equal(got.Unread, []string{"acme/widget#4"}) {
		t.Fatalf("tidy = %+v", got)
	}
	// #1 is read once for the asks that share it.
	if len(run.Calls) != 4 {
		t.Errorf("%d gh calls, want 4: %v", len(run.Calls), run.Calls)
	}
	it := askState(t, done)
	if it.State != ask.StateWithdrawn || it.Answer != nil || it.Withdrawal == nil || it.Withdrawal.Text != "merged: acme/widget#1" ||
		it.Withdrawal.Via != ask.ViaTidy || it.Withdrawal.Origin != ask.OriginAgent {
		t.Errorf("tidied ask = %+v", it)
	}
	for _, id := range []string{both, closed, gone, plain} {
		if it := askState(t, id); it.State != ask.StateOpen {
			t.Errorf("%s (%s) is %s, want open", id, it.Ask.Title, it.State)
		}
	}
	if it := askState(t, answered); it.State != ask.StateAnswered {
		t.Errorf("an answered ask became %s", it.State)
	}
	if len(n.sends) != 0 {
		t.Errorf("tidy notified: %q", n.sends)
	}
	_, _, err = deskRun(t, deskDeps(), "watch", "--responses", done, "--deadline", "5")
	wantExit(t, err, 79)

	// Again: nothing left to withdraw, and with none to read it calls no gh.
	deps, run = tidyDeps(map[string]bool{"repos/acme/widget/pulls/1": true, "repos/acme/widget/pulls/2": false, "repos/acme/widget/pulls/3": false, "repos/acme/widget/pulls/4": false})
	out, _, err = deskRun(t, deps, "tidy")
	wantExit(t, err, 0)
	if out != "waiting=3\n" || len(run.Calls) == 0 {
		t.Errorf("second tidy = %q", out)
	}
}

func TestDeskAsk_UntilMergedRefusesABadRef(t *testing.T) {
	newDeskDir(t)
	stubAskNotifier(t)
	for _, ref := range []string{"", "widget#1", "acme/widget", "acme/widget#0", "acme/..#1", "acme/widget#1/../../x", "https://github.com/acme/widget/pull/1", "acme/widget#1 ", "-x/y#1"} {
		_, _, err := deskRun(t, deskDeps(), "ask", "--title", "x", "--until-merged", ref)
		if ExitCode(err) != deskExitUsage || err == nil {
			t.Errorf("--until-merged %q: %v, want a usage error", ref, err)
		}
	}
	args := []string{"ask", "--title", "x"}
	for i := range ask.MaxUntilMerged + 1 {
		args = append(args, "--until-merged", fmt.Sprintf("acme/widget#%d", i+1))
	}
	_, _, err := deskRun(t, deskDeps(), args...)
	wantExit(t, err, deskExitUsage)
}

func TestDeskTidy_Remote(t *testing.T) {
	stubAskNotifier(t)
	stubDeskEnv(t, map[string]string{deskAsksHostEnv: "m5"})
	calls := stubDeskRemote(t, 0, "")
	_, _, err := deskRun(t, deskDeps(), "tidy", "--json")
	wantExit(t, err, 0)
	_, _, err = deskRun(t, deskDeps(), "ask", "--title", "x", "--until-merged", "acme/widget#1")
	wantExit(t, err, 0)
	if len(*calls) != 2 {
		t.Fatalf("%d calls", len(*calls))
	}
	if got := remoteWords(t, (*calls)[0]); !slices.Equal(got, []string{"tidy", "--json"}) {
		t.Errorf("tidy words %q", got)
	}
	if got := strings.Join(remoteWords(t, (*calls)[1]), " "); !strings.Contains(got, "--until-merged=acme/widget#1") {
		t.Errorf("ask words %q", got)
	}
}

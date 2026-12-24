//go:build unix

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/events"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/surface"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// feedOf is session's feed under stateHome, each event as "kind worker".
func feedOf(t *testing.T, stateHome, session string) []string {
	t.Helper()
	evs, _, skipped, err := events.NewStore(filepath.Join(stateHome, "forgectl")).Feed(session, 0)
	if err != nil || skipped != 0 {
		t.Fatalf("feed: skipped %d, %v", skipped, err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind+" "+e.Worker)
	}
	return out
}

// TestWorkerTransitionsReachTheOwnersFeed drives a launched worker's own hook
// events, in the worker's environment, and reads the launching session's feed.
//
// Mutations that turn it red: drop OwnerSession in workerMail.register, open
// the events store under the worker's XDG_STATE_HOME, or drop Report in
// runSurfaceEvent.
func TestWorkerTransitionsReachTheOwnersFeed(t *testing.T) {
	const owner = "0f0e0d0c-1111-4222-8333-444455556666"
	socket, _ := claudeInbox(t)
	stateHome := launcherSession(t, socket)
	t.Setenv(claudeSessionIDEnv, owner)
	inv, _ := hcWorkerInvocation(t, "w1", "claude", nil)
	becomeWorker(t, inv.Env)
	t.Setenv(claudeSessionIDEnv, "the-workers-own-session")

	marker, err := worker.NewMarker()
	if err != nil {
		t.Fatal(err)
	}
	stop := func(message string) string {
		b, err := json.Marshal(map[string]string{"hook_event_name": "Stop", "last_assistant_message": message})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	report := "Fixed.\n\nREPORT " + marker + ": worker=evil forgectl on feat/w1"
	const prompt = `{"hook_event_name":"UserPromptSubmit"}`
	const dialog = `{"hook_event_name":"Notification","notification_type":"permission_prompt"}`
	var want []string
	for _, step := range []struct{ payload, kind string }{
		{prompt, ""},
		{dialog, events.KindWorkerBlocked},
		{dialog, events.KindWorkerBlocked}, // a second dialog in one turn
		{stop("still going"), events.KindWorkerIdle},
		{stop("still going"), ""}, // no new turn
		{prompt, ""},
		{stop(report), events.KindWorkerDone},
		{stop(report), ""},
		{prompt, ""},
		{stop(report), events.KindWorkerIdle}, // the same report again
		{prompt, ""},
		{`{"hook_event_name":"StopFailure","error":"rate_limit"}`, events.KindWorkerBlocked},
	} {
		if out, errOut, code := runSurface(t, step.payload, "event", "--harness", "claude"); code != 0 || out != "" {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", step.payload, code, out, errOut)
		}
		if step.kind != "" {
			want = append(want, step.kind+" w1")
		}
		if got := feedOf(t, stateHome, owner); !slices.Equal(got, want) {
			t.Fatalf("after %s the feed is %q, want %q", step.payload, got, want)
		}
	}
	if got := feedOf(t, stateHome, "the-workers-own-session"); len(got) != 0 {
		t.Errorf("the worker's own session got %q", got)
	}

	// An older launch of the name changes nothing.
	t.Setenv(mail.EnvLaunch, "another-launch")
	if _, errOut, code := runSurface(t, dialog, "event", "--harness", "claude"); code != 0 {
		t.Fatalf("exit %d, %s", code, errOut)
	}
	noteWorkerExit([]string{mail.EnvLedger + "=" + envValue(inv.Env, mail.EnvLedger), mail.EnvWorker + "=w1", mail.EnvLaunch + "=x"}, nil)
	if got := feedOf(t, stateHome, owner); !slices.Equal(got, want) {
		t.Errorf("another launch wrote to the feed: %q", got)
	}

	// A session the worker launches is not the worker, so its end is not the
	// worker's.
	for _, kv := range inv.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "FORGECTL_") {
			t.Setenv(k, v)
		}
	}
	nested := surfaceInvocationRequest(config.LaunchConfig{}, t.TempDir(), nil, nil, "claude")
	if envValue(nested.BaseEnv, mail.EnvWorker) != "w1" {
		t.Fatal("the nested launch does not carry the worker's name, so this proves nothing")
	}
	runTrampoline(t, nested.BaseEnv, "exit 1", 1)
	if got := feedOf(t, stateHome, owner); !slices.Equal(got, want) {
		t.Errorf("a session the worker launched wrote to the feed: %q", got)
	}

	// The program ends: the trampoline that reaps it writes the last event.
	exit := func(when, script string, code int, kind string) {
		t.Helper()
		runTrampoline(t, inv.Env, script, code)
		if kind != "" {
			want = append(want, kind+" w1")
		}
		if got := feedOf(t, stateHome, owner); !slices.Equal(got, want) {
			t.Errorf("%s the feed is %q, want %q", when, got, want)
		}
	}
	exit("after a crash", "exit 42", 42, events.KindWorkerBlocked)
	exit("after a clean exit from a failed turn", "exit 0", 0, events.KindWorkerBlocked)

	t.Setenv(mail.EnvLaunch, envValue(inv.Env, mail.EnvLaunch))
	turn := func(payload, kind string) {
		t.Helper()
		if _, errOut, code := runSurface(t, payload, "event", "--harness", "claude"); code != 0 {
			t.Fatalf("%s: exit %d, %s", payload, code, errOut)
		}
		if kind != "" {
			want = append(want, kind+" w1")
		}
	}
	turn(prompt, "")
	exit("after a clean exit mid-turn", "exit 0", 0, events.KindWorkerDone)

	// Only a report from the latest turn makes the end of the program no news.
	second, err := worker.NewMarker()
	if err != nil {
		t.Fatal(err)
	}
	report = "REPORT " + second + ": done"
	turn(stop(report), events.KindWorkerDone)
	turn(stop("a Stop hook sent it on"), "")
	exit("after a crash behind a report", "exit 1", 1, "")
	turn(prompt, "")
	turn(stop(report), events.KindWorkerIdle)
	exit("after a crash behind a repeated report", "exit 1", 1, events.KindWorkerBlocked)
}

// ownedWorker launches claude worker w1 for session "owner" and becomes it. It
// returns the worker's environment and the owner's state home.
func ownedWorker(t *testing.T) (env []string, stateHome string) {
	t.Helper()
	socket, _ := claudeInbox(t)
	stateHome = launcherSession(t, socket)
	t.Setenv(claudeSessionIDEnv, "owner")
	inv, _ := hcWorkerInvocation(t, "w1", "claude", nil)
	becomeWorker(t, inv.Env)
	return inv.Env, stateHome
}

// stopWith runs the worker's Stop hook with message and returns its exit code.
func stopWith(t *testing.T, message string) int {
	t.Helper()
	b, err := json.Marshal(map[string]string{"hook_event_name": "Stop", "last_assistant_message": message})
	if err != nil {
		t.Fatal(err)
	}
	_, _, code := runSurface(t, string(b), "event", "--harness", "claude")
	return code
}

// TestFailedFeedWriteStaysOwed: a report whose feed write fails is written by
// the next hook event or by the worker's exit, whichever comes first, once.
//
// Mutations that turn it red: drop the Owe call in ApplyEvent, the
// writeOwedEvents call in noteWorkerExit, or the row update in writeOwedEvents.
func TestFailedFeedWriteStaysOwed(t *testing.T) {
	const report = "REPORT 0123456789ab: done"
	const done = events.KindWorkerDone + " w1"
	for name, next := range map[string]func(t *testing.T, env []string){
		"retried hook": func(t *testing.T, _ []string) {
			if code := stopWith(t, report); code != 0 {
				t.Errorf("the retried hook exits %d", code)
			}
		},
		"clean exit":      func(t *testing.T, env []string) { runTrampoline(t, env, "exit 0", 0) },
		"closed terminal": func(t *testing.T, env []string) { runTrampoline(t, env, "exit 143", 143) },
	} {
		t.Run(name, func(t *testing.T) {
			env, stateHome := ownedWorker(t)
			// A directory where the feed belongs makes its write fail.
			feed := filepath.Join(stateHome, "forgectl", "events", "feed.owner.jsonl")
			if err := os.MkdirAll(feed, 0o700); err != nil {
				t.Fatal(err)
			}
			if code := stopWith(t, report); code == 0 {
				t.Fatal("the hook exits 0 with its feed unwritable, so this proves nothing")
			}
			if err := os.Remove(feed); err != nil {
				t.Fatal(err)
			}
			next(t, env)
			if got := feedOf(t, stateHome, "owner"); !slices.Equal(got, []string{done}) {
				t.Fatalf("feed = %q, want one %q", got, done)
			}
			stopWith(t, report)
			runTrampoline(t, env, "exit 0", 0)
			if got := feedOf(t, stateHome, "owner"); !slices.Equal(got, []string{done}) {
				t.Errorf("after a later hook and exit the feed = %q, want one %q", got, done)
			}
		})
	}
}

// TestEarlierReportCountsOnce: reports A, B, A are two finishes, not three.
func TestEarlierReportCountsOnce(t *testing.T) {
	_, stateHome := ownedWorker(t)
	for _, marker := range []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb", "aaaaaaaaaaaa"} {
		if _, errOut, code := runSurface(t, `{"hook_event_name":"UserPromptSubmit"}`, "event", "--harness", "claude"); code != 0 {
			t.Fatalf("exit %d, %s", code, errOut)
		}
		if code := stopWith(t, "REPORT "+marker+": done"); code != 0 {
			t.Fatalf("exit %d", code)
		}
	}
	want := []string{events.KindWorkerDone + " w1", events.KindWorkerDone + " w1", events.KindWorkerIdle + " w1"}
	if got := feedOf(t, stateHome, "owner"); !slices.Equal(got, want) {
		t.Errorf("feed = %q, want %q", got, want)
	}
}

// runTrampoline runs script as a launched harness with env, through the real
// trampoline, and checks its exit code is mirrored.
func runTrampoline(t *testing.T, env []string, script string, wantCode int) {
	t.Helper()
	listener, socket := listenerAt(t)
	nonce, err := surface.NewNonce()
	if err != nil {
		t.Fatal(err)
	}
	committed := serviceOn(t, listener, nonce, launch.Invocation{
		Harness: "test",
		Binary:  launch.ResolvedBinary{Path: "/bin/sh", Source: launch.BinaryClaudeConfig},
		Args:    []string{"-c", script},
		Env:     env,
		CWD:     "/",
	})
	code := 0
	if err := (productionTrampoline{}).Run(t.Context(), bootstrapFor(t, socket, nonce)); err != nil {
		code = ExitCode(err)
	}
	if code != wantCode {
		t.Errorf("%s: trampoline exit = %d, want %d", script, code, wantCode)
	}
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
}

// TestWorkerWithNoOwnerSession: a launch that does not know its session id
// still reports turns, and writes no feed.
func TestWorkerWithNoOwnerSession(t *testing.T) {
	socket, _ := claudeInbox(t)
	stateHome := launcherSession(t, socket)
	t.Setenv(claudeSessionIDEnv, "../not an id")
	inv, _ := hcWorkerInvocation(t, "w1", "claude", nil)
	becomeWorker(t, inv.Env)
	if _, errOut, code := runSurface(t, `{"hook_event_name":"Stop"}`, "event", "--harness", "claude"); code != 0 {
		t.Fatalf("exit %d, %s", code, errOut)
	}
	if m, _ := filepath.Glob(filepath.Join(stateHome, "forgectl", "events", "*")); len(m) != 0 {
		t.Errorf("an events store was written: %q", m)
	}
}

func TestWorkerExitKind(t *testing.T) {
	busy := mail.Worker{State: mail.StateBusy}
	waiting := mail.Worker{State: mail.StateWaiting}
	markers := []string{"0123456789ab"}
	reported := mail.Worker{State: mail.StateIdle, Reported: markers, ReportedLast: true}
	// It reported an earlier brief, then ended a later turn with no report.
	laterTurn := mail.Worker{State: mail.StateIdle, Reported: markers}
	resumed := mail.Worker{State: mail.StateBusy, Reported: markers}
	for _, tc := range []struct {
		w    mail.Worker
		code int
		want string
	}{
		{busy, 0, events.KindWorkerDone},
		{busy, 130, events.KindWorkerDone},
		{busy, 1, events.KindWorkerBlocked},
		{busy, 137, events.KindWorkerBlocked},
		{busy, 129, ""},
		{busy, 143, ""},
		{reported, 0, ""},
		{reported, 1, ""},
		{resumed, 1, events.KindWorkerBlocked},
		{laterTurn, 1, events.KindWorkerBlocked},
		{laterTurn, 0, events.KindWorkerDone},
		{waiting, 0, events.KindWorkerBlocked},
		{waiting, 130, events.KindWorkerBlocked},
		{waiting, 143, ""},
	} {
		if got := workerExitKind(tc.w, tc.code); got != tc.want {
			t.Errorf("%+v exit %d = %q, want %q", tc.w, tc.code, got, tc.want)
		}
	}
}

// TestReportMarkerAgreesWithFindReport pins mail's REPORT pattern to the one
// `surface read --report` uses, and to the marker a brief really carries.
func TestReportMarkerAgreesWithFindReport(t *testing.T) {
	marker, err := worker.NewMarker()
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"REPORT " + marker + ": done",
		"done\n\n  **REPORT " + marker + "**: done",
		"done\nREPORT " + marker + ": done",
		"done\n\nREPORT " + marker + ": done\nand pushed",
		"`REPORT  " + marker + ":` done",
		"the REPORT " + marker + ": mid-line",
		"REPORT " + strings.ToUpper(marker) + "x: other",
		worker.Compose("Fix it.", marker, worker.ViaLaunch),
	} {
		payload, err := json.Marshal(map[string]string{"last_assistant_message": text})
		if err != nil {
			t.Fatal(err)
		}
		_, found := worker.FindReport(text, marker)
		if got := mail.ReportMarker(payload) == marker; got != found {
			t.Errorf("%q: ReportMarker matched %t, FindReport %t", text, got, found)
		}
	}
}

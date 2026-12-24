package hcadapter

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// fakeHC is a scripted hc: one terminal map keyed by address, and a core id.
type fakeHC struct {
	coreID    string
	terminals map[string]string // address -> `hc get --json` reply
	// createReply, when set, is what `hc run` prints; createErr is its stderr
	// and createExit its exit code (0 for success).
	createReply string
	createErr   string
	createExit  int
	// sendKind, when set, is the error kind `hc send` fails with.
	sendKind string
	// partialRead makes an `hc read` that asks for history (--lines) report an
	// incomplete one, and partialScreen a read of the screen alone.
	partialRead   bool
	partialScreen bool
	// historyFail, when set, is how an `hc read` that asks for history fails.
	historyFail exec.Outcome
	// lsReply, when set, is what `hc ls` prints; lsFail makes it fail.
	lsReply string
	lsFail  bool
	// serverFail makes `hc server status` fail, as when no core answers.
	serverFail bool
	// onVerb, when set, runs as each command arrives, before its reply, so
	// a test can change hc's state between two of the adapter's calls.
	onVerb func(verb string)
	verbs  []string
}

func (f *fakeHC) runner() *exec.FakeSensitiveRunner {
	return &exec.FakeSensitiveRunner{RunFunc: func(cmd exec.SensitiveCommand) (exec.SensitiveResult, error) {
		verb := verbOf(cmd)
		f.verbs = append(f.verbs, verb)
		if f.onVerb != nil {
			f.onVerb(verb)
		}
		switch verb {
		case "server":
			if f.serverFail {
				return fail(cmd.Kind, `{"error":{"kind":"internal","message":"no core"}}`, 1)
			}
			return ok(`{"core":{"id":"` + f.coreID + `","name":"m"},"version":"0.1.15"}`), nil
		case "run":
			if f.createExit != 0 {
				return fail(cmd.Kind, f.createErr, f.createExit)
			}
			return ok(f.createReply), nil
		case "get":
			addr := lastAddress(cmd, f.terminals)
			if reply, found := f.terminals[addr]; found {
				return ok(reply), nil
			}
			return fail(cmd.Kind, `{"error":{"kind":"not_found","message":"no terminal"}}`, 3)
		case "ls":
			if f.lsFail {
				return fail(cmd.Kind, `{"error":{"kind":"internal","message":"?"}}`, 1)
			}
			if f.lsReply != "" {
				return ok(f.lsReply), nil
			}
			return ok(`{"hidden_finished":0,"terminals":[]}`), nil
		case "read":
			// hc answers a finished terminal from history, never complete.
			if strings.Contains(f.terminals[lastAddress(cmd, f.terminals)], `"state":"finished"`) {
				return ok(`{"complete":false,"how":"history","text":"last screen\n"}`), nil
			}
			if history := slices.ContainsFunc(cmd.Args, exec.MustFixed("--lines").Equal); !history {
				return ok(`{"complete":` + strconv.FormatBool(!f.partialScreen) + `,"how":"screen","text":"the screen\n"}`), nil
			}
			if f.historyFail != 0 {
				return exec.SensitiveResult{}, exec.SensitiveErrorForTest(cmd.Kind, f.historyFail)
			}
			if f.partialRead {
				return ok(`{"complete":false,"how":"screen","text":"hel"}`), nil
			}
			return ok(`{"complete":true,"how":"screen","text":"hello\nREPORT m1: done\n"}`), nil
		case "send":
			if f.sendKind != "" {
				// Exit 1 for every kind: the adapter must map on kind.
				return fail(cmd.Kind, `{"error":{"kind":"`+f.sendKind+`","message":"no"}}`, 1)
			}
			return ok(`{"started":true,"status":"working","turn":2}`), nil
		case "kill", "rm", "keys":
			return ok(`{}`), nil
		}
		return exec.SensitiveResult{}, errors.New("unscripted verb " + verb)
	}}
}

// verbArgs are the first arguments the adapter issues, as the seam spells
// them; MustFixed takes only a constant, so each is written out.
var verbArgs = map[string]exec.Arg{
	"server": exec.MustFixed("server"), "run": exec.MustFixed("run"), "get": exec.MustFixed("get"),
	"ls": exec.MustFixed("ls"), "read": exec.MustFixed("read"), "send": exec.MustFixed("send"),
	"kill": exec.MustFixed("kill"), "rm": exec.MustFixed("rm"), "keys": exec.MustFixed("keys"),
}

func verbOf(cmd exec.SensitiveCommand) string {
	for v, arg := range verbArgs {
		if len(cmd.Args) > 0 && cmd.Args[0].Equal(arg) {
			return v
		}
	}
	return "?"
}

// lastAddress finds which scripted address the command's last argument is.
func lastAddress(cmd exec.SensitiveCommand, terminals map[string]string) string {
	last := cmd.Args[len(cmd.Args)-1]
	for addr := range terminals {
		if last.Equal(exec.Opaque(addr)) {
			return addr
		}
	}
	for _, addr := range []string{"t1", "t2", "t9"} {
		if last.Equal(exec.Opaque(addr)) {
			return addr
		}
	}
	return ""
}

func ok(stdout string) exec.SensitiveResult {
	return exec.SensitiveResult{Stdout: exec.BoundedOutputForTest([]byte(stdout), exec.OutputComplete),
		Stderr: exec.BoundedOutputForTest(nil, exec.OutputComplete)}
}

func fail(kind exec.CommandKind, stderr string, code int) (exec.SensitiveResult, error) {
	return exec.SensitiveResult{
		Stdout:   exec.BoundedOutputForTest(nil, exec.OutputComplete),
		Stderr:   exec.BoundedOutputForTest([]byte(stderr), exec.OutputComplete),
		ExitCode: code,
	}, exec.SensitiveErrorForTest(kind, exec.OutcomeExit)
}

func newTestAdapter(t *testing.T, f *fakeHC, session string) *Adapter {
	t.Helper()
	a, err := New(f.runner(), "/usr/local/bin/hc", func(k string) string {
		if k == "HC_SESSION" {
			return session
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func testSpec(t *testing.T) backend.StartSpec {
	t.Helper()
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		t.Fatal(err)
	}
	boot, err := backend.NewBootstrapCommand(exec.Opaque("'/bin/forgectl' __trampoline x"))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := backend.NewStartSpec("/repo/.claude/worktrees/x", "x", tag, boot)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func getReply(addr, owner string, created int64, state, status string) string {
	return `{"address":"` + addr + `","created_ms":` + itoa(created) + `,"state":"` + state +
		`","labels":{"forgectl.surface":"` + owner + `"},"turn":1,"status":` + status + `}`
}

// finishedReply is `hc get --json` for a finished terminal; exit and signal
// are JSON literals ("0", "null", "9").
func finishedReply(addr, owner, exit, signal, reason string) string {
	return `{"address":"` + addr + `","created_ms":1793409108596,"state":"finished","labels":{"forgectl.surface":"` + owner +
		`"},"turn":1,"status":null,"exit_code":` + exit + `,"signal":` + signal + `,"reason":"` + reason + `"}`
}

func itoa(n int64) string {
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

func startWorker(t *testing.T, f *fakeHC, a *Adapter) backend.Ref {
	t.Helper()
	spec := testSpec(t)
	f.createReply = `{"address":"t1","agent":"sh","cwd":"/repo","name":"x","state":"live","turn":0}`
	f.terminals["t1"] = getReply("t1", spec.OwnershipName(), 1793409108596, "live", `{"app":"claude-code","msg":"","state":"idle"}`)
	res := a.Start(context.Background(), spec)
	ref, has := res.Ref()
	if !has || res.Failed() {
		t.Fatalf("Start = %v, want a clean RefKnown", res)
	}
	return ref
}

func TestStartRefRoundTrips(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	data, err := ref.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	back, err := backend.DecodeRef(data)
	if err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	id, err := back.HcIdentity()
	if err != nil || id.Terminal() != "t1" || id.CreatedMS() != 1793409108596 {
		t.Fatalf("identity = %+v, %v", id, err)
	}
	if a.Session() != "hc:default" {
		t.Errorf("Session = %q, want hc:default", a.Session())
	}
}

func TestStartNameTakenIsNotMutated(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{},
		createExit: 1, createErr: `{"error":{"kind":"name_taken","message":"taken"}}`}
	a := newTestAdapter(t, f, "")
	res := a.Start(context.Background(), testSpec(t))
	cause, _ := res.Cause()
	if res.Outcome() != backend.NotMutated || cause.Class() != backend.FailureNameCollision {
		t.Fatalf("Start = %v cause %v, want not-mutated name-collision", res, cause)
	}
}

// A --parent hc has no terminal for is refused with not_found (measured on
// hc 0.1.21, nothing created). One measured cause is not proof every
// not_found leaves nothing behind, so Start reconciles it like any other
// failure, and an empty listing reports not-mutated.
func TestStartMissingParentReconciles(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{},
		createExit: 3, createErr: `{"error":{"kind":"not_found","message":"no terminal \"t999\""}}`}
	run := f.runner()
	a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if err := a.NestUnder("t999"); err != nil {
		t.Fatal(err)
	}
	res := a.Start(context.Background(), testSpec(t))
	if res.Outcome() != backend.NotMutated {
		t.Fatalf("Start = %v, want not-mutated", res)
	}
	if f.verbs[len(f.verbs)-1] != "ls" {
		t.Errorf("verbs = %v, want a reconciling ls last", f.verbs)
	}
	var create exec.SensitiveCommand
	for _, c := range run.Calls() {
		if c.Kind == exec.KindHcCreate {
			create = c
		}
	}
	if match, _ := hasParent(create, "t999"); !match {
		t.Error("hc run did not carry --parent t999")
	}
}

func TestStartAmbiguousFailureReconciles(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{},
		createExit: 1, createErr: `{"error":{"kind":"internal","message":"?"}}`}
	a := newTestAdapter(t, f, "")
	res := a.Start(context.Background(), testSpec(t))
	if res.Outcome() != backend.NotMutated {
		t.Fatalf("Start = %v, want not-mutated after an empty reconcile listing", res)
	}
	if f.verbs[len(f.verbs)-1] != "ls" {
		t.Errorf("verbs = %v, want a reconciling ls last", f.verbs)
	}
}

func TestCloseKillsThenRemoves(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	f.verbs = nil
	if res := a.Close(context.Background(), ref); res.State() != backend.CloseClosed {
		t.Fatalf("Close = %v, want closed", res)
	}
	want := []string{"server", "get", "kill", "get", "rm"}
	if len(f.verbs) != len(want) {
		t.Fatalf("verbs = %v, want %v", f.verbs, want)
	}
	for i := range want {
		if f.verbs[i] != want[i] {
			t.Fatalf("verbs = %v, want %v", f.verbs, want)
		}
	}
}

func TestCloseRefusesReusedAddress(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	// Same address, same label, a different creation time: hc reused t1.
	f.terminals["t1"] = getReply("t1", ref.OwnershipName(), 1793409999999, "live", `null`)
	f.verbs = nil
	if res := a.Close(context.Background(), ref); res.State() != backend.CloseIdentityMismatch {
		t.Fatalf("Close = %v, want identity-mismatch", res)
	}
	for _, v := range f.verbs {
		if v == "kill" || v == "rm" {
			t.Fatalf("verbs = %v: a mismatched terminal was acted on", f.verbs)
		}
	}
}

// TestCloseLeavesAddressReusedDuringKill is cameronsjo/forgectl#1449: the
// worker's terminal is removed and its address handed to another terminal
// while kill runs. rm must not reach the newcomer.
func TestCloseLeavesAddressReusedDuringKill(t *testing.T) {
	// Real hc refuses rm on a live terminal, so the finished newcomer is the
	// one rm could actually remove.
	for _, tc := range []struct {
		name, label, state string
	}{
		{"owner label", "", "live"},
		{"foreign label", "fc-surface-someoneelse", "live"},
		{"finished newcomer", "", "finished"},
		{"finished foreign newcomer", "fc-surface-someoneelse", "finished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			a := newTestAdapter(t, f, "")
			ref := startWorker(t, f, a)
			label := tc.label
			if label == "" {
				label = ref.OwnershipName()
			}
			f.onVerb = func(verb string) {
				if verb == "kill" {
					f.terminals["t1"] = getReply("t1", label, 1793409999999, tc.state, `null`)
				}
			}
			f.verbs = nil
			if res := a.Close(context.Background(), ref); res.State() != backend.CloseClosed {
				t.Fatalf("Close = %v, want closed (the worker's own terminal is gone)", res)
			}
			if want := []string{"server", "get", "kill", "get"}; !slices.Equal(f.verbs, want) {
				t.Fatalf("verbs = %v, want %v: rm must not reach the terminal that took the worker's address", f.verbs, want)
			}
		})
	}
}

// TestCloseKeepsRelabeledTerminalAfterKill: the worker's own terminal (same
// address and creation time) carries another label after kill. It is still
// the worker, so close neither removes it nor reports it closed, and the
// ledger row stays.
func TestCloseKeepsRelabeledTerminalAfterKill(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	f.onVerb = func(verb string) {
		if verb == "kill" {
			f.terminals["t1"] = getReply("t1", "fc-surface-someoneelse", 1793409108596, "finished", `null`)
		}
	}
	f.verbs = nil
	res := a.Close(context.Background(), ref)
	if res.State() != backend.CloseFailed {
		t.Fatalf("Close = %v, want failed, which keeps the ledger row", res)
	}
	if cause, ok := res.Cause(); !ok || cause.Class() != backend.FailureIdentityMismatch {
		t.Fatalf("Close cause = %v (set %v), want identity-mismatch", cause, ok)
	}
	if slices.Contains(f.verbs, "rm") {
		t.Fatalf("verbs = %v: rm reached a terminal whose label changed", f.verbs)
	}
}

// TestCloseRecheckUnreadable: hc cannot be read after kill, so close fails
// and does not run rm.
func TestCloseRecheckUnreadable(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	f.onVerb = func(verb string) {
		if verb == "kill" {
			f.terminals["t1"] = `not json`
		}
	}
	f.verbs = nil
	if res := a.Close(context.Background(), ref); res.State() != backend.CloseFailed {
		t.Fatalf("Close = %v, want failed", res)
	}
	if slices.Contains(f.verbs, "rm") {
		t.Fatalf("verbs = %v, want no rm when hc cannot be read", f.verbs)
	}
}

// TestCloseAfterKillRemovedElsewhere: the terminal is gone when Close looks
// again after kill, so there is nothing left to remove.
func TestCloseAfterKillRemovedElsewhere(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	f.onVerb = func(verb string) {
		if verb == "kill" {
			delete(f.terminals, "t1")
		}
	}
	f.verbs = nil
	if res := a.Close(context.Background(), ref); res.State() != backend.CloseClosed {
		t.Fatalf("Close = %v, want closed", res)
	}
	if slices.Contains(f.verbs, "rm") {
		t.Fatalf("verbs = %v, want no rm of a terminal that is gone", f.verbs)
	}
}

func TestCloseRefusesForeignLabel(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	f.terminals["t1"] = getReply("t1", "fc-surface-someoneelse", 1793409108596, "live", `null`)
	if res := a.Close(context.Background(), ref); res.State() != backend.CloseIdentityMismatch {
		t.Fatalf("Close = %v, want identity-mismatch", res)
	}
}

func TestChangedCoreIsMismatch(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	f.coreID = "core2"
	if res := a.Probe(context.Background(), ref); res.State() != backend.ProbeIdentityMismatch {
		t.Fatalf("Probe = %v, want identity-mismatch", res)
	}
}

func TestOtherSessionIsMismatch(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	ref := startWorker(t, f, newTestAdapter(t, f, ""))
	if res := newTestAdapter(t, f, "scratch").Probe(context.Background(), ref); res.State() != backend.ProbeIdentityMismatch {
		t.Fatalf("Probe from another session = %v, want identity-mismatch", res)
	}
}

func TestProbeStates(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	if res := a.Probe(context.Background(), ref); res.State() != backend.ProbePresent {
		t.Fatalf("live Probe = %v", res)
	}
	f.terminals["t1"] = getReply("t1", ref.OwnershipName(), 1793409108596, "finished", `null`)
	if res := a.Probe(context.Background(), ref); res.State() != backend.ProbeGone {
		t.Fatalf("finished Probe = %v, want gone", res)
	}
	delete(f.terminals, "t1")
	if res := a.Probe(context.Background(), ref); res.State() != backend.ProbeGone {
		t.Fatalf("absent Probe = %v, want gone", res)
	}
	if res := a.Close(context.Background(), ref); res.State() != backend.CloseAlreadyGone {
		t.Fatalf("absent Close = %v, want already-gone", res)
	}
}

// TestProbeFinishedOnlyForACleanExit pins the three-way split: a finished
// terminal whose program exited 0 or 130 with no signal probes finished (still
// gone, with its code); every other ending is plain gone.
func TestProbeFinishedOnlyForACleanExit(t *testing.T) {
	for _, c := range []struct {
		name                 string
		exit, signal, reason string
		wantFinished         bool
		wantCode             int
	}{
		{"clean exit 0", "0", "null", "exited", true, 0},
		{"interrupted 130", "130", "null", "exited", true, 130},
		{"exit 1", "1", "null", "exited", false, 0},
		{"hc kill", "1", "null", "killed", false, 0},
		{"killed by signal 9", "null", "9", "exited", false, 0},
		{"exit 0 but a signal", "0", "9", "exited", false, 0},
		{"no exit report", "null", "null", "exited", false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			a := newTestAdapter(t, f, "")
			ref := startWorker(t, f, a)
			f.terminals["t1"] = finishedReply("t1", ref.OwnershipName(), c.exit, c.signal, c.reason)
			res := a.Probe(context.Background(), ref)
			if res.State() != backend.ProbeGone {
				t.Fatalf("Probe = %v, want gone", res)
			}
			code, finished := res.Finished()
			if finished != c.wantFinished || code != c.wantCode {
				t.Fatalf("Finished() = %d, %v; want %d, %v", code, finished, c.wantCode, c.wantFinished)
			}
		})
	}
}

// TestWorkerScreenOfAFinishedTerminal: hc never reads a finished terminal
// complete, and that must not hide the exit: WorkerScreen returns the worker
// (not live, with its exit) so the caller can say gone or finished at once. A
// live terminal's partial read is still refused.
func TestWorkerScreenOfAFinishedTerminal(t *testing.T) {
	for _, c := range []struct {
		name, exit, signal string
		finished           bool
	}{{"clean", "0", "null", true}, {"killed", "null", "9", false}} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			a := newTestAdapter(t, f, "")
			ref := startWorker(t, f, a)
			f.terminals["t1"] = finishedReply("t1", ref.OwnershipName(), c.exit, c.signal, "exited")
			w, err := a.WorkerScreen(context.Background(), ref)
			if err != nil {
				t.Fatalf("WorkerScreen err = %v, want the finished worker", err)
			}
			if w.Live || w.Finished != c.finished || w.Complete || w.Text != "last screen" {
				t.Fatalf("WorkerScreen = %+v", w)
			}
		})
	}
	t.Run("a live partial read is still refused", func(t *testing.T) {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		a := newTestAdapter(t, f, "")
		ref := startWorker(t, f, a)
		f.partialRead = true
		if _, err := a.WorkerScreen(context.Background(), ref); !errors.Is(err, ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}

func TestFinishedErrorIsAlsoGone(t *testing.T) {
	var err error = &FinishedError{ExitCode: 0}
	if !errors.Is(err, ErrWorkerFinished) || !errors.Is(err, ErrWorkerGone) {
		t.Fatalf("FinishedError must match ErrWorkerFinished and ErrWorkerGone: %v", err)
	}
	if errors.Is(ErrWorkerGone, ErrWorkerFinished) {
		t.Fatal("plain gone must not read as finished")
	}
}

func TestWorkerScreenAndSend(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	w, err := a.WorkerScreen(context.Background(), ref)
	if err != nil || w.Status != StatusIdle || w.App != "claude-code" || w.Text != "hello\nREPORT m1: done" {
		t.Fatalf("WorkerScreen = %+v, %v", w, err)
	}
	sent, err := a.SendBrief(context.Background(), ref, "next step", idleTurn1)
	if err != nil || sent.Status != StatusWorking || sent.Turn != 2 {
		t.Fatalf("SendBrief = %+v, %v", sent, err)
	}
	for _, kind := range []string{kindBlocked, kindStatusMismatch, kindFinished} {
		f.sendKind = kind
		if _, err := a.SendBrief(context.Background(), ref, "next step", idleTurn1); !errors.Is(err, ErrSendRefused) {
			t.Fatalf("%s SendBrief err = %v, want ErrSendRefused", kind, err)
		}
	}
	f.sendKind = "internal"
	if _, err := a.SendBrief(context.Background(), ref, "next step", idleTurn1); !errors.Is(err, ErrSendFailed) {
		t.Fatalf("failed SendBrief err = %v, want ErrSendFailed", err)
	}
	delete(f.terminals, "t1")
	if _, err := a.WorkerScreen(context.Background(), ref); !errors.Is(err, ErrWorkerGone) {
		t.Fatalf("gone WorkerScreen err = %v", err)
	}
	// A send to a gone worker typed nothing: refused, never unknown.
	f.sendKind = ""
	if _, err := a.SendBrief(context.Background(), ref, "next step", idleTurn1); !errors.Is(err, ErrSendRefused) {
		t.Fatalf("gone SendBrief err = %v, want ErrSendRefused", err)
	}
}

// idleTurn1 is the checked state of the startWorker fixture: idle at turn 1.
var idleTurn1 = Worker{Live: true, Status: StatusIdle, Turn: 1}

// TestSendBriefIfIdle: --if idle goes with every send to a worker hc still
// reports idle, and with none to a worker still done, which hc's --if cannot
// name.
func TestSendBriefIfIdle(t *testing.T) {
	for _, state := range []string{StatusIdle, StatusDone} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		run := f.runner()
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		ref := startWorker(t, f, a)
		f.terminals["t1"] = strings.Replace(f.terminals["t1"], `"state":"idle"`, `"state":"`+state+`"`, 1)
		if _, err := a.SendBrief(context.Background(), ref, "go", Worker{Live: true, Status: state, Turn: 1}); err != nil {
			t.Fatal(err)
		}
		last, _ := run.Last()
		has := false
		for i := 0; i+1 < len(last.Args); i++ {
			if last.Args[i].Equal(exec.MustFixed("--if")) && last.Args[i+1].Equal(exec.MustFixed("idle")) {
				has = true
			}
		}
		if has != (state == StatusIdle) {
			t.Errorf("status %s: --if idle present = %v", state, has)
		}
	}
}

// TestSendBriefRefusesAChangedWorker is forgectl#1386: a worker last seen done
// gets no --if guard from hc, so SendBrief re-reads it and types nothing when
// a turn started, a dialog blocked it, or its turn counter moved since the
// check. Idle and done both still count as at the prompt.
// TestSendBriefKeepsIfIdleForACheckedIdleWorker: a worker checked idle and
// re-read done keeps hc's --if idle guard, which then refuses in hc rather
// than typing into a worker whose status moved.
func TestSendBriefKeepsIfIdleForACheckedIdleWorker(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	run := f.runner()
	a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ref := startWorker(t, f, a)
	f.terminals["t1"] = strings.Replace(f.terminals["t1"], `"state":"idle"`, `"state":"done"`, 1)
	if _, err := a.SendBrief(context.Background(), ref, "go", idleTurn1); err != nil {
		t.Fatal(err)
	}
	last, _ := run.Last()
	for i := 0; i+1 < len(last.Args); i++ {
		if last.Args[i].Equal(exec.MustFixed("--if")) && last.Args[i+1].Equal(exec.MustFixed("idle")) {
			return
		}
	}
	t.Fatal("a worker checked idle and re-read done was sent to without --if idle")
}

func TestSendBriefRefusesAChangedWorker(t *testing.T) {
	checked := Worker{Live: true, Status: StatusDone, Turn: 1}
	for name, tc := range map[string]struct {
		mutate func(string) string
		send   bool
		// ifIdle is whether a send that runs carries --if idle.
		ifIdle bool
	}{
		"still done":   {func(r string) string { return strings.Replace(r, `"state":"idle"`, `"state":"done"`, 1) }, true, false},
		"now idle":     {func(r string) string { return r }, true, true},
		"turn started": {func(r string) string { return strings.Replace(r, `"state":"idle"`, `"state":"working"`, 1) }, false, false},
		"blocked":      {func(r string) string { return strings.Replace(r, `"state":"idle"`, `"state":"blocked"`, 1) }, false, false},
		"turn moved":   {func(r string) string { return strings.Replace(r, `"turn":1`, `"turn":2`, 1) }, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			run := f.runner()
			a, nerr := New(run, "/usr/local/bin/hc", func(string) string { return "" })
			if nerr != nil {
				t.Fatal(nerr)
			}
			ref := startWorker(t, f, a)
			f.terminals["t1"] = tc.mutate(f.terminals["t1"])
			f.verbs = nil
			_, err := a.SendBrief(context.Background(), ref, "go", checked)
			if tc.send {
				last, _ := run.Last()
				has := false
				for i := 0; i+1 < len(last.Args); i++ {
					if last.Args[i].Equal(exec.MustFixed("--if")) && last.Args[i+1].Equal(exec.MustFixed("idle")) {
						has = true
					}
				}
				if has != tc.ifIdle {
					t.Fatalf("--if idle present = %v, want %v", has, tc.ifIdle)
				}
			}
			if sent := slices.Contains(f.verbs, "send"); sent != tc.send {
				t.Fatalf("hc send ran = %v, want %v (err %v)", sent, tc.send, err)
			}
			if !tc.send && !errors.Is(err, ErrSendRefused) {
				t.Fatalf("SendBrief = %v, want ErrSendRefused", err)
			}
		})
	}
}

func TestIncompleteReadIsUnreadable(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}, partialRead: true}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	if _, err := a.WorkerScreen(context.Background(), ref); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("err = %v, want ErrUnreadable", err)
	}
}

// TestPromptScreenAcceptsAnIncompleteHistory pins forgectl#1471: ready and
// brief need only the prompt at the bottom of the screen, so a history hc
// cannot return whole does not fail them, while a screen hc cannot return
// whole still does. A history over forgectl's output limit counts as one not
// returned whole; any other failed read does not. A complete history is one
// read, as before.
func TestPromptScreenAcceptsAnIncompleteHistory(t *testing.T) {
	for name, tc := range map[string]struct {
		partialRead, partialScreen bool
		historyFail                exec.Outcome
		want                       string
		complete                   bool
		reads                      int
	}{
		"whole history":                 {want: "hello\nREPORT m1: done", complete: true, reads: 1},
		"history cut off":               {partialRead: true, want: "the screen", reads: 2},
		"screen cut off":                {partialRead: true, partialScreen: true, reads: 2},
		"history over limit":            {historyFail: exec.OutcomeOutputLimit, want: "the screen", reads: 2},
		"over limit and screen cut off": {historyFail: exec.OutcomeOutputLimit, partialScreen: true, reads: 2},
		"history read timed out":        {historyFail: exec.OutcomeTimeout, reads: 1},
		"only screen flaky":             {partialScreen: true, want: "hello\nREPORT m1: done", complete: true, reads: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}, partialRead: tc.partialRead, partialScreen: tc.partialScreen, historyFail: tc.historyFail}
			a := newTestAdapter(t, f, "")
			ref := startWorker(t, f, a)
			w, err := a.WorkerPromptScreen(t.Context(), ref)
			if tc.want == "" {
				if !errors.Is(err, ErrUnreadable) {
					t.Fatalf("err = %v, want ErrUnreadable", err)
				}
			} else if err != nil || w.Text != tc.want || w.Complete != tc.complete || !w.Live {
				t.Fatalf("read = %+v, %v; want text %q complete %v", w, err, tc.want, tc.complete)
			}
			reads := 0
			for _, v := range f.verbs {
				if v == "read" {
					reads++
				}
			}
			if reads != tc.reads {
				t.Fatalf("hc read ran %d times, want %d", reads, tc.reads)
			}
		})
	}
}

func TestCheckName(t *testing.T) {
	for name, want := range map[string]bool{
		"fix-login": true, "test": true, "tx1": true, "a.b": true, "9a": true,
		"": false, "T7": false, "t7": false, "t1r": false, "t12": false, "_x": false,
		"has space": false, "abcdefghijabcdefghijabcdefghij123": false,
	} {
		if got := CheckName(name) == nil; got != want {
			t.Errorf("CheckName(%q) ok = %v, want %v", name, got, want)
		}
	}
}

func TestNewRefusesOddSession(t *testing.T) {
	_, err := New(&exec.FakeSensitiveRunner{}, "/hc", func(string) string { return "a b" })
	if !errors.Is(err, ErrResolveSession) {
		t.Fatalf("err = %v", err)
	}
}

// TestReconcileBranches covers the labeled listing that settles a create
// whose outcome hc did not report.
func TestReconcileBranches(t *testing.T) {
	const created = 1793409108596
	one := `{"hidden_finished":0,"terminals":[{"address":"t1","state":"live"}]}`
	two := `{"hidden_finished":0,"terminals":[{"address":"t1","state":"live"},{"address":"t2","state":"live"}]}`
	cases := []struct {
		name    string
		ls      string
		lsFail  bool
		label   string // the label `hc get t1` reports; "" means the launch's own marker
		outcome backend.MutationOutcome
	}{
		{name: "one labeled terminal is a known ref the service closes", ls: one, outcome: backend.RefKnown},
		{name: "two labeled terminals are unknown", ls: two, outcome: backend.OutcomeUnknown},
		{name: "a terminal whose get shows another label is unknown", ls: one, label: "fc-surface-someoneelse", outcome: backend.OutcomeUnknown},
		{name: "a failed listing is unknown", lsFail: true, outcome: backend.OutcomeUnknown},
		{name: "an empty listing created nothing", outcome: backend.NotMutated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := testSpec(t)
			label := tc.label
			if label == "" {
				label = spec.OwnershipName()
			}
			f := &fakeHC{coreID: "core1", terminals: map[string]string{
				"t1": getReply("t1", label, created, "live", `null`),
			}, createExit: 1, createErr: `{"error":{"kind":"internal","message":"?"}}`, lsReply: tc.ls, lsFail: tc.lsFail}
			run := f.runner()
			a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			res := a.Start(context.Background(), spec)
			if res.Outcome() != tc.outcome {
				t.Fatalf("outcome = %v, want %v", res.Outcome(), tc.outcome)
			}
			if tc.outcome == backend.RefKnown {
				if !res.Failed() {
					t.Error("a reconciled ref must carry the create's cause, so the service closes it")
				}
				ref, _ := res.Ref()
				id, err := ref.HcIdentity()
				if err != nil || id.Terminal() != "t1" || id.CreatedMS() != created {
					t.Errorf("ref identity = %+v, %v", id, err)
				}
			}
			// The listing filters on exactly this launch's marker.
			want := exec.Opaque("forgectl.surface=" + spec.OwnershipName())
			found := false
			for _, c := range run.Calls() {
				if c.Kind == exec.KindHcReconcile && c.Args[len(c.Args)-1].Equal(want) {
					found = true
				}
			}
			if !found {
				t.Error("no reconcile listing filtered on the launch's ownership label")
			}
		})
	}
}

// TestDefaultSessionSpellingsMatch: HC_SESSION unset and HC_SESSION=default
// select hc's one default core, so a worker launched under one spelling is
// probed and closed under the other.
func TestDefaultSessionSpellingsMatch(t *testing.T) {
	for _, pair := range [][2]string{{"", "default"}, {"default", ""}} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		ref := startWorker(t, f, newTestAdapter(t, f, pair[0]))
		other := newTestAdapter(t, f, pair[1])
		if res := other.Probe(context.Background(), ref); res.State() != backend.ProbePresent {
			t.Fatalf("launched with HC_SESSION=%q, probed with %q: %v", pair[0], pair[1], res)
		}
		if other.Session() != "hc:default" {
			t.Errorf("Session = %q", other.Session())
		}
	}
	// A named session is still its own selection.
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	ref := startWorker(t, f, newTestAdapter(t, f, ""))
	if res := newTestAdapter(t, f, "work").Probe(context.Background(), ref); res.State() != backend.ProbeIdentityMismatch {
		t.Fatalf("probe from a named session = %v, want identity-mismatch", res)
	}
}

func TestPressEscapeSendsOneEsc(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	run := f.runner()
	a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ref := startWorker(t, f, a)
	checked := Worker{Live: true, Status: StatusIdle, Turn: 1}
	if err := a.PressEscape(context.Background(), ref, checked); err != nil {
		t.Fatal(err)
	}
	last, _ := run.Last()
	n := len(last.Args)
	if !last.Args[0].Equal(exec.MustFixed("keys")) || !last.Args[n-2].Equal(exec.Opaque("t1")) || !last.Args[n-1].Equal(exec.MustFixed("esc")) {
		t.Fatal("PressEscape did not run hc keys <t1> esc")
	}
	if last.Kind != exec.KindHcKeys {
		t.Fatalf("PressEscape ran as kind %v, want KindHcKeys, so the keep-sender form stays bound to hc send alone", last.Kind)
	}
	delete(f.terminals, "t1")
	if err := a.PressEscape(context.Background(), ref, checked); !errors.Is(err, ErrSendRefused) {
		t.Fatalf("Escape to a gone worker: %v, want ErrSendRefused", err)
	}
}

// TestPressEscapeRefusesAChangedWorker: Escape interrupts a running turn and
// hc keys has no --if idle, so a worker whose status or turn moved since the
// brief's checks gets no key at all.
func TestPressEscapeRefusesAChangedWorker(t *testing.T) {
	checked := Worker{Live: true, Status: StatusIdle, Turn: 1}
	for name, mutate := range map[string]func(string) string{
		"turn started": func(r string) string { return strings.Replace(r, `"state":"idle"`, `"state":"working"`, 1) },
		"blocked":      func(r string) string { return strings.Replace(r, `"state":"idle"`, `"state":"blocked"`, 1) },
		"turn moved":   func(r string) string { return strings.Replace(r, `"turn":1`, `"turn":2`, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			a := newTestAdapter(t, f, "")
			ref := startWorker(t, f, a)
			f.terminals["t1"] = mutate(f.terminals["t1"])
			f.verbs = nil
			if err := a.PressEscape(context.Background(), ref, checked); !errors.Is(err, ErrSendRefused) {
				t.Fatalf("PressEscape = %v, want ErrSendRefused", err)
			}
			if slices.Contains(f.verbs, "keys") {
				t.Fatalf("a key was sent to a changed worker: %v", f.verbs)
			}
		})
	}
}

// TestEveryHcCallDropsTheLauncherHandles: a call that finds no core starts
// one, and the core hands its environment to every later terminal, so every
// hc call carries the mutation that drops the launching session's handles.
func TestEveryHcCallDropsTheLauncherHandles(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	run := f.runner()
	a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ref := startWorker(t, f, a)
	ctx := context.Background()
	checked := Worker{Live: true, Status: StatusIdle, Turn: 1}
	if _, err := a.WorkerScreen(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if err := a.PressEscape(ctx, ref, checked); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendBrief(ctx, ref, "hi", checked); err != nil {
		t.Fatal(err)
	}
	a.Close(ctx, ref)
	calls := run.Calls()
	if len(calls) < 6 {
		t.Fatalf("only %d hc calls recorded", len(calls))
	}
	// The one send that carries text keeps hc's sender keys, so hc wraps it
	// in its own envelope (forgectl#1466); every other call drops them too.
	plain, text := exec.UnsetLauncherSessionHandles(), exec.UnsetLauncherSessionHandlesKeepHcSender()
	rex := exec.UnsetRexHandles()
	sends := 0
	for i, c := range calls {
		want := plain
		if f.verbs[i] == "send" {
			want = text
			sends++
		}
		if len(c.Env) != 2 || !c.Env[0].Equal(want) || !c.Env[1].Equal(rex) {
			t.Errorf("hc call %d (%s) does not drop the launcher's session handles and REX_ variables as its kind should", i, f.verbs[i])
		}
	}
	if sends != 1 {
		t.Errorf("%d text sends recorded, want 1", sends)
	}
}

// TestAbandoned is forgectl#1386's ledger-only forget: a reference is
// abandoned only when hc proves forgectl's terminal is not on the core (a new
// core id under the launch's own core selection, nothing at the address, or
// the address handed out again), and never when the terminal is still there,
// whatever its label says, when the selection is unproven, or when hc cannot
// be read. It asks hc nothing but server status and get.
func TestAbandoned(t *testing.T) {
	same := newTestAdapter(t, &fakeHC{}, "").SelectionDigest()
	for name, tc := range map[string]struct {
		mutate   func(*fakeHC, backend.Ref)
		session  string
		launched string
		legacy   bool
		want     error // nil: abandoned
		// msg, when set, must appear in the refusal.
		msg string
	}{
		"core wiped": {mutate: func(f *fakeHC, _ backend.Ref) { f.coreID = "core2"; delete(f.terminals, "t1") }, launched: same},
		"core wiped, address reused": {mutate: func(f *fakeHC, ref backend.Ref) {
			f.coreID = "core2"
			f.terminals["t1"] = getReply("t1", ref.OwnershipName(), 1793409999999, "live", `null`)
		}, launched: same},
		// hc 0.1.15: delete core.json, hc server restart, and the core
		// reports a new id while t1 keeps running at the same address and
		// creation time. A new id under the same selection is not a wipe.
		"core id changed, worker still there": {mutate: func(f *fakeHC, _ backend.Ref) { f.coreID = "core2" },
			launched: same, want: ErrStillThere, msg: "hc kill t1"},
		"core differs, no record": {mutate: func(f *fakeHC, _ backend.Ref) { f.coreID = "core2" }, want: ErrSelectionUnproven, msg: "pass --legacy-row"},
		// --legacy-row: a row with no recorded selection is decided by the
		// address read on the core this environment reaches.
		"legacy row, core changed, address empty": {mutate: func(f *fakeHC, _ backend.Ref) { f.coreID = "core2"; delete(f.terminals, "t1") }, legacy: true},
		"legacy row, core changed, worker still there": {mutate: func(f *fakeHC, _ backend.Ref) { f.coreID = "core2" },
			legacy: true, want: ErrStillThere, msg: "hc kill t1"},
		// The selection check applies only on a core change: a legacy row on
		// an unchanged core forgets without the flag.
		"legacy row, core unchanged, terminal gone": {mutate: func(f *fakeHC, _ backend.Ref) { delete(f.terminals, "t1") }},
		// --legacy-row never overrides a recorded selection that differs.
		"recorded selection differs, legacy flag": {mutate: func(f *fakeHC, _ backend.Ref) { f.coreID = "core2"; delete(f.terminals, "t1") },
			launched: "0123456789abcdef0123456789abcdef", legacy: true, want: ErrSelectionUnproven},
		"core differs, other env": {mutate: func(f *fakeHC, _ backend.Ref) { f.coreID = "core2" }, launched: "0123456789abcdef0123456789abcdef", want: ErrSelectionUnproven},
		"terminal gone":           {mutate: func(f *fakeHC, _ backend.Ref) { delete(f.terminals, "t1") }},
		"address reused": {mutate: func(f *fakeHC, ref backend.Ref) {
			f.terminals["t1"] = getReply("t1", ref.OwnershipName(), 1793409999999, "live", `null`)
		}},
		// Any hc client can rewrite a label, so a relabeled terminal at the
		// recorded address and creation time is still the worker.
		"label rewritten": {mutate: func(f *fakeHC, _ backend.Ref) {
			f.terminals["t1"] = getReply("t1", "", 1793409108596, "live", `null`)
		}, want: ErrStillThere, msg: "surface close refuses it as well"},
		"still live": {mutate: func(*fakeHC, backend.Ref) {}, want: ErrStillThere},
		"still finished": {mutate: func(f *fakeHC, ref backend.Ref) {
			f.terminals["t1"] = getReply("t1", ref.OwnershipName(), 1793409108596, "finished", `null`)
		}, want: ErrStillThere},
		"hc unreadable": {mutate: func(f *fakeHC, _ backend.Ref) { f.serverFail = true }, want: ErrUnreadable},
		"other session": {mutate: func(*fakeHC, backend.Ref) {}, session: "scratch", want: ErrUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			ref := startWorker(t, f, newTestAdapter(t, f, ""))
			tc.mutate(f, ref)
			f.verbs = nil
			reason, err := newTestAdapter(t, f, tc.session).Abandoned(context.Background(), ref, tc.launched, tc.legacy)
			switch {
			case tc.want == nil && (err != nil || reason == ""):
				t.Fatalf("Abandoned = %q, %v; want a reason", reason, err)
			case tc.want != nil && (!errors.Is(err, tc.want) || reason != ""):
				t.Fatalf("Abandoned = %q, %v; want %v", reason, err, tc.want)
			case tc.msg != "" && !strings.Contains(err.Error(), tc.msg):
				t.Fatalf("Abandoned = %v; want it to say %q", err, tc.msg)
			}
			for _, v := range f.verbs {
				if v != "server" && v != "get" {
					t.Fatalf("Abandoned ran hc %s; it may only read", v)
				}
			}
		})
	}
}

// Selection is the digest an adapter built from the same environment
// reports, so a terminal recorded by desk add and the core attention list
// asks are compared on one scale; a refused HC_SESSION is an error.
func TestSelectionMatchesTheAdapter(t *testing.T) {
	for _, env := range []map[string]string{nil, {"HC_SESSION": "work"}, {"HC_SOCKET": "/tmp/s.sock", "HOME": "/Users/x"}} {
		getenv := func(k string) string { return env[k] }
		a, err := New((&fakeHC{}).runner(), "/usr/local/bin/hc", getenv)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Selection(getenv)
		if err != nil || got != a.SelectionDigest() || !ValidSelection(got) {
			t.Errorf("env %v: Selection = %q, %v; adapter says %q", env, got, err, a.SelectionDigest())
		}
	}
	if _, err := Selection(func(k string) string {
		if k == "HC_SESSION" {
			return "a b"
		}
		return ""
	}); err == nil {
		t.Error("Selection accepted an HC_SESSION New refuses")
	}
}

// TestSelectionDigestCoversTheCoreSelection: every variable that can move hc
// to another core (HC_SESSION, HC_SOCKET, the XDG paths, HOME) changes the
// digest, and the two spellings of the default session do not.
func TestSelectionDigestCoversTheCoreSelection(t *testing.T) {
	digest := func(env map[string]string) string {
		a, err := New((&fakeHC{}).runner(), "/usr/local/bin/hc", func(k string) string { return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		return a.SelectionDigest()
	}
	base := digest(nil)
	if base == "" || digest(map[string]string{"HC_SESSION": "default"}) != base {
		t.Fatalf("an unset HC_SESSION and HC_SESSION=default must give one digest")
	}
	for _, k := range []string{"HC_SESSION", "HC_SOCKET", "XDG_RUNTIME_DIR", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "HOME"} {
		if digest(map[string]string{k: "x1"}) == base {
			t.Errorf("%s does not change the selection digest", k)
		}
	}
	if digest(map[string]string{"HC_TERMINAL_SOCKET": "/s"}) != base {
		t.Error("HC_TERMINAL_SOCKET changed the digest, but hc calls drop it")
	}
}

// hasLabel reports whether cmd carries --label <want>.
func hasLabel(cmd exec.SensitiveCommand, want string) bool {
	for i := 0; i+1 < len(cmd.Args); i++ {
		if cmd.Args[i].Equal(exec.MustFixed("--label")) && cmd.Args[i+1].Equal(exec.Opaque(want)) {
			return true
		}
	}
	return false
}

// hasParent reports whether cmd carries --parent <want>, and whether it
// carries --parent at all.
func hasParent(cmd exec.SensitiveCommand, want string) (match, present bool) {
	for i := 0; i < len(cmd.Args); i++ {
		if !cmd.Args[i].Equal(exec.MustFixed("--parent")) {
			continue
		}
		present = true
		if i+1 < len(cmd.Args) && cmd.Args[i+1].Equal(exec.Opaque(want)) {
			match = true
		}
	}
	return match, present
}

// TestNestUnderPassesTheParent is forgectl#1455: forgectl drops the
// launcher's HC_TERMINAL_* from every hc call, so hc cannot infer a parent and
// a worker sits at the top level of herdr-app. A launch asked to nest passes
// --parent <addr> to hc run and still passes --outlive-parent; one not asked
// passes no --parent.
func TestNestUnderPassesTheParent(t *testing.T) {
	const parent = "t11n"
	for _, nest := range []bool{true, false} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		run := f.runner()
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		if nest {
			if err := a.NestUnder(parent); err != nil {
				t.Fatal(err)
			}
		}
		startWorker(t, f, a)
		var create exec.SensitiveCommand
		for _, c := range run.Calls() {
			if c.Kind == exec.KindHcCreate {
				create = c
			}
		}
		if create.Kind != exec.KindHcCreate {
			t.Fatal("hc run was not recorded")
		}
		match, present := hasParent(create, parent)
		if match != nest || present != nest {
			t.Errorf("nest=%v: hc run --parent %s = %v (any --parent: %v)", nest, parent, match, present)
		}
		if !slices.ContainsFunc(create.Args, func(a exec.Arg) bool { return a.Equal(exec.MustFixed("--outlive-parent")) }) {
			t.Errorf("nest=%v: hc run lost --outlive-parent", nest)
		}
	}
}

// TestNestUnderRefusesAnythingButALocalAddress keeps a name, a remote
// address, and flag-shaped text out of hc run's argv.
func TestNestUnderRefusesAnythingButALocalAddress(t *testing.T) {
	a := newTestAdapter(t, &fakeHC{coreID: "core1", terminals: map[string]string{}}, "")
	for _, ok := range []string{"t7", "t11n", "t1r", "t0", "t" + strings.Repeat("1", 15)} {
		if err := a.NestUnder(ok); err != nil {
			t.Errorf("NestUnder(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "t", "tx", "T7", "t7 ", "orchestrator", "m5/t7", "--no-parent", "-t7", "t7;rm", "t" + strings.Repeat("1", 16)} {
		if err := a.NestUnder(bad); !errors.Is(err, ErrBadParent) {
			t.Errorf("NestUnder(%q) = %v, want ErrBadParent", bad, err)
		}
	}
}

// TestShowInSpaceLabelsTheTerminal is forgectl#1386: herdr-app shows an hc
// terminal only when it carries herdr.space=<id>, so a launch asked to show
// the worker adds that label to hc run, and one not asked adds none.
func TestShowInSpaceLabelsTheTerminal(t *testing.T) {
	const space = "sp8a41fc22e40d665646f4384830f2ff26"
	for _, show := range []bool{true, false} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		run := f.runner()
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		if show {
			if err := a.ShowInSpace(space); err != nil {
				t.Fatal(err)
			}
		}
		startWorker(t, f, a)
		var create exec.SensitiveCommand
		for _, c := range run.Calls() {
			if c.Kind == exec.KindHcCreate {
				create = c
			}
		}
		if got := hasLabel(create, "herdr.space="+space); got != show {
			t.Errorf("show=%v: hc run carries herdr.space = %v", show, got)
		}
		if create.Kind != exec.KindHcCreate {
			t.Fatal("hc run was not recorded")
		}
	}
	a := newTestAdapter(t, &fakeHC{coreID: "core1", terminals: map[string]string{}}, "")
	for _, bad := range []string{"", "sp 1", "sp;rm", "herdr.space=x", strings.Repeat("a", 65)} {
		if err := a.ShowInSpace(bad); !errors.Is(err, ErrBadSpace) {
			t.Errorf("ShowInSpace(%q) = %v, want ErrBadSpace", bad, err)
		}
	}
}

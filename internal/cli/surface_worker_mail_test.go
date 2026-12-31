//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/fake"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
)

// Environment names a launching or launched Claude session carries.
const (
	testClaudeSocketEnv = "CLAUDE_CODE_MESSAGING_SOCKET"
	testStateHomeEnv    = "XDG_STATE_HOME"
)

// claudeInbox listens as a Claude session's inbox socket and returns its path
// and what each connection sent. The directory is short because macOS caps a
// socket path at about 104 bytes.
func claudeInbox(t *testing.T) (string, <-chan string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "fi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 8)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			data, _ := io.ReadAll(conn)
			_ = conn.Close()
			if len(data) > 0 { // a reachability probe sends nothing
				got <- string(data)
			}
		}
	}()
	return path, got
}

// hcWorkerEnv runs an hc worker launch's real setup, build and launch steps in
// the current (launcher's) environment and returns the environment the harness
// would get. hc on PATH is a stub that fails every call, and the start goes to
// a fake backend that refuses it, so nothing runs.
func hcWorkerEnv(t *testing.T, name string, profileEnv map[string]string) []string {
	t.Helper()
	inv, _ := hcWorkerInvocation(t, name, "", profileEnv)
	return inv.Env
}

// hcWorkerInvocation is hcWorkerEnv with the whole invocation and what the
// launch printed as notes. An empty harness is dryRunDeps' codex.
func hcWorkerInvocation(t *testing.T, name, harness string, profileEnv map[string]string) (launch.Invocation, string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	top := dryRunRepo(t)
	deps := dryRunDeps(t)
	deps.Cfg.Launch.Defaults.Env = profileEnv

	spec := workerSpec{target: top, name: name, branch: "feat/" + name, surface: workerSurfaceHc, harness: harness}
	if harness == "claude" {
		deps.Cfg.Launch.Defaults.BinaryPath = stubHarness(t)
		cfgDir := t.TempDir()
		writeClaudeConfig(t, cfgDir, `{"projects":{"`+filepath.ToSlash(top)+`":{"hasTrustDialogAccepted":true}}}`)
		t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	}
	var warn bytes.Buffer
	setup, err := prepareWorker(t.Context(), &warn, deps, spec)
	if err != nil {
		t.Fatalf("prepareWorker: %v", err)
	}
	setup.adapter = fake.New(backend.KindHc)
	steps := setup.steps(deps, spec, "Fix it.", nil, &warn)
	built, err := steps.build(top)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := steps.launch(t.Context(), built.Invocation); err == nil {
		t.Fatal("the fake hc backend started a worker")
	}
	if strings.Contains(warn.String(), "cannot message its coordinator") {
		t.Fatalf("launch notes: %s", warn.String())
	}
	return built.Invocation, warn.String()
}

// becomeWorker swaps this process's forgectl and Claude identity for the
// worker's: the launched environment, its own inbox socket, and a state home
// other than the launcher's.
func becomeWorker(t *testing.T, env []string) {
	t.Helper()
	t.Setenv(testClaudeSocketEnv, filepath.Join(t.TempDir(), "worker.sock"))
	t.Setenv(testStateHomeEnv, t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for _, key := range []string{mail.EnvWorker, mail.EnvLedger, mail.EnvInbox, mail.EnvDrainWorker, mail.EnvLaunch} {
		t.Setenv(key, envValue(env, key))
	}
}

// launcherSession makes this process a coordinator's Claude session.
func launcherSession(t *testing.T, socket string) (stateHome string) {
	t.Helper()
	stateHome = t.TempDir()
	t.Setenv(testStateHomeEnv, stateHome)
	t.Setenv(testClaudeSocketEnv, socket)
	for _, key := range []string{mail.EnvWorker, mail.EnvLedger, mail.EnvInbox, mail.EnvDrainWorker, mail.EnvLaunch} {
		t.Setenv(key, "")
	}
	return stateHome
}

// TestHcWorkerEnvReachesItsCoordinator pins the environment an hc worker
// launch produces, and that `surface send coordinator` run with it posts to
// the launching session's inbox as that worker. It starts no worker.
//
// Mutations that turn it red: drop mail from prepareWorker's setup,
// req.WorkerEnv in workerSetup.steps, or the mail.register call before the
// start.
func TestHcWorkerEnvReachesItsCoordinator(t *testing.T) {
	socket, inbox := claudeInbox(t)
	stateHome := launcherSession(t, socket)

	// A profile's env must not be able to rename the worker.
	env := hcWorkerEnv(t, "w1", map[string]string{mail.EnvWorker: "other"})
	if got := envValue(env, mail.EnvWorker); got != "w1" {
		t.Errorf("%s = %q, want w1", mail.EnvWorker, got)
	}
	if got := envValue(env, mail.EnvDrainWorker); got != "1" {
		t.Errorf("%s = %q, want 1", mail.EnvDrainWorker, got)
	}
	ledger := envValue(env, mail.EnvLedger)
	if !strings.HasPrefix(ledger, filepath.Join(stateHome, "forgectl", "mail")+string(filepath.Separator)) {
		t.Fatalf("%s = %q, want the launcher's ledger under %s", mail.EnvLedger, ledger, stateHome)
	}
	if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, testClaudeSocketEnv+"=") }) {
		t.Error("the worker env carries the launcher's inbox socket")
	}

	becomeWorker(t, env)
	out, errOut, code := runSurface(t, "", "send", "coordinator", "DONE: tests pass")
	if code != 0 || !strings.Contains(out, " to coordinator") {
		t.Fatalf("send: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	select {
	case frame := <-inbox:
		if !strings.Contains(frame, `<forgectl from=\"w1\" kind=\"mail\"`) || !strings.Contains(frame, "DONE: tests pass") {
			t.Fatalf("the coordinator got %q", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing reached the coordinator's inbox")
	}
}

// TestHcWorkerReportsItsTurns: a worker launched from a Claude session runs
// this forgectl, by absolute path, at each end of a turn, and the report it
// makes is what lets a message reach it with no registry to look it up in.
// The coordinator's inbox lists what the worker sent (forgectl#1612).
func TestHcWorkerReportsItsTurns(t *testing.T) {
	socket, inbox := claudeInbox(t)
	stateHome := launcherSession(t, socket)
	inv, _ := hcWorkerInvocation(t, "w1", "claude", nil)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(inv.Env, mail.EnvBin); got != self {
		t.Errorf("%s = %q, want %q", mail.EnvBin, got, self)
	}
	settings := inv.Args[slices.Index(inv.Args, "--settings")+1]
	var doc struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err := json.Unmarshal([]byte(settings), &doc); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"Stop", "UserPromptSubmit"} {
		if h := doc.Hooks[event]; len(h) != 1 || h[0].Hooks[0].Command != "'"+self+"' surface event --harness claude" {
			t.Fatalf("%s hook = %+v in %s", event, h, settings)
		}
	}

	workerSocket, workerInbox := claudeInbox(t)
	t.Run("worker", func(t *testing.T) {
		becomeWorker(t, inv.Env)
		t.Setenv(testClaudeSocketEnv, workerSocket)
		if _, errOut, code := runSurface(t, `{"hook_event_name":"UserPromptSubmit"}`, "event", "--harness", "claude"); code != 0 {
			t.Fatalf("event: exit %d, %s", code, errOut)
		}
		if _, errOut, code := runSurface(t, "", "send", "coordinator", "DONE"); code != 0 {
			t.Fatalf("worker send: exit %d, %s", code, errOut)
		}
		<-inbox
	})

	t.Setenv(testStateHomeEnv, stateHome)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	out, errOut, code := runSurface(t, "", "inbox", "--json")
	if code != 0 || !strings.Contains(out, `"from": "w1"`) || !strings.Contains(out, `"body": "DONE"`) {
		t.Fatalf("coordinator inbox: exit %d, %s %s", code, out, errOut)
	}
	if out, errOut, code := runSurface(t, "", "send", "w1", "next task", "--watch"); code != 0 {
		t.Fatalf("send to the worker: exit %d, %s %s", code, out, errOut)
	}
	select {
	case frame := <-workerInbox:
		if !strings.Contains(frame, "next task") {
			t.Errorf("the worker got %q", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing reached the worker's inbox")
	}
	t.Run("worker goes idle", func(t *testing.T) {
		becomeWorker(t, inv.Env)
		if _, errOut, code := runSurface(t, `{"hook_event_name":"Stop"}`, "event", "--harness", "claude"); code != 0 {
			t.Fatalf("event: exit %d, %s", code, errOut)
		}
		select {
		case frame := <-inbox:
			if !strings.Contains(frame, "w1 finished its turn and is idle") {
				t.Errorf("the coordinator got %q", frame)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no idle notice reached the coordinator")
		}
	})
}

// TestWorkerTurnHookPath: a forgectl path no shell quoting carries is a note,
// not a hook that runs something else.
func TestWorkerTurnHookPath(t *testing.T) {
	var warn bytes.Buffer
	if got := (&workerMail{self: "/opt/my tools/forgectl"}).turnHook(&warn); got != "'/opt/my tools/forgectl' surface event --harness claude" || warn.Len() != 0 {
		t.Errorf("hook = %q, note %q", got, warn.String())
	}
	if got := (&workerMail{self: "/opt/it's/forgectl"}).turnHook(&warn); got != "" || !strings.Contains(warn.String(), "will not report its turns") {
		t.Errorf("hook = %q, note %q", got, warn.String())
	}
	if got := (*workerMail)(nil).turnHook(&warn); got != "" {
		t.Errorf("a worker with no coordinator got hook %q", got)
	}
}

// TestNoteForgectlOnPath: the launch says so when the worker's bare
// `forgectl surface send` would run another copy, or none.
func TestNoteForgectlOnPath(t *testing.T) {
	bin := func(mode os.FileMode) string {
		p := filepath.Join(t.TempDir(), "forgectl")
		if err := os.WriteFile(p, []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	self, other, plain := bin(0o700), bin(0o700), bin(0o600)
	link := filepath.Join(t.TempDir(), "forgectl")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		path []string
		want string
	}{
		{"this one", []string{self, other}, ""},
		{"a link to this one", []string{link, other}, ""},
		{"not executable is passed over", []string{plain, self}, ""},
		{"another first", []string{other, self}, "not this forgectl"},
		{"none", []string{plain}, "no forgectl is on this worker's PATH"},
	} {
		dirs := make([]string, 0, len(tc.path))
		for _, p := range tc.path {
			dirs = append(dirs, filepath.Dir(p))
		}
		var warn bytes.Buffer
		(&workerMail{self: self}).noteForgectlOnPath([]string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator))}, &warn)
		if tc.want == "" && warn.Len() != 0 || !strings.Contains(warn.String(), tc.want) {
			t.Errorf("%s: note = %q, want %q", tc.name, warn.String(), tc.want)
		}
	}
}

// TestWorkerOfANonClaudeLauncher: a launcher with no inbox gives its worker no
// name and no ledger, and the worker's send says there is no coordinator.
func TestWorkerOfANonClaudeLauncher(t *testing.T) {
	stateHome := launcherSession(t, "")
	env := hcWorkerEnv(t, "w1", nil)
	for _, key := range []string{mail.EnvWorker, mail.EnvLedger} {
		if got := envValue(env, key); got != "" {
			t.Errorf("%s = %q, want unset", key, got)
		}
	}
	if _, err := os.Stat(filepath.Join(stateHome, "forgectl", "mail")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the launch left a mail ledger: %v", err)
	}
	becomeWorker(t, env)
	if _, errOut, code := runSurface(t, "", "send", "coordinator", "hi"); code != exitUsage || !strings.Contains(errOut, "no coordinator to message") {
		t.Fatalf("send: exit %d, stderr %q", code, errOut)
	}
}

// TestWorkerMailRegisterFailureIsANote: an unwritable ledger never stops the
// launch.
func TestWorkerMailRegisterFailureIsANote(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := &workerMail{ledger: filepath.Join(file, "ledger"), name: "w1", coordinator: mail.Worker{Name: mail.CoordinatorName}}
	var warn bytes.Buffer
	m.register(launch.Invocation{Harness: "claude", CWD: "/w"}, &warn)
	if !strings.Contains(warn.String(), "cannot message its coordinator") {
		t.Fatalf("note = %q", warn.String())
	}
}

// TestWorkerNamesTheRosterReserves are refused before anything is created.
func TestWorkerNamesTheRosterReserves(t *testing.T) {
	for _, name := range []string{mail.CoordinatorName, mail.SystemSender} {
		_, err := prepareWorker(context.Background(), io.Discard, module.Deps{}, workerSpec{name: name, surface: workerSurfaceHc})
		if ExitCode(err) != exitUsage || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("--name %s: %v, want a reserved-name usage error", name, err)
		}
	}
}

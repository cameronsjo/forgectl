// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/sessions"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func isolateSessionsEnv(t *testing.T) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", base)
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(k, filepath.Join(base, strings.ToLower(k)))
	}
}

func runSessionsJSON(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	prev := jsonOSArgs
	jsonOSArgs = func() []string { return args }
	t.Cleanup(func() { jsonOSArgs = prev })

	prevProbe := sessionsProbeUnsafe
	sessionsProbeUnsafe = func(theme.Mode) bool { return true }
	t.Cleanup(func() { sessionsProbeUnsafe = prevProbe })

	root := newPreparedSessionsRoot(module.Deps{Runner: &exec.FakeRunner{}})
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := runRoot(context.Background(), root, theme.Default())
	return out.String(), errOut.String(), err
}

func decodeOneStderrObject(t *testing.T, stderr string) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(stderr), &obj); err != nil {
		t.Fatalf("stderr = %q, want one JSON object: %v", stderr, err)
	}
	return obj
}

func TestSessionsJSONMissingSetupCode(t *testing.T) {
	for _, args := range [][]string{
		{"sync"},
		{"search", "q"},
		{"why", "q"},
		{"last", "repo"},
	} {
		isolateSessionsEnv(t)
		t.Setenv("FORGECTL_SESSIONS_DSN", "")
		_, stderr, err := runSessionsJSON(t, append(args, "--json")...)
		if err == nil {
			t.Fatalf("%v: no error", args)
		}
		if got := decodeOneStderrObject(t, stderr)["code"]; got != "not_configured" {
			t.Errorf("%v: code = %v, want not_configured", args, got)
		}
		if got := ExitCode(err); got != exitUsage {
			t.Errorf("%v: exit = %d, want %d", args, got, exitUsage)
		}
	}
}

func TestSessionsJSONUnavailableCode(t *testing.T) {
	for _, args := range [][]string{
		{"sync"},
		{"search", "q"},
		{"why", "q"},
		{"last", "repo"},
	} {
		isolateSessionsEnv(t)
		t.Setenv("FORGECTL_SESSIONS_DSN", "postgres://u@127.0.0.1:1/x?sslmode=disable")
		_, stderr, err := runSessionsJSON(t, append(args, "--json")...)
		if err == nil {
			t.Fatalf("%v: no error", args)
		}
		if got := decodeOneStderrObject(t, stderr)["code"]; got != "unavailable" {
			t.Errorf("%v: code = %v, want unavailable", args, got)
		}
		if got := ExitCode(err); got != exitFailed {
			t.Errorf("%v: exit = %d, want %d", args, got, exitFailed)
		}
	}
}

func TestSessionsJSONMalformedDSNStaysFailed(t *testing.T) {
	isolateSessionsEnv(t)
	t.Setenv("FORGECTL_SESSIONS_DSN", "postgres://u@127.0.0.1:notaport/x")
	_, stderr, err := runSessionsJSON(t, "last", "repo", "--json")
	if got := decodeOneStderrObject(t, stderr)["code"]; got != jsonCodeFailed || ExitCode(err) != exitFailed {
		t.Errorf("code = %v, exit = %d; want failed and 1", got, ExitCode(err))
	}
}

func TestRunFailureCode_SessionsUnreachable(t *testing.T) {
	err := fmt.Errorf("x: %w", sessions.ErrUnreachable)
	if got := runFailureCode(err); got != "unavailable" {
		t.Errorf("runFailureCode = %q, want unavailable", got)
	}
}

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"errors"
	"fmt"
	osexec "os/exec"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghfail"
	"github.com/cameronsjo/forgectl/internal/review"
	"github.com/cameronsjo/forgectl/internal/sessions"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/merge"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// ghDown is a runner whose every gh call fails with err.
func ghDown(err error) *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return "", err }}
}

func ghStderr(text string) error {
	return &exec.CommandError{Name: "gh", ExitCode: 1, Stderr: text, Err: errors.New("exit status 1")}
}

var (
	errGhMissing     = &exec.CommandError{Name: "gh", ExitCode: -1, Err: &osexec.Error{Name: "gh", Err: osexec.ErrNotFound}}
	errGhUnreachable = ghStderr("error connecting to api.github.com")
)

// TestJSONMissingSetupCode pins the forgectl#1150 decision: missing setup
// reports not_configured, and the exit status each verb already used stays.
func TestJSONMissingSetupCode(t *testing.T) {
	for _, tt := range []struct {
		args []string
		exit int
	}{
		{[]string{"surface", "list"}, exitUsage}, // no hc on PATH
		{[]string{"surface", "ready", "nope"}, exitUsage},
		{[]string{"surface", "wait", "nope"}, exitUsage},
		{[]string{"surface", "read", "nope"}, exitUsage},
		{[]string{"surface", "close", "nope"}, exitUsage},
		{[]string{"surface", "status", "nope"}, exitUsage},
		{[]string{"sessions", "sync"}, exitUsage}, // no DSN
		{[]string{"sessions", "search", "q"}, exitUsage},
		{[]string{"sessions", "why", "q"}, exitUsage},
		{[]string{"sessions", "last", "repo"}, exitUsage},
		{[]string{"pr", "prs"}, exitFailed}, // no gh on PATH
		{[]string{"review"}, exitFailed},
	} {
		isolateJSONContractEnv(t)
		t.Setenv("PATH", t.TempDir())
		t.Setenv("FORGECTL_SESSIONS_DSN", "")
		_, stderr, err := runJSONThroughFang(t, productionJSONRoot(ghDown(errGhMissing)), append(tt.args, "--json")...)
		if err == nil {
			t.Fatalf("%v: no error", tt.args)
		}
		if got := decodeOneStderrObject(t, stderr)["code"]; got != "not_configured" {
			t.Errorf("%v: code = %v, want not_configured", tt.args, got)
		}
		if got := ExitCode(err); got != tt.exit {
			t.Errorf("%v: exit = %d, want %d", tt.args, got, tt.exit)
		}
	}
}

// TestJSONUnavailableCode: a configured service that did not answer reports
// unavailable at exit 1. Exit 5 stays reserved (ADR-0015).
func TestJSONUnavailableCode(t *testing.T) {
	for _, args := range [][]string{
		{"sessions", "sync"},
		{"sessions", "search", "q"},
		{"sessions", "why", "q"},
		{"sessions", "last", "repo"},
		{"pr", "prs"},
		{"review"},
	} {
		isolateJSONContractEnv(t)
		// Port 1 refuses the connection, so nothing leaves the machine.
		t.Setenv("FORGECTL_SESSIONS_DSN", "postgres://u@127.0.0.1:1/x?sslmode=disable")
		_, stderr, err := runJSONThroughFang(t, productionJSONRoot(ghDown(errGhUnreachable)), append(args, "--json")...)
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

// TestJSONFailedStaysFailed: an answer that says no, and a mix of causes, are
// neither code.
func TestJSONFailedStaysFailed(t *testing.T) {
	mixed := &exec.FakeRunner{RunFunc: func(_ string, args []string) (string, error) {
		for _, a := range args {
			if a == "--author" {
				return "", errGhUnreachable
			}
		}
		return "", ghStderr("HTTP 401: Bad credentials")
	}}
	for name, tt := range map[string]struct {
		run  exec.Runner
		dsn  string
		args []string
	}{
		"gh not signed in": {ghDown(ghStderr("run gh auth login")), "", []string{"pr", "prs"}},
		"gh rate limited":  {ghDown(ghStderr("API rate limit exceeded")), "", []string{"review"}},
		"mixed causes":     {mixed, "", []string{"pr", "prs"}},
		"malformed DSN":    {&exec.FakeRunner{}, "postgres://u@127.0.0.1:notaport/x", []string{"sessions", "last", "repo"}},
	} {
		isolateJSONContractEnv(t)
		t.Setenv("FORGECTL_SESSIONS_DSN", tt.dsn)
		_, stderr, err := runJSONThroughFang(t, productionJSONRoot(tt.run), append(tt.args, "--json")...)
		if got := decodeOneStderrObject(t, stderr)["code"]; got != jsonCodeFailed || ExitCode(err) != exitFailed {
			t.Errorf("%s: code = %v, exit = %d; want failed and 1", name, got, ExitCode(err))
		}
	}
}

// TestReviewAllSourcesFailedCode: two sources that fail for different reasons
// share no cause, so the code stays failed.
func TestReviewAllSourcesFailedCode(t *testing.T) {
	down := fakeReviewSource{err: ghfail.WithCause(review.ErrGitHubQueriesUnavailable, ghfail.Unreachable)}
	for _, tt := range []struct {
		srcs []review.Source
		want string
	}{
		{[]review.Source{down}, "unavailable"},
		{[]review.Source{down, fakeReviewSource{err: errors.New("gitea: boom")}}, "failed"},
	} {
		cmd := newReviewCmdForSources(tt.srcs, filepath.Join(t.TempDir(), "r.json"), review.GitHubHost, theme.Theme{})
		_, stderr, _ := runJSONThroughFang(t, wrapJSONRoot(cmd), "review", "--json")
		if got := decodeOneStderrObject(t, stderr)["code"]; got != tt.want {
			t.Errorf("%d source(s): code = %v, want %s", len(tt.srcs), got, tt.want)
		}
	}
}

// TestRunFailureCodeFromChain covers the causes no production verb can reach
// in a test, and the errors that must not match.
func TestRunFailureCodeFromChain(t *testing.T) {
	remote := deskAsksRemote{Host: "h", Bin: "forgectl"}
	notFound := &osexec.Error{Name: "x", Err: osexec.ErrNotFound}
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"program missing at exit 1":      {fmt.Errorf("run: %w", notFound), "not_configured"},
		"program missing at exit 2":      {WithExitCode(fmt.Errorf("run: %w", notFound), exitUsage), "not_configured"},
		"hc missing":                     {WithExitCode(fmt.Errorf("x: %w", errHcNotOnPath), exitUsage), "not_configured"},
		"ssh missing":                    {deskRemoteResult("desk ask", remote, -1, notFound, "lost"), "not_configured"},
		"ssh refused or down":            {deskRemoteResult("desk ask", remote, deskExitSSH, nil, "lost"), "failed"},
		"hc core down":                   {WithExitCode(hcadapter.ErrCoreNotRunning, exitFailed), "unavailable"},
		"hc core elsewhere":              {WithExitCode(hcadapter.ErrCoreElsewhere, exitFailed), "failed"},
		"sessions database down":         {fmt.Errorf("x: %w", sessions.ErrUnreachable), "unavailable"},
		"gh timed out":                   {ghfail.WithCause(errors.New("x"), ghfail.Timeout), "unavailable"},
		"another program's CommandError": {ghStderr("connection refused"), "failed"},
	} {
		if got := runFailureCode(tt.err); got != tt.want {
			t.Errorf("%s: code = %q, want %q", name, got, tt.want)
		}
	}
}

// TestDeskRemoteMissingBinaryCode: the remote host has no forgectl.
func TestDeskRemoteMissingBinaryCode(t *testing.T) {
	c := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error {
		return deskRemoteResult("desk ask", deskAsksRemote{Host: "h", Bin: "forgectl"}, deskExitNotFound, nil, "lost")
	}}
	c.Flags().Bool("json", false, "")
	_, stderr, err := runJSONThroughFang(t, wrapJSONRoot(c), "x", "--json")
	if got := decodeOneStderrObject(t, stderr)["code"]; got != "not_configured" || ExitCode(err) != deskExitNotFound {
		t.Errorf("code = %v, exit = %d; want not_configured and %d", got, ExitCode(err), deskExitNotFound)
	}
}

// TestSurfaceStatusFailureCode: status reads GitHub through a raw runner
// error, so the verb attaches the category itself.
func TestSurfaceStatusFailureCode(t *testing.T) {
	for want, gh := range map[string]error{
		"unavailable":    errGhUnreachable,
		"not_configured": errGhMissing,
		"failed":         ghStderr("HTTP 401: Bad credentials"),
	} {
		_, err := runStatusCmd(t, statusTestDeps(t, statusRow1204(), ghDown(gh)), "gh1175-forgectl")
		if !errors.Is(err, merge.ErrRead) {
			t.Fatalf("%s: err = %v, want merge.ErrRead", want, err)
		}
		if got := runFailureCode(err); got != want {
			t.Errorf("code = %q, want %q", got, want)
		}
	}
}

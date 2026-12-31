// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"slices"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
)

// TestSweepGitHubFailureCode: sweep's two GitHub reads share a code only when
// they failed for the same reason.
func TestSweepGitHubFailureCode(t *testing.T) {
	for _, tt := range []struct {
		name         string
		open, merged error
		want         string
	}{
		{"both unreachable", errGhUnreachable, errGhUnreachable, "unavailable"},
		{"gh missing", errGhMissing, errGhMissing, "not_configured"},
		{"mixed", errGhUnreachable, ghStderr("HTTP 401: Bad credentials"), "failed"},
	} {
		e := newSweepEnv(t)
		run := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
			switch {
			case name != "gh":
				return "", errGhMissing // herdr is absent: it only degrades the ledger
			case slices.Contains(args, "search"):
				return "", tt.merged
			}
			return "", tt.open
		}}
		_, _, err := sweepRun(t, module.Deps{Cfg: sweepCfg(e), Runner: run}, "--json")
		if err == nil || ExitCode(err) != exitFailed {
			t.Fatalf("%s: err = %v, exit %d; want exit 1", tt.name, err, ExitCode(err))
		}
		if got := runFailureCode(err); got != tt.want {
			t.Errorf("%s: code = %q, want %q", tt.name, got, tt.want)
		}
	}
}

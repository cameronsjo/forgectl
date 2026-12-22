// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"strings"
	"testing"
	"time"
)

func TestRecheck(t *testing.T) {
	a := killed("t10", "/w/a", time.Hour, labels("agent.kind", "codex", "agent.session", sidA))
	b := killed("t11", "/w/b", time.Hour, labels("agent.kind", "codex", "agent.session", sidB))
	chosen := plan([]Terminal{a, b}, nil)
	if len(chosen) != 2 {
		t.Fatalf("fixture: %d rows", len(chosen))
	}
	restored := a
	restored.Labels = labels("agent.kind", "codex", "agent.session", sidA, "agent.state", "restored")
	running := Terminal{Address: "t50", State: "live", Foreground: []string{"/bin/codex", "resume", sidB}}
	for name, tc := range map[string]struct {
		fresh   []Terminal
		dismiss bool
		keep    int
		skipped map[string]string // session -> action
	}{
		"nothing changed":                 {fresh: []Terminal{a, b}, keep: 2},
		"A restored meanwhile":            {fresh: []Terminal{restored, b}, keep: 1, skipped: map[string]string{sidA: ActionSkippedLive}},
		"B now running":                   {fresh: []Terminal{a, b, running}, keep: 1, skipped: map[string]string{sidB: ActionSkippedLive}},
		"dismiss skips a running session": {fresh: []Terminal{a, b, running}, dismiss: true, keep: 1, skipped: map[string]string{sidB: ActionSkippedLive}},
	} {
		keep, skipped := Recheck(chosen, plan(tc.fresh, nil), tc.dismiss)
		if len(keep) != tc.keep || len(skipped) != len(tc.skipped) {
			t.Errorf("%s: keep %d skipped %+v", name, len(keep), skipped)
			continue
		}
		for _, s := range skipped {
			if tc.skipped[s.Row.Session] != s.Action {
				t.Errorf("%s: %s skipped as %s", name, s.Row.Session, s.Action)
			}
		}
	}
}

// A labelled login shell is what a core restart leaves, and also what a
// harness started from a shell prompt leaves when it exits normally. Only a
// shell that started with the core starts selected.
func TestPlanResetShellNeedsRestartEvidence(t *testing.T) {
	const core = int64(1_000_000_000_000)
	coreMS := ms(10 * time.Minute)
	shell := func(procStart, coreStart int64) Terminal {
		return Terminal{Address: "t14", State: "live", Cwd: "/w", Argv: []string{"/bin/zsh", "-l"}, Foreground: []string{"/bin/zsh", "-l"},
			CreatedMS: ms(3 * time.Hour), StatusMS: ms(time.Minute), Labels: labels("agent.kind", "codex", "agent.session", sidD),
			ProcStart: procStart, CoreStart: coreStart, CoreStartMS: coreMS}
	}
	newer := shell(core, core)
	newer.CreatedMS = coreMS - 1000 // opened as the core started, not kept from before
	for name, tc := range map[string]struct {
		term     Terminal
		signal   string
		selected bool
	}{
		"shell started with the core":     {shell(core, core), "restarted", true},
		"shell older than the core":       {shell(core-core/2, core), "shell", false},
		"start times unknown":             {shell(0, 0), "shell", false},
		"core start unknown":              {shell(core, 0), "shell", false},
		"terminal no older than the core": {newer, "shell", false},
		"killed terminals need no proof":  {killed("t15", "/w", time.Hour, labels("agent.kind", "codex", "agent.session", sidD)), "closed", true},
	} {
		rows := plan([]Terminal{tc.term}, nil)
		if len(rows) != 1 {
			t.Fatalf("%s: %d rows", name, len(rows))
		}
		r := rows[0]
		if r.Action != ActionRestore || r.Signal != tc.signal || r.Selected != tc.selected {
			t.Errorf("%s: action %s signal %s selected %v", name, r.Action, r.Signal, r.Selected)
		}
		if !tc.selected && !strings.Contains(r.Note, "may have exited normally") {
			t.Errorf("%s: note %q", name, r.Note)
		}
		if tc.selected && r.Note != "" {
			t.Errorf("%s: note %q on a selected row", name, r.Note)
		}
	}
}

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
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

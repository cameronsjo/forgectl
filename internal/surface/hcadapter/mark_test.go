// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package hcadapter

import (
	"context"
	"errors"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

const testUUID = "01a26668-e13c-71db-b174-9b57f660d915"

func TestValidHarnessSession(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{testUUID, true},
		{"9cd66dc7-1670-48ec-ad0f-f48726c49ea8", true},
		{"9CD66DC7-1670-48EC-AD0F-F48726C49EA8", false}, // uppercase is not what any harness writes
		{"9cd66dc7", false},                             // partial ids match other sessions
		{"9cd66dc7-1670-48ec-ad0f-f48726c49ea", false},
		{"9cd66dc7-1670-48ec-ad0f-f48726c49ea8x", false},
		{"9cd66dc7_1670-48ec-ad0f-f48726c49ea8", false},
		{"-cd66dc7-1670-48ec-ad0f-f48726c49ea8", false},
		{"../../../../../../tmp/session-file.jsonl", false},
		{"", false},
	} {
		if got := ValidHarnessSession(tc.in); got != tc.want {
			t.Errorf("ValidHarnessSession(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestMarkLabelsTheTerminal(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	run := f.runner()
	a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Mark(context.Background(), "t2b5", AgentIdentity{Kind: "agy", Session: testUUID, State: "ended"}); err != nil {
		t.Fatalf("Mark: %v", err)
	}
	calls := run.Calls()
	if len(calls) != 1 || calls[0].Kind != exec.KindHcLabel {
		t.Fatalf("calls = %+v, want one hc label", calls)
	}
	c := calls[0]
	if !c.Args[0].Equal(exec.MustFixed("label")) || !c.Args[2].Equal(exec.Opaque("t2b5")) {
		t.Errorf("argv does not start label -- t2b5: %+v", c.Args)
	}
	for _, want := range []string{"agent.kind=agy", "agent.session=" + testUUID, "agent.state=ended"} {
		found := false
		for _, a := range c.Args {
			if a.Equal(exec.Opaque(want)) {
				found = true
			}
		}
		if !found {
			t.Errorf("hc label missing %s", want)
		}
	}
}

func TestMarkWithoutStateClearsIt(t *testing.T) {
	for _, tc := range []struct {
		state, want, notWant string
	}{
		{"", "agent.state=", ""},
		{"ended", "agent.state=ended", "agent.state="},
	} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		run := f.runner()
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Mark(context.Background(), "t2b5", AgentIdentity{Kind: "claude", Session: testUUID, State: tc.state}); err != nil {
			t.Fatalf("Mark(state %q): %v", tc.state, err)
		}
		calls := run.Calls()
		if len(calls) != 1 {
			t.Fatalf("state %q: calls = %+v, want one hc label", tc.state, calls)
		}
		has := func(s string) bool {
			for _, arg := range calls[0].Args {
				if arg.Equal(exec.Opaque(s)) {
					return true
				}
			}
			return false
		}
		if !has(tc.want) {
			t.Errorf("state %q: hc label missing %q: %+v", tc.state, tc.want, calls[0].Args)
		}
		if tc.notWant != "" && has(tc.notWant) {
			t.Errorf("state %q: hc label has %q: %+v", tc.state, tc.notWant, calls[0].Args)
		}
	}
}

func TestMarkRefusesBeforeHcRuns(t *testing.T) {
	good := AgentIdentity{Kind: "codex", Session: testUUID}
	for name, tc := range map[string]struct {
		addr string
		id   AgentIdentity
	}{
		"name not address": {"worker-1", good},
		"machine address":  {"m5/t7", good},
		"flag as address":  {"-t7", good},
		"unknown kind":     {"t7", AgentIdentity{Kind: "bash", Session: testUUID}},
		"no kind":          {"t7", AgentIdentity{Session: testUUID}},
		"partial session":  {"t7", AgentIdentity{Kind: "pi", Session: "01a26668"}},
		"path session":     {"t7", AgentIdentity{Kind: "pi", Session: "/tmp/x.jsonl"}},
		"worker set":       {"t7", AgentIdentity{Kind: "codex", Session: testUUID, Worker: "w"}},
		"unknown state":    {"t7", AgentIdentity{Kind: "codex", Session: testUUID, State: "gone"}},
	} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		run := f.runner()
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		err = a.Mark(context.Background(), tc.addr, tc.id)
		if !errors.Is(err, ErrBadMark) && !errors.Is(err, ErrBadAgentIdentity) {
			t.Errorf("%s: Mark = %v, want a refusal", name, err)
		}
		if n := len(run.Calls()); n != 0 {
			t.Errorf("%s: hc ran %d time(s) for a refused mark", name, n)
		}
	}
}

func TestParseAgentLabelsReadsState(t *testing.T) {
	got := ParseAgentLabels(map[string]string{LabelAgentKind: "agy", LabelAgentSession: testUUID, LabelAgentState: "restored"})
	if got.Kind != "agy" || got.State != "restored" {
		t.Errorf("ParseAgentLabels = %+v", got)
	}
	if got := ParseAgentLabels(map[string]string{LabelAgentState: "rm -rf"}); got.State != "" {
		t.Errorf("bad state kept: %+v", got)
	}
}

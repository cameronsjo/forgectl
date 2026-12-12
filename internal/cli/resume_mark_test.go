// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"strings"
	"testing"
	"time"
)

const markUUID = "9cd66dc7-1670-48ec-ad0f-f48726c49ea8"

func TestPlanMark(t *testing.T) {
	base := markRequest{Harness: "codex", Session: markUUID, Terminal: "t2b5"}
	with := func(f func(*markRequest)) markRequest { r := base; f(&r); return r }
	fresh := markStampText("t2b5", "")
	for _, tc := range []struct {
		name                 string
		req                  markRequest
		stdin, stamp         string
		age                  time.Duration
		stampOK              bool
		wantSkip, wantRefuse string
	}{
		{name: "writes", req: base},
		{name: "outside hc", req: with(func(r *markRequest) { r.Terminal = "" }), wantSkip: "not in an hc terminal"},
		{name: "name is not an address", req: with(func(r *markRequest) { r.Terminal = "worker" }), wantSkip: "not in an hc terminal"},
		{name: "unknown harness", req: with(func(r *markRequest) { r.Harness = "bash" }), wantRefuse: "unknown harness"},
		{name: "bad state", req: with(func(r *markRequest) { r.State = "restored" }), wantRefuse: "state must be ended"},
		{name: "partial id", req: with(func(r *markRequest) { r.Session = "9cd66dc7" }), wantRefuse: "canonical"},
		{name: "path id", req: with(func(r *markRequest) { r.Session = "/tmp/s.jsonl" }), wantRefuse: "canonical"},
		{name: "hook stdin wins over flag", req: with(func(r *markRequest) { r.HookStdin = true; r.Session = "x" }), stdin: markUUID},
		{name: "hook stdin empty", req: with(func(r *markRequest) { r.HookStdin = true }), wantRefuse: "canonical"},
		{name: "fresh stamp skips", req: base, stamp: fresh, age: 5 * time.Second, stampOK: true, wantSkip: "unchanged"},
		{name: "old stamp writes", req: base, stamp: fresh, age: 31 * time.Second, stampOK: true},
		{name: "moved terminal writes", req: base, stamp: markStampText("t9", ""), age: time.Second, stampOK: true},
		{name: "state change writes", req: with(func(r *markRequest) { r.State = "ended" }), stamp: fresh, age: time.Second, stampOK: true},
	} {
		got := planMark(tc.req, tc.stdin, tc.stamp, tc.age, tc.stampOK)
		if !strings.Contains(got.Skip, tc.wantSkip) || (tc.wantSkip == "" && got.Skip != "") {
			t.Errorf("%s: skip = %q, want %q", tc.name, got.Skip, tc.wantSkip)
		}
		if !strings.Contains(got.Refuse, tc.wantRefuse) || (tc.wantRefuse == "" && got.Refuse != "") {
			t.Errorf("%s: refuse = %q, want %q", tc.name, got.Refuse, tc.wantRefuse)
		}
		if tc.wantSkip == "" && tc.wantRefuse == "" && got.ID.Session != markUUID {
			t.Errorf("%s: session = %q, want %q", tc.name, got.ID.Session, markUUID)
		}
	}
}

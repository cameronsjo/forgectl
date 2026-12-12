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
	ended := with(func(r *markRequest) { r.HookStdin = true; r.State = "ended" })
	for _, tc := range []struct {
		name                 string
		req                  markRequest
		stdin, stamp         string
		reason               string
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
		{name: "flag ended without a payload still ends", req: with(func(r *markRequest) { r.State = "ended" })},
		{name: "session end: prompt_input_exit ends", req: ended, stdin: markUUID, reason: "prompt_input_exit"},
		{name: "session end: logout ends", req: ended, stdin: markUUID, reason: "logout"},
		{name: "session end: clear ends", req: ended, stdin: markUUID, reason: "clear"},
		{name: "session end: other is a hangup", req: ended, stdin: markUUID, reason: "other", wantSkip: "without an explicit exit"},
		{name: "session end: missing reason", req: ended, stdin: markUUID, wantSkip: "without an explicit exit"},
		{name: "session end: unknown reason", req: ended, stdin: markUUID, reason: "Logout", wantSkip: "without an explicit exit"},
		{name: "session end: bad id still refused", req: ended, stdin: "x", reason: "other", wantRefuse: "canonical"},
		{name: "interactive claude writes", req: with(func(r *markRequest) { r.Harness = "claude"; r.Entrypoint = "cli" })},
		{name: "claude from before the entrypoint env writes", req: with(func(r *markRequest) { r.Harness = "claude" })},
		{name: "claude -p skips", req: with(func(r *markRequest) { r.Harness = "claude"; r.Entrypoint = "sdk-cli" }), wantSkip: "not an interactive"},
		{name: "claude SDK skips", req: with(func(r *markRequest) { r.Harness = "claude"; r.Entrypoint = "sdk-ts" }), wantSkip: "not an interactive"},
		{name: "entrypoint is claude's alone", req: with(func(r *markRequest) { r.Entrypoint = "sdk-cli" })},
		{name: "foreground is this harness", req: with(func(r *markRequest) { r.Foreground = "codex" })},
		{name: "codex nested in a claude terminal", req: with(func(r *markRequest) { r.Foreground = "claude" }), wantSkip: "nested"},
		{name: "claude -p nested in a codex terminal", req: with(func(r *markRequest) { r.Harness = "claude"; r.Entrypoint = "sdk-cli"; r.Foreground = "codex" }), wantSkip: "not an interactive"},
		{name: "foreground unknown writes", req: with(func(r *markRequest) { r.Foreground = "" })},
	} {
		got := planMark(tc.req, markHookPayload{SessionID: tc.stdin, Reason: tc.reason}, tc.stamp, tc.age, tc.stampOK)
		if !strings.Contains(got.Skip, tc.wantSkip) || (tc.wantSkip == "" && got.Skip != "") {
			t.Errorf("%s: skip = %q, want %q", tc.name, got.Skip, tc.wantSkip)
		}
		if !strings.Contains(got.Refuse, tc.wantRefuse) || (tc.wantRefuse == "" && got.Refuse != "") {
			t.Errorf("%s: refuse = %q, want %q", tc.name, got.Refuse, tc.wantRefuse)
		}
		if tc.wantSkip == "" && tc.wantRefuse == "" && got.ID.Session != markUUID {
			t.Errorf("%s: session = %q, want %q", tc.name, got.ID.Session, markUUID)
		}
		if tc.wantSkip == "" && tc.wantRefuse == "" && got.ID.State != tc.req.State {
			t.Errorf("%s: state = %q, want %q", tc.name, got.ID.State, tc.req.State)
		}
	}
}

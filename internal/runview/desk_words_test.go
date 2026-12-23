// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package runview

import (
	"slices"
	"testing"
)

func TestDeskWords(t *testing.T) {
	ev := func(name, step string, kv ...string) Event {
		e := Event{Name: name, Step: step}
		for pair := range slices.Chunk(kv, 2) {
			e.Fields = append(e.Fields, Field{Key: pair[0], Value: pair[1]})
		}
		return e
	}
	for _, c := range []struct {
		e    Event
		want string
	}{
		{ev("RUN-START", "", "steps", "3", "jobs", "4"), "run started · 3 steps"},
		{ev("RUN-START", "", "steps", "1"), "run started · 1 step"},
		{ev("RUN-START", ""), "run started"},
		{ev("STEP-START", "lint", "deps", ""), "lint started"},
		{ev("STEP-START", "pack", "deps", "lint,test"), "pack started · after lint, test"},
		{ev("STEP-END", "lint", "rc", "0", "dur", "0.5"), "lint done in 0.5s"},
		{ev("STEP-END", "script"), "script done"},
		{ev("STEP-FAIL", "test", "rc", "1", "dur", "0.0", "reason", "failed"), "test failed · exit 1 after 0.0s"},
		{ev("STEP-FAIL", "test", "rc", "124", "dur", "5.0", "reason", "timeout"), "test timed out after 5.0s"},
		{ev("STEP-FAIL", "test", "rc", "143", "reason", "cancelled"), "test cancelled"},
		{ev("STEP-SKIP", "publish", "reason", "dep-failed:test"), "publish skipped · test failed"},
		{ev("STEP-SKIP", "publish", "reason", "fail-fast"), "publish skipped · fail-fast"},
		{ev("STEP-WARN", "lint", "msg", "no output key"), "lint warning · no output key"},
		{ev("RUN-END", "", "rc", "0", "ok", "3", "failed", "0", "skipped", "0"), "run finished · exit 0 · 3 ok"},
		{ev("RUN-END", "", "rc", "1", "reason", "failed", "ok", "1", "failed", "1", "skipped", "1"), "run failed · exit 1 · 1 ok · 1 failed · 1 skipped"},
		{ev("RUN-END", "", "rc", "143", "reason", "interrupted"), "run failed · exit 143 · interrupted"},
		{ev("RUN-LOST", "", "pid", "7"), "run lost · it stopped with no end"},
		{ev("STEP-END", "run", "rc", "0", "dur", "0.4", "reason", "ok"), "step run done in 0.4s"},
		{ev("STEP-FAIL", "run", "rc", "1", "reason", "failed"), "step run failed · exit 1"},
		{ev("STEP-END", "a", "rc", "0", "reason", "failed"), ""},
		{ev("RUN-END", "", "rc", "0", "reason", "failed"), ""},
		{ev("RUN-END", "", "reason", "failed"), ""},
		{ev("RUN-END", "", "rc", "0", "reason", "ok"), "run finished · exit 0"},
		{ev("STEP-START", ""), ""},
		{ev("SOMETHING", "x"), ""},
	} {
		if got := DeskWords(c.e); got != c.want {
			t.Errorf("%s: %q, want %q", c.e.Name, got, c.want)
		}
	}
}

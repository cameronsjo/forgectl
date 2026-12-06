// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
)

// A withdrawn ask sits in the closed list, says it was withdrawn and not
// answered, and takes no response.
func TestDeskAskWithdrawnIsClosedNotAnswered(t *testing.T) {
	s := deskAskFixture(ask.Ask{Title: "Approve the deploy"})
	w := ask.Response{ID: "resp-00000009", Ask: "ask-00000000", At: deskAskT0, Kind: ask.KindWithdrawn, Text: "merged elsewhere"}
	s.records = append(s.records, ask.Record{Response: &w})
	m := newDeskAskTestModel(t, s, nil)
	for i, r := range m.rows {
		if r.item != nil {
			m.cursor = i
		}
	}
	if it, ok := m.selectedAsk(); !ok || it.State != ask.StateWithdrawn {
		t.Fatalf("selected %+v", it)
	}
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{"Recently answered or withdrawn", "withdrawn", "withdrawn by the asker, not answered: merged elsewhere"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "respond: d done") {
		t.Errorf("the details offer responses on a withdrawn ask:\n%s", v)
	}
	m = deskAskPress(t, m, key("d"))
	if m.mode != deskAsksList || len(s.responses) != 0 || !strings.Contains(m.status, "withdrawn") {
		t.Fatalf("d on a withdrawn ask: mode %v responses %+v status %q", m.mode, s.responses, m.status)
	}
}

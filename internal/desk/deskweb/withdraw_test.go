//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskweb

import (
	"net/url"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
)

// TestPage_ShowsWithdrawalsInTheHistory pins that a withdrawn ask leaves the
// open list, shows in the closed history with its reason and who withdrew it,
// offers no response form, and cannot be answered from the page.
func TestPage_ShowsWithdrawalsInTheHistory(t *testing.T) {
	f := newFixture(t)
	tok := ask.AskerToken("session-mine")
	a, err := f.store.Add(ask.Ask{Title: "Approve the deploy", Bucket: ask.BucketNow, Asker: tok})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.Withdraw(ask.WithdrawRequest{Ask: a.ID, Reason: "merged <b>elsewhere</b>", Token: tok}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.Withdraw(ask.WithdrawRequest{Ask: f.askID, Reason: "cleanup", Token: tok, FromOther: true}); err != nil {
		t.Fatal(err)
	}
	f.login()
	body := f.do("GET", "/", nil, nil, true).Body.String()
	for _, want := range []string{
		"Recently answered or withdrawn",
		"withdrawn by the asker, not answered: merged &lt;b&gt;elsewhere&lt;/b&gt;",
		"withdrawn with --from-other (not by the asker), not answered: cleanup",
		"0 open",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, `name="ask" value="`+a.ID+`"`) {
		t.Error("the page offers a response form for a withdrawn ask")
	}
	hdr := map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://" + testHost}
	before := f.logSize()
	rec := f.do("POST", "/respond", url.Values{"csrf": {f.csrf()}, "ask": {a.ID}, "kind": {"done"}}, hdr, true)
	if rec.Header().Get("Location") != "/?m=closed" || f.logSize() != before {
		t.Fatalf("answering a withdrawn ask: location %q", rec.Header().Get("Location"))
	}
	if len(f.notify.calls) != 0 {
		t.Fatalf("a withdrawal notified: %v", f.notify.calls)
	}
}

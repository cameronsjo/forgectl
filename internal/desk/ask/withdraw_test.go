// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStateTerminal(t *testing.T) {
	for s, want := range map[State]bool{StateOpen: false, StateSnoozed: false, StateAnswered: true, StateWithdrawn: true} {
		if got := s.Terminal(); got != want {
			t.Errorf("%s.Terminal() = %v, want %v", s, got, want)
		}
	}
}

// A withdrawal is not a response the operator gives: respond, --allow and
// every front end that offers Kinds must never produce one.
func TestKindWithdrawnIsNotAResponseKind(t *testing.T) {
	if slices.Contains(Kinds, KindWithdrawn) {
		t.Fatal("KindWithdrawn is in Kinds")
	}
	if KindWithdrawn.Resolves() {
		t.Fatal("KindWithdrawn resolves (reads as an answer)")
	}
	if _, err := ParseKinds("done,withdrawn"); err == nil {
		t.Fatal("ParseKinds accepted withdrawn")
	}
	if _, err := Normalize(Ask{Title: "x", Bucket: BucketNow, Allow: []Kind{KindWithdrawn}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Normalize allowed withdrawn: %v", err)
	}
	it := openItem(KindDone, KindWithdrawn)
	if _, err := CheckResponse(it, Response{Kind: KindWithdrawn, Text: "r"}, t0); err == nil {
		t.Fatal("CheckResponse accepted a withdrawn response")
	}
}

func TestAskerToken(t *testing.T) {
	a, b := AskerToken("cc1729fb-a901-4ea0-bbd3-ddd8fdb80843"), AskerToken("dd1729fb-a901-4ea0-bbd3-ddd8fdb80843")
	if !ValidAskerToken(a) || !ValidAskerToken(b) || a == b {
		t.Fatalf("tokens %q %q", a, b)
	}
	if strings.Contains(a, "cc1729fb") {
		t.Fatalf("token %q carries the session id", a)
	}
	if AskerToken("") != "" || AskerToken("  ") != "" {
		t.Fatal("an empty session id gave a token")
	}
	for _, bad := range []string{"", "abc", strings.Repeat("g", 64), strings.Repeat("A", 64), a + "0"} {
		if ValidAskerToken(bad) {
			t.Errorf("ValidAskerToken(%q) = true", bad)
		}
	}
	if _, err := Normalize(Ask{Title: "x", Bucket: BucketNow, Asker: "not-a-token"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Normalize took a malformed asker token: %v", err)
	}
}

func TestCheckWithdraw(t *testing.T) {
	mine, theirs := AskerToken("session-mine"), AskerToken("session-theirs")
	open := Item{Ask: Ask{ID: "ask-00000001", Allow: Kinds, Asker: mine}, State: StateOpen}
	snoozed := open
	snoozed.State = StateSnoozed
	legacy := Item{Ask: Ask{ID: "ask-00000002", Allow: Kinds}, State: StateOpen}
	answered := open
	answered.State = StateAnswered
	withdrawn := open
	withdrawn.State = StateWithdrawn
	cases := []struct {
		name      string
		it        Item
		req       WithdrawRequest
		wantErr   error
		fromOther bool
	}{
		{name: "own ask", it: open, req: WithdrawRequest{Reason: "done in PR 12", Token: mine}},
		{name: "own snoozed ask", it: snoozed, req: WithdrawRequest{Reason: "done", Token: mine}},
		{name: "other session", it: open, req: WithdrawRequest{Reason: "done", Token: theirs}, wantErr: ErrNotAsker},
		{name: "other session, from-other", it: open, req: WithdrawRequest{Reason: "done", Token: theirs, FromOther: true}, fromOther: true},
		{name: "no caller token", it: open, req: WithdrawRequest{Reason: "done"}, wantErr: ErrNotAsker},
		{name: "no caller token, from-other", it: open, req: WithdrawRequest{Reason: "done", FromOther: true}, fromOther: true},
		{name: "legacy ask", it: legacy, req: WithdrawRequest{Reason: "done", Token: mine}, wantErr: ErrNotAsker},
		{name: "legacy ask, from-other", it: legacy, req: WithdrawRequest{Reason: "done", Token: mine, FromOther: true}, fromOther: true},
		{name: "own ask, needless from-other", it: open, req: WithdrawRequest{Reason: "done", Token: mine, FromOther: true}},
		{name: "answered", it: answered, req: WithdrawRequest{Reason: "done", Token: mine}, wantErr: ErrClosed},
		{name: "withdrawn", it: withdrawn, req: WithdrawRequest{Reason: "done", Token: mine, FromOther: true}, wantErr: ErrClosed},
		{name: "empty reason", it: open, req: WithdrawRequest{Reason: "  ", Token: mine}, wantErr: ErrInvalid},
		{name: "two-line reason", it: open, req: WithdrawRequest{Reason: "a\nb", Token: mine}, wantErr: ErrInvalid},
		{name: "long reason", it: open, req: WithdrawRequest{Reason: strings.Repeat("x", MaxReason+1), Token: mine}, wantErr: ErrInvalid},
		{name: "malformed token", it: open, req: WithdrawRequest{Reason: "done", Token: "zz"}, wantErr: ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Ask = tc.it.Ask.ID
			r, err := CheckWithdraw(tc.it, tc.req)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.Kind != KindWithdrawn || r.Ask != tc.it.Ask.ID || r.Text != strings.TrimSpace(tc.req.Reason) || r.FromOther != tc.fromOther || r.Asker != tc.req.Token {
				t.Fatalf("response = %+v", r)
			}
		})
	}
}

// A refusal for an ask another session made points at checking the id;
// --from-other is offered as a fix only where ownership cannot be proven.
func TestCheckWithdrawRefusalWording(t *testing.T) {
	mine, theirs := AskerToken("session-mine"), AskerToken("session-theirs")
	owned := Item{Ask: Ask{ID: "ask-00000001", Allow: Kinds, Asker: theirs}, State: StateOpen}
	legacy := Item{Ask: Ask{ID: "ask-00000002", Allow: Kinds}, State: StateOpen}
	_, err := CheckWithdraw(owned, WithdrawRequest{Ask: owned.Ask.ID, Reason: "done", Token: mine})
	if err == nil || !strings.Contains(err.Error(), "check the id with forgectl desk asks ask-00000001") ||
		strings.Contains(err.Error(), "withdraw it anyway") || !strings.Contains(err.Error(), "deliberately cleaning up") {
		t.Fatalf("other-session refusal = %v", err)
	}
	for _, tc := range []struct {
		it  Item
		tok string
	}{{legacy, mine}, {owned, ""}} {
		_, err := CheckWithdraw(tc.it, WithdrawRequest{Ask: tc.it.Ask.ID, Reason: "done", Token: tc.tok})
		if err == nil || !strings.Contains(err.Error(), "pass --from-other to withdraw it anyway") {
			t.Fatalf("unprovable-ownership refusal = %v", err)
		}
	}
}

func TestFoldWithdrawn(t *testing.T) {
	a := Ask{ID: "ask-00000001", Title: "Approve", Bucket: BucketNow, Allow: Kinds}
	w := Response{ID: "resp-00000001", Ask: a.ID, At: t0, Kind: KindWithdrawn, Text: "finished"}
	late := Response{ID: "resp-00000002", Ask: a.ID, At: t0.Add(time.Minute), Kind: KindDone}
	items := Fold([]Record{{Ask: &a}, {Response: &w}, {Response: &late}}, t0)
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	it := items[0]
	if it.State != StateWithdrawn || it.Answer != nil || it.Withdrawal == nil || it.Withdrawal.Text != "finished" || len(it.Responses) != 1 {
		t.Fatalf("item = %+v", it)
	}
	if c := it.Closing(); c == nil || c.ID != w.ID {
		t.Fatalf("Closing() = %+v", c)
	}
	if _, err := CheckResponse(it, Response{Kind: KindDone}, t0); !errors.Is(err, ErrClosed) {
		t.Fatalf("respond to a withdrawn ask: %v", err)
	}
	// A withdrawal after an answer changes nothing.
	d := Response{ID: "resp-00000003", Ask: a.ID, At: t0, Kind: KindDone}
	items = Fold([]Record{{Ask: &a}, {Response: &d}, {Response: &w}}, t0)
	if items[0].State != StateAnswered || items[0].Withdrawal != nil {
		t.Fatalf("item = %+v", items[0])
	}
}

func TestGroupedListsWithdrawnAsClosed(t *testing.T) {
	a1 := Ask{ID: "ask-00000001", Title: "one", Bucket: BucketNow, Allow: Kinds}
	a2 := Ask{ID: "ask-00000002", Title: "two", Bucket: BucketNow, Allow: Kinds}
	a3 := Ask{ID: "ask-00000003", Title: "three", Bucket: BucketNow, Allow: Kinds}
	done := Response{ID: "resp-00000001", Ask: a1.ID, At: t0, Kind: KindDone}
	w := Response{ID: "resp-00000002", Ask: a2.ID, At: t0.Add(time.Hour), Kind: KindWithdrawn, Text: "r"}
	open, _, closed := Grouped(Fold([]Record{{Ask: &a1}, {Ask: &a2}, {Ask: &a3}, {Response: &done}, {Response: &w}}, t0))
	if len(open[BucketNow]) != 1 || open[BucketNow][0].Ask.ID != a3.ID {
		t.Fatalf("open = %+v", open)
	}
	if len(closed) != 2 || closed[0].Ask.ID != a2.ID || closed[1].Ask.ID != a1.ID {
		t.Fatalf("closed = %+v, want the withdrawal first (most recent)", closed)
	}
}

//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"errors"
	"testing"
)

func TestStoreWithdraw(t *testing.T) {
	n := &stubNotifier{}
	s, _ := newTestStore(t, n)
	mine, theirs := AskerToken("session-mine"), AskerToken("session-theirs")
	a, err := s.Add(Ask{Title: "Approve the deploy", Bucket: BucketNow, Notify: "t1k", Asker: mine})
	if err != nil {
		t.Fatal(err)
	}
	if a.Asker != mine {
		t.Fatalf("stored asker %q", a.Asker)
	}
	before := logSize(t, s)
	if _, _, err := s.Withdraw(WithdrawRequest{Ask: a.ID, Reason: "not mine", Token: theirs}); !errors.Is(err, ErrNotAsker) {
		t.Fatalf("another session's withdraw: %v", err)
	}
	if logSize(t, s) != before {
		t.Fatal("a refused withdraw wrote to the log")
	}
	it, r, err := s.Withdraw(WithdrawRequest{Ask: a.ID, Reason: "finished in PR 12", Token: mine})
	if err != nil {
		t.Fatal(err)
	}
	if it.State != StateWithdrawn || r.Kind != KindWithdrawn || r.Text != "finished in PR 12" || r.Origin != OriginAgent || !ValidID(r.ID) {
		t.Fatalf("item %+v response %+v", it, r)
	}
	if len(n.calls) != 0 || len(it.Notified) != 0 {
		t.Fatalf("a withdraw notified: %q", n.calls)
	}
	if _, _, _, err := s.Respond(t.Context(), Response{Ask: a.ID, Kind: KindDone, Via: "web"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("respond after withdraw: %v", err)
	}
	if _, _, err := s.Withdraw(WithdrawRequest{Ask: a.ID, Reason: "again", Token: mine}); !errors.Is(err, ErrClosed) {
		t.Fatalf("second withdraw: %v", err)
	}
	if _, _, err := s.Withdraw(WithdrawRequest{Ask: "ask-ffffffff", Reason: "x", Token: mine}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown ask: %v", err)
	}
}

func TestStoreWithdrawFromOtherIsRecorded(t *testing.T) {
	s, _ := newTestStore(t, nil)
	a, err := s.Add(Ask{Title: "legacy", Bucket: BucketSoon})
	if err != nil {
		t.Fatal(err)
	}
	it, r, err := s.Withdraw(WithdrawRequest{Ask: a.ID, Reason: "cleanup", Token: AskerToken("other"), FromOther: true})
	if err != nil {
		t.Fatal(err)
	}
	if !r.FromOther || it.Withdrawal == nil || !it.Withdrawal.FromOther {
		t.Fatalf("from-other not in the history: %+v", it)
	}
}

func TestStoreQuotasIgnoreWithdrawnAsks(t *testing.T) {
	s, _ := newTestStore(t, nil)
	tok := AskerToken("session-mine")
	var last Ask
	for range MaxOpenPerAsker {
		var err error
		if last, err = s.Add(Ask{Title: "x", Bucket: BucketSoon, From: "w", Asker: tok}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Add(Ask{Title: "x", Bucket: BucketSoon, From: "w", Asker: tok}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("over the cap: %v", err)
	}
	if _, _, err := s.Withdraw(WithdrawRequest{Ask: last.ID, Reason: "done", Token: tok}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(Ask{Title: "x", Bucket: BucketSoon, From: "w", Asker: tok}); err != nil {
		t.Fatalf("a withdrawn ask still counts against the cap: %v", err)
	}
}

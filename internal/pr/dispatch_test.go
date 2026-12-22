package pr

import (
	"context"
	"errors"
	"testing"
)

func TestVerifyDispatched_ExactIdentityAndName(t *testing.T) {
	refLive := Ref{Owner: "o", Repo: "r", Number: 1}
	refReplaced := Ref{Owner: "o", Repo: "r", Number: 2}
	refDuplicate := Ref{Owner: "o", Repo: "r", Number: 3}
	host := &countingHost{fakeHost: &fakeHost{}}
	live := host.put(mustWindowName(t, refLive), StateLive)
	host.put(mustWindowName(t, refReplaced), StateLive) // another review under its name
	duplicate := host.put(mustWindowName(t, refDuplicate), StateLive)
	waits := 0
	c := hostClient(t, host, WithDispatchWait(func(context.Context) error { waits++; return nil }))
	dispatches := []Dispatch{
		{Ref: refLive, WindowID: live.ID},
		{Ref: refReplaced, WindowID: testHcID(1, false)},
		{Ref: refDuplicate, WindowID: duplicate.ID},
		{Ref: refDuplicate, WindowID: duplicate.ID},
	}
	gone, err := c.VerifyDispatched(context.Background(), dispatches)
	if err != nil {
		t.Fatalf("VerifyDispatched: %v", err)
	}
	if waits != 1 {
		t.Errorf("waits = %d, want 1", waits)
	}
	if host.lists != 1 {
		t.Errorf("listings = %d, want 1", host.lists)
	}
	if len(gone) != 1 || gone[0].Ref != refReplaced {
		t.Fatalf("gone = %+v, want the replaced ref only", gone)
	}
}

// TestVerifyDispatched_PreservesDuplicateGoneMultiplicity is the gone-side
// mirror of the live duplicate above. Input order and duplicate multiplicity
// are contract for BOTH outcomes: the CLI renders one line per gone dispatch,
// so collapsing duplicates would silently under-report how many reviews died.
func TestVerifyDispatched_PreservesDuplicateGoneMultiplicity(t *testing.T) {
	refLive := Ref{Owner: "o", Repo: "r", Number: 1}
	refGone := Ref{Owner: "o", Repo: "r", Number: 2}
	host := &fakeHost{}
	live := host.put(mustWindowName(t, refLive), StateLive)
	c := hostClient(t, host)
	goneDispatch := Dispatch{Ref: refGone, WindowID: testHcID(2, false)}
	gone, err := c.VerifyDispatched(context.Background(), []Dispatch{
		goneDispatch,
		{Ref: refLive, WindowID: live.ID},
		goneDispatch,
	})
	if err != nil {
		t.Fatalf("VerifyDispatched: %v", err)
	}
	if len(gone) != 2 || gone[0] != goneDispatch || gone[1] != goneDispatch {
		t.Fatalf("gone = %+v, want the gone dispatch twice in input order", gone)
	}
}

func TestVerifyDispatched_EmptyDoesNotWaitOrList(t *testing.T) {
	host := &countingHost{fakeHost: &fakeHost{}}
	waits := 0
	c := hostClient(t, host, WithDispatchWait(func(context.Context) error { waits++; return nil }))
	gone, err := c.VerifyDispatched(context.Background(), nil)
	if err != nil || gone != nil {
		t.Fatalf("VerifyDispatched(nil) = (%v,%v), want nil,nil", gone, err)
	}
	if waits != 0 || host.lists != 0 {
		t.Fatalf("waits=%d listings=%d, want zero", waits, host.lists)
	}
}

func TestVerifyDispatched_WaitAndListErrorsAreUnknown(t *testing.T) {
	waitErr := errors.New("wait canceled")
	dispatches := []Dispatch{{Ref: Ref{Owner: "o", Repo: "r", Number: 1}, WindowID: testHcID(1, false)}}
	c := hostClient(t, &fakeHost{}, WithDispatchWait(func(context.Context) error { return waitErr }))
	gone, err := c.VerifyDispatched(context.Background(), dispatches)
	if gone != nil || !errors.Is(err, waitErr) {
		t.Fatalf("wait result = (%v,%v), want nil wrapping sentinel", gone, err)
	}

	listErr := errors.New("list failed")
	c = hostClient(t, &fakeHost{listErr: listErr})
	gone, err = c.VerifyDispatched(context.Background(), dispatches)
	if gone != nil || !errors.Is(err, listErr) {
		t.Fatalf("list result = (%v,%v), want nil wrapping sentinel", gone, err)
	}
}

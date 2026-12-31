package pr

// Test plan for admission.go
//
// LiveReviews (Classification: fail-safe count of running reviews)
//   [x] Happy: 2 "pr-*" reviews + 1 unrelated row → counts only the prefixed
//   [x] Unhappy: the host's listing errors → (0, false) — the caller MUST treat
//       this as unreadable, never as a genuine zero
//   [x] Happy: no reviews at all → genuine zero, ok=true
//
// WindowLive / WindowsLive (Classification: fail-SOFT liveness read)
//   [x] Happy: a review that started reads live; when its terminal goes it
//       flips to (false, true) — forgectl#242
//   [x] Unhappy: the listing errors → (_, false), NOT (false, true). The caller
//       renders "?" from this; collapsing it to "gone" would flag every healthy
//       review as dead whenever the host hiccups
//   [x] Happy: WindowsLive over a mixed set answers each record correctly from
//       exactly ONE listing
//   [x] Unhappy: WindowsLive on an error returns unknown, never "all gone"
//
// Admit (Classification: concurrency gate, fail-closed, single resolution)
//   [x] Happy: no reviews yet → genuine zero, full cap free, resolved max and
//       live both reported
//   [x] Boundary: live count already at/above max → 0 free, still ok
//   [x] Boundary: a non-positive cfgMax resolves to DefaultMaxConcurrentReviews
//       (Admit is the ONLY place that resolves cfgMax — callers pass the raw
//       config value through)

import (
	"context"
	"errors"
	"testing"
)

func TestLiveReviews_CountsPrefixedReviews(t *testing.T) {
	host := &fakeHost{}
	host.put("pr-a-b-1", StateLive)
	host.put("pr-c-d-2", StateLive)
	host.put("shell", StateLive)
	n, ok := hostClient(t, host).LiveReviews(context.Background())
	if !ok || n != 2 {
		t.Fatalf("LiveReviews() = (%d, %v), want (2, true)", n, ok)
	}
}

func TestLiveReviews_ListErrorFailsClosed(t *testing.T) {
	host := &fakeHost{listErr: errors.New("boom")}
	n, ok := hostClient(t, host).LiveReviews(context.Background())
	if ok || n != 0 {
		t.Fatalf("LiveReviews() = (%d, %v), want (0, false) — a broken host must not read as a trusted zero", n, ok)
	}
}

func TestLiveReviews_NoReviews_GenuineZero(t *testing.T) {
	n, ok := hostClient(t, &fakeHost{}).LiveReviews(context.Background())
	if !ok || n != 0 {
		t.Fatalf("LiveReviews() = (%d, %v), want (0, true)", n, ok)
	}
}

// TestClient_WithoutAHostRefusesRatherThanCountingZero: a client nobody gave a
// host cannot see any review, so it grants no slot and starts nothing.
func TestClient_WithoutAHostRefusesRatherThanCountingZero(t *testing.T) {
	c := New(nil, WithSessionsDir(t.TempDir()))
	if n, ok := c.LiveReviews(context.Background()); ok || n != 0 {
		t.Errorf("LiveReviews() = (%d, %v), want (0, false)", n, ok)
	}
	if err := c.CheckDispatchCapability(context.Background()); !errors.Is(err, errNoReviewHost) {
		t.Errorf("CheckDispatchCapability = %v, want errNoReviewHost", err)
	}
}

// TestWindowLive_StartedThenGone starts a review, then drops its terminal the
// way a rejected model would, and asserts WindowLive flips from live to gone
// WITHOUT ever reporting unreadable: a dead review is distinguishable from a
// healthy one, and both are distinguishable from a broken host.
func TestWindowLive_StartedThenGone(t *testing.T) {
	host := &fakeHost{}
	c := hostClient(t, host)
	ctx := context.Background()
	ref := Ref{Owner: "o", Repo: "r", Number: 1}

	host.put(mustWindowName(t, ref), StateLive)
	if live, ok := c.WindowLive(ctx, ref); !ok || !live {
		t.Fatalf("WindowLive() right after the start = (%v, %v), want (true, true)", live, ok)
	}
	host.rows = nil
	if live, ok := c.WindowLive(ctx, ref); !ok || live {
		t.Fatalf("WindowLive() after the review died = (%v, %v), want (false, true) — a vanished "+
			"review is a readable fact, not an unreadable host", live, ok)
	}
}

func TestWindowLive_ListError_ReportsUnreadable(t *testing.T) {
	host := &fakeHost{listErr: errors.New("boom")}
	live, ok := hostClient(t, host).WindowLive(context.Background(), Ref{Owner: "o", Repo: "r", Number: 1})
	if ok || live {
		t.Fatalf("WindowLive() = (%v, %v), want (false, false) — an unreadable host must not "+
			"masquerade as a vanished review", live, ok)
	}
}

// hcRecord is a record of ref whose review runs on herdr-core as id.
func hcRecord(ref Ref, id string) SessionSummary {
	return SessionSummary{ref: ref, path: ref.String(), phase: PhaseActive, windowID: id, terminalHost: terminalHostHc}
}

// countingHost counts List calls.
type countingHost struct {
	*fakeHost
	lists int
}

func (h *countingHost) List(ctx context.Context, known []ReviewKey) ([]HostedReview, error) {
	h.lists++
	return h.fakeHost.List(ctx, known)
}

// TestWindowsLive_MixedSet_OneListing pins both halves of the batch contract:
// the right answer per record, from a SINGLE listing. `pr list` calls this once
// for every breadcrumb on disk, so a per-record probe would fork a process per
// session.
func TestWindowsLive_MixedSet_OneListing(t *testing.T) {
	liveRef := Ref{Owner: "o", Repo: "r", Number: 1}
	goneRef := Ref{Owner: "o", Repo: "r", Number: 2}
	reusedRef := Ref{Owner: "o", Repo: "r", Number: 3} // its name is held by another review

	host := &countingHost{fakeHost: &fakeHost{}}
	live := host.put(mustWindowName(t, liveRef), StateLive)
	host.put("shell", StateLive)
	host.put(mustWindowName(t, reusedRef), StateLive)
	c := hostClient(t, host)

	got := c.WindowsLive(context.Background(), []SessionSummary{
		hcRecord(liveRef, live.ID), hcRecord(goneRef, testHcID(1, false)), hcRecord(reusedRef, testHcID(2, false)),
	})
	want := map[Ref]ReviewState{liveRef: StateLive, goneRef: StateGone, reusedRef: StateGone}
	for ref, state := range want {
		if got[ref.String()] != state {
			t.Errorf("WindowsLive()[%s] = %v, want %v", ref, got[ref.String()], state)
		}
	}
	if len(got) != len(want) {
		t.Errorf("WindowsLive() returned %d entries, want %d", len(got), len(want))
	}
	if host.lists != 1 {
		t.Errorf("the host was listed %d times for 3 records, want exactly 1", host.lists)
	}
}

func TestWindowsLive_ListError_Unknown(t *testing.T) {
	host := &fakeHost{listErr: errors.New("boom")}
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	got := hostClient(t, host).WindowsLive(context.Background(), []SessionSummary{hcRecord(ref, testHcID(1, false))})
	if got[ref.String()] != StateUnknown || len(got) != 1 {
		t.Errorf("WindowsLive() = %v on a listing error, want unknown — anything else would read as gone", got)
	}
}

func TestAdmit_NoReviewsYet_FullCapFree(t *testing.T) {
	limit, live, free, ok := hostClient(t, &fakeHost{}).Admit(context.Background(), 4)
	if !ok || limit != 4 || live != 0 || free != 4 {
		t.Fatalf("Admit(ctx, 4) = (max=%d, live=%d, free=%d, ok=%v), want (4, 0, 4, true)", limit, live, free, ok)
	}
}

func TestAdmit_LiveAtOrAboveMax(t *testing.T) {
	host := &fakeHost{}
	host.put("pr-a-b-1", StateLive)
	host.put("pr-c-d-2", StateLive)
	limit, live, free, ok := hostClient(t, host).Admit(context.Background(), 2)
	if !ok || limit != 2 || live != 2 || free != 0 {
		t.Fatalf("Admit(ctx, 2) = (max=%d, live=%d, free=%d, ok=%v), want (2, 2, 0, true)", limit, live, free, ok)
	}
}

func TestAdmit_NonPositiveCfgMaxDefaults(t *testing.T) {
	c := hostClient(t, &fakeHost{})
	for _, cfgMax := range []int{0, -1, -100} {
		limit, live, free, ok := c.Admit(context.Background(), cfgMax)
		if !ok || limit != DefaultMaxConcurrentReviews || live != 0 || free != DefaultMaxConcurrentReviews {
			t.Errorf("Admit(ctx, %d) = (max=%d, live=%d, free=%d, ok=%v), want (%d, 0, %d, true)",
				cfgMax, limit, live, free, ok, DefaultMaxConcurrentReviews, DefaultMaxConcurrentReviews)
		}
	}
}

func TestAdmit_ListError_FailsClosed(t *testing.T) {
	host := &fakeHost{listErr: errors.New("boom")}
	limit, live, free, ok := hostClient(t, host).Admit(context.Background(), 4)
	if ok || live != 0 || free != 0 || limit != 4 {
		t.Fatalf("Admit(ctx, 4) = (max=%d, live=%d, free=%d, ok=%v), want (4, 0, 0, false)", limit, live, free, ok)
	}
}

package pr

// Test plan for manage.go
//
// Attach (Classification: host dispatch + failure-path hinting)
//   [x] Happy: the review the breadcrumb names is focused
//   [x] A missing review is worded as gone, points at teardown, and unwraps to
//       ErrReviewGone
//   [x] A hung or unreadable host is bounded and never worded as missing
//   [x] A same-named review the record does not name is not focused
// Open (Classification: host dispatch)
//   [x] A shell opens under its own name with the workspace as its directory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
)

func TestAttach_Success(t *testing.T) {
	ref := Ref{Owner: "o", Repo: "r", Number: 7}
	fake := &exec.FakeRunner{}
	c := testClient(t, fake)
	path, _ := seedSession(t, c, ref, time.Now().UTC())
	row := runReview(t, c, path)

	if err := c.Attach(context.Background(), path); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	call, ok := findCallVerb(fake.Calls, hostProgram, "focus")
	if !ok || !equalArgs(call.Args, []string{"focus", row.Label}) {
		t.Errorf("focus call = %v (%v), want the review's own terminal %s", call.Args, ok, row.Label)
	}
}

// TestAttach_AnotherReviewOfThatNameIsNotSelected: a newer review of the same
// PR shares the name, and must not answer for the recorded one.
func TestAttach_AnotherReviewOfThatNameIsNotSelected(t *testing.T) {
	ref := Ref{Owner: "o", Repo: "r", Number: 7}
	fake := &exec.FakeRunner{}
	c := testClient(t, fake)
	path, _ := seedSession(t, c, ref, time.Now().UTC())
	hostOf(c).put(mustWindowName(t, ref), StateLive)

	if err := c.Attach(context.Background(), path); err == nil {
		t.Fatal("Attach selected a review its record does not name")
	}
	if n := callsTo(fake.Calls, "focus"); n != 0 {
		t.Errorf("focus ran %d time(s) on another review", n)
	}
}

func TestAttach_MissingReview_Hints(t *testing.T) {
	c := testClient(t, &exec.FakeRunner{})
	path, _ := seedSession(t, c, Ref{Owner: "o", Repo: "r", Number: 7}, time.Now().UTC())

	err := c.Attach(context.Background(), path)
	if !errors.Is(err, ErrReviewGone) {
		t.Fatalf("error = %v, want it to wrap ErrReviewGone", err)
	}
	if !strings.Contains(err.Error(), "forgectl pr teardown") {
		t.Errorf("error = %q, want it to point at teardown", err)
	}
}

// TestAttach_HungHostIsBounded is forgectl#712 item 2: Attach is outside the
// lifecycle lock, but a wedged host must still not leave `pr attach` waiting
// until Ctrl-C. The lookup is bounded and says the host did not answer.
func TestAttach_HungHostIsBounded(t *testing.T) {
	shrinkLockedHostBudget(t, 100*time.Millisecond)
	h := &hangingRunner{FakeRunner: &exec.FakeRunner{}, blockVerb: "find"}
	c := hangingClient(t, h)
	path, _ := seedSession(t, c, Ref{Owner: "o", Repo: "r", Number: 7}, time.Now().UTC())
	runReview(t, c, path)

	var err error
	runBounded(t, "Attach", func() { err = c.Attach(context.Background(), path) })
	if err == nil || !strings.Contains(err.Error(), "herdr-core did not answer") || errors.Is(err, ErrReviewGone) {
		t.Fatalf("Attach err = %v, want the did-not-answer refusal, not a missing review", err)
	}
	if n := callsTo(h.Calls, "focus"); n != 0 {
		t.Error("nothing may be selected when the lookup timed out")
	}
}

// TestAttach_UnreadableHostIsNotAMissingReview: a host that cannot answer must
// not be worded as a missing review, since the review may well be there.
func TestAttach_UnreadableHostIsNotAMissingReview(t *testing.T) {
	c := testClient(t, &exec.FakeRunner{})
	hostOf(c).findErr = errors.New("permission denied")
	path, _ := seedSession(t, c, Ref{Owner: "o", Repo: "r", Number: 7}, time.Now().UTC())

	err := c.Attach(context.Background(), path)
	if err == nil || !strings.Contains(err.Error(), "could not say whether it exists") || strings.Contains(err.Error(), "pr teardown") {
		t.Fatalf("Attach err = %v, want the unreadable wording with no teardown hint", err)
	}
}

// TestAttach_AmbiguousReviewSaysWhatToDo: attach refuses a review name more
// than one terminal carries, and says which step settles it.
func TestAttach_AmbiguousReviewSaysWhatToDo(t *testing.T) {
	fake := &exec.FakeRunner{}
	c := testClient(t, fake)
	hostOf(c).findErr = ErrReviewAmbiguous
	path, _ := seedSession(t, c, Ref{Owner: "o", Repo: "r", Number: 33}, time.Now().UTC())

	err := c.Attach(context.Background(), path)
	if !errors.Is(err, ErrReviewAmbiguous) || !strings.Contains(err.Error(), "more than one terminal carries this review's name") ||
		!strings.Contains(err.Error(), "forgectl pr repair") {
		t.Fatalf("Attach err = %v, want the duplicate-name refusal pointing at pr repair", err)
	}
	if n := callsTo(fake.Calls, "focus"); n != 0 {
		t.Error("attach selected a review it could not tell apart from its twin")
	}
}

func TestOpen_TargetPins(t *testing.T) {
	ref := Ref{Owner: "o", Repo: "r", Number: 7}
	fake := &exec.FakeRunner{}
	c := testClient(t, fake)
	path, ws := seedSession(t, c, ref, time.Now().UTC())

	if err := c.Open(context.Background(), path); err != nil {
		t.Fatalf("Open: %v", err)
	}
	// The name is the shell ROLE's own, not the review name plus a suffix.
	shell, err := shellWindowName(ref)
	if err != nil {
		t.Fatalf("shellWindowName: %v", err)
	}
	call, _ := findCallVerb(fake.Calls, hostProgram, "shell")
	if want := []string{"shell", "--name", shell, "--cwd", ws}; !equalArgs(call.Args, want) {
		t.Errorf("host args = %v, want %v", call.Args, want)
	}
}

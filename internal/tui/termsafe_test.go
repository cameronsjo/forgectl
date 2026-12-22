package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/termsafe/termsafetest"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// TestViewOfBenignFixtureIsAlreadyInert is the control every assertion in this
// file rests on: with ordinary names, the drawn screen must already carry no
// escape sequence at all.
//
// Lip Gloss emits none under `go test` because stdout is not a terminal and its
// renderer degrades to plain text. That is a property of the harness, so it is
// asserted rather than assumed.
func TestViewOfBenignFixtureIsAlreadyInert(t *testing.T) {
	view := frameModel(80, 24).View().Content
	termsafetest.AssertInert(t, "benign hub screen", view)
	if !strings.Contains(view, "projects") {
		t.Fatalf("the hub drew no rows; the control proves nothing:\n%s", view)
	}
}

// TestHubHeaderDrawsNothingUnsafe: a branch is named by whoever pushed it, and
// the hub redraws its header on every keystroke.
func TestHubHeaderDrawsNothingUnsafe(t *testing.T) {
	m := frameModel(80, 24)
	m.header = HubHeader{Project: termsafetest.Hostile("work"), Branch: termsafetest.Hostile("topic")}
	view := m.View().Content
	termsafetest.AssertInert(t, "hub header", view)
	if !strings.Contains(view, "work") {
		t.Fatalf("the project is missing from the view; the check proves nothing:\n%s", view)
	}
}

// TestErrorStatusDrawsNothingUnsafe pins errStatus. An *exec.CommandError
// concatenates a program's raw stderr, which can echo any name it was given.
func TestErrorStatusDrawsNothingUnsafe(t *testing.T) {
	got := errStatus("gh: ", errors.New(termsafetest.Hostile("boom")), theme.Default().Styles())
	termsafetest.AssertInert(t, "error status", got)
	if !strings.Contains(got, "boom") {
		t.Errorf("error status lost its legible text: %q", got)
	}
}

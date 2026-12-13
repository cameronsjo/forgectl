// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/progstatus"
)

// The dashboard's row carries its own sibling id (deskStatusID), so a
// forgectl command run from a TTY item, which clears id=forgectl, leaves it.
const (
	oscBlockedPermission = "\x1b]7501;state=blocked:id=forgectl-desk:app=forgectl:kind=permission:msg="
	oscClear             = "\x1b]7501;state=clear:id=forgectl-desk:app=forgectl\x1b\\"
)

// oscMsg is the base64 msg a report of n waiting items carries.
func oscMsg(n string) string { return base64.StdEncoding.EncodeToString([]byte(n + " waiting")) }

func TestWaitingRow_ReportsCountThenClears(t *testing.T) {
	stubLayout(t, map[string]string{}) // not in a herdr session
	rig := newSignalRig(t, config.DeskConfig{})
	var buf bytes.Buffer
	row := newDeskSignal(rig.deps).statusRow(progstatus.ForWriter(&buf, false), "")
	if row == nil {
		t.Fatal("no hook outside herdr")
	}

	row.Waiting(0)
	if buf.Len() != 0 {
		t.Fatalf("an empty queue at start wrote %q, want nothing", buf.String())
	}
	row.Waiting(3)
	if want := oscBlockedPermission + oscMsg("3") + "\x1b\\"; buf.String() != want {
		t.Errorf("3 waiting wrote %q, want %q", buf.String(), want)
	}
	buf.Reset()
	row.Waiting(1)
	if want := oscBlockedPermission + oscMsg("1") + "\x1b\\"; buf.String() != want {
		t.Errorf("1 waiting wrote %q, want %q", buf.String(), want)
	}
	buf.Reset()
	row.Waiting(0)
	if buf.String() != oscClear {
		t.Errorf("0 waiting wrote %q, want %q", buf.String(), oscClear)
	}
	buf.Reset()
	row.exit(false) // already clear: nothing to remove
	if buf.Len() != 0 {
		t.Errorf("release after a clear wrote %q", buf.String())
	}
}

// A dashboard that exits with items waiting must take its row with it.
func TestWaitingRow_ReleaseClearsARaisedRow(t *testing.T) {
	stubLayout(t, map[string]string{})
	rig := newSignalRig(t, config.DeskConfig{})
	var buf bytes.Buffer
	row := newDeskSignal(rig.deps).statusRow(progstatus.ForWriter(&buf, false), "")
	row.Waiting(2)
	buf.Reset()
	row.exit(false)
	if buf.String() != oscClear {
		t.Errorf("release wrote %q, want %q", buf.String(), oscClear)
	}
	buf.Reset()
	row.exit(false) // twice is harmless
	if buf.Len() != 0 {
		t.Errorf("a second release wrote %q", buf.String())
	}
}

func TestWaitingRow_HerdrSessionReportsNothingNew(t *testing.T) {
	inHerdr(t, "")
	rig := newSignalRig(t, config.DeskConfig{})
	var buf bytes.Buffer
	row := newDeskSignal(rig.deps).statusRow(progstatus.ForWriter(&buf, false), "")
	if row != nil {
		row.Waiting(3)
	}
	row.exit(false)
	if buf.Len() != 0 {
		t.Errorf("inside a herdr session wrote %q, want nothing (herdr's own path signals)", buf.String())
	}
}

// In a herdr session where the herdr signal cannot go out (no herdr CLI on
// PATH, or notify_herdr = false), the row is the only signal left, so it
// reports: it defers to the herdr path only when that path is live.
func TestWaitingRow_HerdrSessionWithTheHerdrSignalOffReports(t *testing.T) {
	off := false
	for name, setup := range map[string]func(t *testing.T) config.DeskConfig{
		"no herdr CLI": func(t *testing.T) config.DeskConfig {
			prev := deskHerdrPath
			deskHerdrPath = func() (string, error) { return "", errors.New("not found") }
			t.Cleanup(func() { deskHerdrPath = prev })
			return config.DeskConfig{}
		},
		"notify_herdr off": func(*testing.T) config.DeskConfig { return config.DeskConfig{NotifyHerdr: &off} },
	} {
		t.Run(name, func(t *testing.T) {
			inHerdr(t, "")
			rig := newSignalRig(t, setup(t))
			var buf bytes.Buffer
			row := newDeskSignal(rig.deps).statusRow(progstatus.ForWriter(&buf, false), "")
			if row == nil {
				t.Fatal("no hook while the herdr signal is off: nothing would report")
			}
			row.Waiting(2)
			if want := oscBlockedPermission + oscMsg("2") + "\x1b\\"; buf.String() != want {
				t.Errorf("2 waiting wrote %q, want %q", buf.String(), want)
			}
			buf.Reset()
			row.exit(false)
			if buf.String() != oscClear {
				t.Errorf("release wrote %q, want %q", buf.String(), oscClear)
			}
		})
	}
}

func TestWaitingRow_OptOutAndNoTerminalReportNothing(t *testing.T) {
	stubLayout(t, map[string]string{})
	rig := newSignalRig(t, config.DeskConfig{})
	// A nil file is the disabled Reporter New returns when a gate (no stderr
	// terminal, TERM=dumb, FORGECTL_NO_PROGRAM_STATUS, a worker pane) closes;
	// the gates themselves are tested in internal/progstatus.
	r := progstatus.New(nil, func(k string) string {
		if k == progstatus.EnvOptOut {
			return "1"
		}
		return ""
	})
	row := newDeskSignal(rig.deps).statusRow(r, "")
	if row != nil {
		t.Error("a disabled reporter got a hook")
	}
	row.exit(false)
}

// oscReport is one id'd report of the dashboard's row with a base64 msg.
func oscReport(state, extra, msg string) string {
	return "\x1b]7501;state=" + state + ":id=forgectl-desk:app=forgectl" + extra +
		":msg=" + base64.StdEncoding.EncodeToString([]byte(msg)) + "\x1b\\"
}

// A TTY item that exits non-zero is reported as the item's outcome: its
// name, its exit code and its log, on a blocked row with no kind. Never
// state=error, which a host renders as forgectl itself having stopped and
// offers to restart, while the dashboard runs on (CAM-2783).
func TestDeskRow_FailedItemReportsTheItemNotTheDesk(t *testing.T) {
	stubLayout(t, map[string]string{})
	rig := newSignalRig(t, config.DeskConfig{})
	var buf bytes.Buffer
	row := newDeskSignal(rig.deps).statusRow(progstatus.ForWriter(&buf, false), "/home/op")
	if row == nil {
		t.Fatal("no row outside herdr")
	}

	row.ItemStarted("232-eval")
	if want := oscReport("working", "", "232-eval running"); buf.String() != want {
		t.Errorf("item start wrote %q, want %q", buf.String(), want)
	}
	buf.Reset()
	row.ItemEnded("232-eval", 1, "/home/op/.desk/done/232-eval.log")
	got := buf.String()
	failure := "232-eval: exit 1 · log ~/.desk/done/232-eval.log"
	if want := oscReport("blocked", "", failure); got != want {
		t.Errorf("failed item wrote %q, want %q", got, want)
	}
	if strings.Contains(got, "state=error") {
		t.Errorf("a failed item sent state=error: %q", got)
	}
	buf.Reset()
	row.Waiting(0) // the rescan after the item: the failure stays
	if want := oscReport("blocked", "", failure); buf.String() != want {
		t.Errorf("rescan after the failure wrote %q, want %q", buf.String(), want)
	}
	buf.Reset()
	row.Waiting(2) // the next items wait: the count leads, the failure stays
	if want := oscReport("blocked", ":kind=permission", "2 waiting · "+failure); buf.String() != want {
		t.Errorf("2 waiting after the failure wrote %q, want %q", buf.String(), want)
	}
	buf.Reset()
	row.ItemStarted("233-next") // the next item: the failure is over
	row.ItemEnded("233-next", 0, "/home/op/.desk/done/233-next.log")
	if want := oscReport("working", "", "233-next running") + oscReport("blocked", ":kind=permission", "2 waiting"); buf.String() != want {
		t.Errorf("next item wrote %q, want %q", buf.String(), want)
	}
	for _, s := range []string{"state=error", "stopped unexpectedly"} {
		if strings.Contains(buf.String(), s) {
			t.Errorf("item reports carry %q: %q", s, buf.String())
		}
	}
}

// A TTY item that ends with nothing waiting re-asserts the dashboard's record
// with a clear, even when the dashboard had raised nothing: a program the item
// ran may have left its own report in the terminal's one root record.
func TestDeskRow_ItemEndClearsWhatTheItemLeft(t *testing.T) {
	stubLayout(t, map[string]string{})
	rig := newSignalRig(t, config.DeskConfig{})
	var buf bytes.Buffer
	row := newDeskSignal(rig.deps).statusRow(progstatus.ForWriter(&buf, false), "")
	row.Waiting(0)
	row.ItemEnded("01-ok", 0, "/d/done/01-ok.log")
	if buf.String() != oscClear {
		t.Errorf("a clean item end wrote %q, want %q", buf.String(), oscClear)
	}
}

// The dashboard's own death keeps its report: a crash, whether the TUI
// recovered the panic or it is still unwinding, is state=error "desk stopped
// unexpectedly", after an item failure too. A normal return clears the row.
func TestDeskRow_DashboardCrashReportsStoppedUnexpectedly(t *testing.T) {
	stubLayout(t, map[string]string{})
	rig := newSignalRig(t, config.DeskConfig{})
	died := "\x1b]7501;state=error:id=forgectl-desk:app=forgectl:msg=" +
		base64.StdEncoding.EncodeToString([]byte("desk stopped unexpectedly")) + "\x1b\\"

	for name, tc := range map[string]struct {
		run  func() error
		want string
	}{
		"recovered panic": {func() error { return fmt.Errorf("desk: %w", tea.ErrProgramPanic) }, died},
		"unwinding panic": {func() error { panic("boom") }, died},
		"quit":            {func() error { return nil }, oscClear},
		"interrupted":     {func() error { return tea.ErrInterrupted }, oscClear},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			row := newDeskSignal(rig.deps).statusRow(progstatus.ForWriter(&buf, false), "")
			row.ItemEnded("232-eval", 1, "/d/done/232-eval.log") // a failed item first
			buf.Reset()
			func() {
				defer func() { _ = recover() }()
				_ = runDeskWithRow(row, tc.run)
			}()
			if buf.String() != tc.want {
				t.Errorf("exit wrote %q, want %q", buf.String(), tc.want)
			}
		})
	}
}

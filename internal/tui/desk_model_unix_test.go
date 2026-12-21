//go:build unix

package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/herdr"
	"github.com/cameronsjo/forgectl/internal/runview"
	"github.com/cameronsjo/forgectl/internal/termsafe/termsafetest"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// fakeLaunch is a real desk whose Launch only records the claimed name: a
// claimed item stays in running/ and no supervisor process is started.
type fakeLaunch struct {
	*desk.Desk
	launched []string
}

func (f *fakeLaunch) Launch(c *desk.Claimed) (int, error) {
	f.launched = append(f.launched, c.Name)
	return 0, nil
}

type notice struct{ title, body string }

// deskHarness is a model over a fresh desk, driven by hand: commands run
// synchronously and their messages are fed straight back.
type deskHarness struct {
	t       *testing.T
	d       *desk.Desk
	backend *fakeLaunch
	m       deskModel
	clock   *fakeClock
	bells   int
	notes   []notice
}

func newDeskHarness(t *testing.T) *deskHarness {
	t.Helper()
	d, err := desk.Open(filepath.Join(t.TempDir(), "desk"))
	if err != nil {
		t.Fatalf("desk.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	h := &deskHarness{t: t, d: d, backend: &fakeLaunch{Desk: d}, clock: &fakeClock{t: deskNow}}
	m := newDeskModel(context.Background(), h.backend, DeskOptions{
		Version: "test", Host: "host-a", Home: "/nonexistent", Theme: theme.Default(),
		Notify: func(_ context.Context, title, body string) error {
			h.notes = append(h.notes, notice{title, body})
			return nil
		},
	})
	m.now = h.clock.now
	m.width, m.height = 100, 40
	h.m = m
	h.scan()
	return h
}

// drive runs cmd and everything it leads to, except tea.Exec (which needs a
// real program) and timers (never started here).
func (h *deskHarness) drive(cmd tea.Cmd) {
	h.t.Helper()
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := c().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.RawMsg:
			if msg.Msg == "\a" {
				h.bells++
			}
		default:
			out, next := h.m.Update(msg)
			h.m = out.(deskModel)
			queue = append(queue, next)
		}
	}
}

func (h *deskHarness) scan() { h.t.Helper(); h.m.scanning = false; h.drive(h.m.scanCmd()) }

func (h *deskHarness) press(keys ...string) {
	h.t.Helper()
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "up":
			msg = tea.KeyPressMsg{Code: tea.KeyUp}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "space":
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		default:
			msg = key(k)
		}
		out, cmd := h.m.Update(msg)
		h.m = out.(deskModel)
		h.drive(cmd)
	}
}

// drop hand-drops a pending item, the way Claude queues one.
func (h *deskHarness) drop(file, body string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.d.Path(), desk.DirPending, file), []byte(body), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *deskHarness) where(name string) string {
	h.t.Helper()
	for _, sub := range []string{desk.DirPending, desk.DirRunning, desk.DirSkipped, desk.DirDone} {
		for _, ext := range []string{".sh", ".manifest"} {
			if _, err := os.Lstat(filepath.Join(h.d.Path(), sub, name+ext)); err == nil {
				return sub
			}
		}
	}
	return "nowhere"
}

func (h *deskHarness) selectItem(name string) {
	h.t.Helper()
	for i, r := range h.m.rows {
		if r.item.Name == name {
			h.m.cursor = i
			return
		}
	}
	h.t.Fatalf("%s is not in the queue", name)
}

func plainScript(what string) string {
	return "#!/bin/bash\n# WHAT: " + what + "\n# WHY: a test\necho " + what + "\n"
}

func ttyScript(what string) string {
	return "#!/bin/bash\n# WHAT: " + what + "\n# WHY: a test\n# TTY: yes\necho " + what + "\n"
}

func TestDesk_YRunsTheSelectedItemDetached(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-alpha"}) {
		t.Fatalf("launched %v, want [01-alpha]", h.backend.launched)
	}
	if got := h.where("01-alpha"); got != desk.DirRunning {
		t.Errorf("01-alpha is in %s, want running (claimed)", got)
	}
	if !strings.Contains(ansi.Strip(h.m.footer()), "started 01 alpha") {
		t.Errorf("footer = %q", ansi.Strip(h.m.footer()))
	}
}

// A held y that the terminal reports as a repeat runs nothing more from
// the queue (#1570).
func TestDesk_RepeatedYRunsNothing(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	out, cmd := h.m.Update(tea.KeyPressMsg{Code: 'y', Text: "y", IsRepeat: true})
	h.m = out.(deskModel)
	h.drive(cmd)
	if len(h.backend.launched) != 0 {
		t.Fatalf("a repeated y launched %v", h.backend.launched)
	}
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-alpha"}) {
		t.Fatalf("a fresh y launched %v, want [01-alpha]", h.backend.launched)
	}
}

// At the a prompt a repeated y neither answers nor cancels; a fresh y does.
func TestDesk_RepeatedYDoesNotAnswerAPrompt(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("a")
	if h.m.confirm != confirmAll {
		t.Fatalf("a opened no prompt: confirm %v", h.m.confirm)
	}
	out, cmd := h.m.Update(tea.KeyPressMsg{Code: 'y', Text: "y", IsRepeat: true})
	h.m = out.(deskModel)
	h.drive(cmd)
	if h.m.confirm != confirmAll || len(h.backend.launched) != 0 {
		t.Fatalf("a repeated y: confirm %v launched %v", h.m.confirm, h.backend.launched)
	}
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-alpha"}) {
		t.Fatalf("a fresh y at the prompt launched %v, want [01-alpha]", h.backend.launched)
	}
}

// The dashboard asks the terminal to report key repeats; without that the
// repeat guard never fires (#1570).
func TestDesk_ViewAsksForKeyRepeats(t *testing.T) {
	h := newDeskHarness(t)
	if !h.m.View().KeyboardEnhancements.ReportEventTypes {
		t.Fatal("View does not ask for key event types, so no repeat is ever reported")
	}
}

// a, which runs several items at once, asks first and lists each with its
// full sha256; at a narrow width each hash wraps but stays whole.
func TestDesk_AConfirmsWithFullHashes(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	var shas []string
	for _, r := range h.m.rows {
		if !desk.ValidSHA256(r.item.Meta.SHA256) {
			t.Fatalf("no hash on %s: %q", r.item.Name, r.item.Meta.SHA256)
		}
		shas = append(shas, r.item.Meta.SHA256)
	}
	for _, width := range []int{120, 50} {
		h.m.width = width
		h.press("a")
		prompt := ansi.Strip(h.m.footer())
		flat := strings.NewReplacer(" ", "", "\n", "").Replace(prompt)
		for _, sha := range shas {
			if !strings.Contains(flat, sha) {
				t.Errorf("width %d: the a prompt lacks the full hash %s: %q", width, sha, prompt)
			}
		}
		h.press("n")
	}
	if len(h.backend.launched) != 0 {
		t.Errorf("a declined a ran %v", h.backend.launched)
	}
}

// y runs at once, with one key: the focus panel's short hash is the check.
func TestDesk_YRunsWithOneKey(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("y")
	if h.m.confirm != confirmNone || !slices.Equal(h.backend.launched, []string{"01-alpha"}) {
		t.Fatalf("y did not run at once: confirm %v launched %v", h.m.confirm, h.backend.launched)
	}
}

func TestDesk_YRefusesAnItemThatChangedSinceItWasShown(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.drop("01-alpha.sh", plainScript("alpha edited"))
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("launched %v; a changed item must not run", h.backend.launched)
	}
	if got := h.where("01-alpha"); got != desk.DirSkipped {
		t.Errorf("01-alpha is in %s, want skipped (changed)", got)
	}
	if !strings.Contains(ansi.Strip(h.m.footer()), "changed") {
		t.Errorf("footer should say it changed: %q", ansi.Strip(h.m.footer()))
	}
}

func TestDesk_SkipActsAtOnceAndUUndoes(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()

	// u undoes a skip, so s does not ask first (#1483).
	h.press("s")
	if h.m.confirm != confirmNone {
		t.Fatalf("s asked first; footer = %q", ansi.Strip(h.m.footer()))
	}
	if got := h.where("01-alpha"); got != desk.DirSkipped {
		t.Fatalf("after s the item is in %s, want skipped", got)
	}
	if !strings.Contains(ansi.Strip(h.m.footer()), "u to undo") {
		t.Errorf("footer = %q", ansi.Strip(h.m.footer()))
	}

	bellsBefore := h.bells
	h.press("u")
	if got := h.where("01-alpha"); got != desk.DirPending {
		t.Fatalf("after u the item is in %s, want pending", got)
	}
	h.press("u")
	if !strings.Contains(ansi.Strip(h.m.footer()), "nothing to undo") {
		t.Errorf("a second u should have nothing to undo: %q", ansi.Strip(h.m.footer()))
	}
	h.press("j")
	if h.m.footer() != "" {
		t.Errorf("the next key should clear the result and bring back the hints: %q", ansi.Strip(h.m.footer()))
	}
	if h.bells != bellsBefore {
		t.Errorf("an undone skip rang %d more bells; it is not an arrival", h.bells-bellsBefore)
	}
}

// TestDesk_ARunsExactlyWhatWasOnScreen: a captures the runnable items and
// their hashes when it is pressed. TTY items are left out; an item that
// changes before the confirm is not run; one that arrives after is not in
// the set.
func TestDesk_ARunsExactlyWhatWasOnScreen(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-console.sh", ttyScript("console"))
	h.drop("03-gamma.sh", plainScript("gamma"))
	h.drop("04-delta.manifest", "# WHAT: delta\n# WHY: a test\none -- echo one\n")
	h.scan()

	h.press("a")
	prompt := ansi.Strip(h.m.footer())
	if h.m.confirm != confirmAll || !strings.Contains(prompt, "run these 3?") ||
		!strings.Contains(prompt, "01 alpha") || strings.Contains(prompt, "02 console") || !strings.Contains(prompt, "04 delta") {
		t.Fatalf("a should ask about exactly the three non-TTY items; footer = %q", prompt)
	}

	h.drop("03-gamma.sh", plainScript("gamma edited")) // changed after the screen was drawn
	h.drop("05-late.sh", plainScript("late"))          // arrived after
	h.scan()                                           // the screen moves on; the captured set must not
	h.press("y")

	if !slices.Equal(h.backend.launched, []string{"01-alpha", "04-delta"}) {
		t.Fatalf("launched %v, want [01-alpha 04-delta]", h.backend.launched)
	}
	for name, want := range map[string]string{
		"02-console": desk.DirPending, "03-gamma": desk.DirSkipped, "05-late": desk.DirPending,
	} {
		if got := h.where(name); got != want {
			t.Errorf("%s is in %s, want %s", name, got, want)
		}
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "started 2 · 1 no longer waiting") {
		t.Errorf("footer = %q", footer)
	}
}

// TestDesk_AReportsAnItemThatChangedBeforeTheConfirm: with no rescan in
// between, the changed item reaches Claim, which refuses it at the hash on
// screen and moves it to skipped/.
func TestDesk_AReportsAnItemThatChangedBeforeTheConfirm(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	h.press("a")
	h.drop("02-beta.sh", plainScript("beta edited"))
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-alpha"}) {
		t.Fatalf("launched %v, want [01-alpha]", h.backend.launched)
	}
	if got := h.where("02-beta"); got != desk.DirSkipped {
		t.Errorf("02-beta is in %s, want skipped", got)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "started 1 · 1 changed, not run") {
		t.Errorf("footer = %q", footer)
	}
}

// A target whose hash is not the queued hash is refused by Claim and stays
// waiting: runAll counts it as stale, never as changed, which would say it
// moved to skipped/.
func TestRunAll_WrongHashIsStaleNotChanged(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	alpha := desk.SHA256Hex([]byte(plainScript("alpha")))
	if got := h.m.snap.Pending[0].Meta.SHA256; got != alpha {
		t.Fatalf("fixture: 01-alpha's queued hash %s, want %s", got, alpha)
	}
	msg := runAll(h.backend, []target{{name: "01-alpha", sha: alpha}, {name: "02-beta", sha: alpha}})
	if msg.text != "started 1 · 1 stale on screen, still waiting" {
		t.Errorf("text = %q", msg.text)
	}
	if got := h.where("02-beta"); got != desk.DirPending {
		t.Errorf("02-beta is in %s, want pending", got)
	}
}

func TestDesk_ADeclinedRunsNothing(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("a", "esc")
	if len(h.backend.launched) != 0 || h.where("01-alpha") != desk.DirPending {
		t.Fatalf("a declined run-all still ran: %v", h.backend.launched)
	}
}

func TestDesk_AWithOnlyTTYItemsSaysSo(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-console.sh", ttyScript("console"))
	h.scan()
	h.press("a")
	if h.m.confirm != confirmNone || !strings.Contains(ansi.Strip(h.m.footer()), "nothing to run") {
		t.Fatalf("footer = %q", ansi.Strip(h.m.footer()))
	}
}

func TestDesk_JKMoveAndClamp(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	h.press("k")
	if h.m.cursor != 0 {
		t.Fatalf("k at the top moved to %d", h.m.cursor)
	}
	h.press("j", "j", "j")
	if h.m.cursor != 1 {
		t.Fatalf("j past the end: cursor %d, want 1", h.m.cursor)
	}
	h.press("up")
	if h.m.cursor != 0 {
		t.Fatalf("up: cursor %d", h.m.cursor)
	}
	h.press("down")
	if h.m.cursor != 1 {
		t.Fatalf("down: cursor %d", h.m.cursor)
	}
	// A rescan keeps the cursor on the same item even when one is added above it.
	h.drop("00-first.sh", plainScript("first"))
	h.scan()
	if r, _ := h.m.selected(); r.item.Name != "02-beta" {
		t.Errorf("after a rescan the cursor is on %s, want 02-beta", r.item.Name)
	}
}

func TestDesk_QQuits(t *testing.T) {
	h := newDeskHarness(t)
	_, cmd := h.m.Update(key("q"))
	if !isQuit(cmd) {
		t.Fatal("q did not quit")
	}
}

func TestDesk_VShowsTheHashedBytesAndQCloses(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("v")
	if h.m.pager == nil {
		t.Fatal("v opened no pager")
	}
	view := ansi.Strip(h.m.View().Content)
	if !strings.Contains(view, "script · 01 alpha") || !strings.Contains(view, "echo alpha") {
		t.Errorf("pager:\n%s", view)
	}
	h.press("q")
	if h.m.pager != nil {
		t.Fatal("q did not close the pager")
	}
	if _, cmd := h.m.Update(key("q")); !isQuit(cmd) {
		t.Fatal("with the pager closed, q quits")
	}
}

func TestDesk_LShowsTheLatestLogSanitized(t *testing.T) {
	h := newDeskHarness(t)
	h.press("l")
	if !strings.Contains(ansi.Strip(h.m.footer()), "no log yet") {
		t.Fatalf("l with nothing run: footer = %q", ansi.Strip(h.m.footer()))
	}
	done := filepath.Join(h.d.Path(), desk.DirDone)
	if err := os.WriteFile(filepath.Join(done, "07-old.sh"), []byte(plainScript("old")), 0o600); err != nil {
		t.Fatal(err)
	}
	log := "start\n" + termsafetest.Hostile("payload") + "\nprogress 10%\rprogress 100%\n\x1b[32mgreen\x1b[0m\nEXIT=0\n"
	if err := os.WriteFile(filepath.Join(done, "07-old.log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	h.scan()
	h.press("l")
	if h.m.pager == nil {
		t.Fatalf("l opened no pager; footer = %q", ansi.Strip(h.m.footer()))
	}
	view := h.m.View().Content
	termsafetest.AssertInert(t, "log pager", view)
	plainView := ansi.Strip(view)
	for _, want := range []string{"log · 07 old", "start", "payload", "progress 100%", "green", "EXIT=0"} {
		if !strings.Contains(plainView, want) {
			t.Errorf("pager lacks %q:\n%s", want, plainView)
		}
	}
	if strings.Contains(plainView, "progress 10%") {
		t.Error("a carriage-return rewrite should show only its last version")
	}
}

func TestDesk_PagerScrolls(t *testing.T) {
	h := newDeskHarness(t)
	h.m.height = 10
	var b strings.Builder
	b.WriteString("# WHAT: long\n# WHY: a test\n")
	for i := range 50 {
		b.WriteString("echo line" + strings.Repeat("x", i%3) + "\n")
	}
	h.drop("01-long.sh", b.String())
	h.scan()
	h.press("v", "j", "j")
	if h.m.pager.offset != 2 {
		t.Fatalf("offset %d after j j", h.m.pager.offset)
	}
	h.press("G")
	if want := 52 - 8; h.m.pager.offset != want {
		t.Fatalf("G: offset %d, want %d", h.m.pager.offset, want)
	}
	h.press("g", "k")
	if h.m.pager.offset != 0 {
		t.Fatalf("g k: offset %d", h.m.pager.offset)
	}
}

func TestDesk_BellAndNotificationOnArrivalAndEveryFiveMinutes(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	if h.bells != 1 || len(h.notes) != 1 {
		t.Fatalf("an arrival rang %d bells and sent %d notifications, want 1 and 1", h.bells, len(h.notes))
	}
	if h.notes[0] != (notice{"desk: 1 waiting", "01 alpha: alpha"}) {
		t.Errorf("notification = %+v", h.notes[0])
	}
	h.clock.advance(4 * time.Minute)
	h.scan()
	if h.bells != 1 {
		t.Fatalf("rang again after 4m: %d bells", h.bells)
	}
	h.clock.advance(time.Minute)
	h.scan()
	if h.bells != 2 || h.notes[1].body != "still waiting for you" {
		t.Fatalf("after 5m: %d bells, notes %+v", h.bells, h.notes)
	}
	h.press("s")
	h.clock.advance(10 * time.Minute)
	h.scan()
	if h.bells != 2 {
		t.Fatalf("rang with nothing waiting: %d bells", h.bells)
	}
}

func TestDesk_NoBellForWhatWasWaitingAtStart(t *testing.T) {
	d, err := desk.Open(filepath.Join(t.TempDir(), "desk"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := os.WriteFile(filepath.Join(d.Path(), desk.DirPending, "01-alpha.sh"), []byte(plainScript("alpha")), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &deskHarness{t: t, d: d, backend: &fakeLaunch{Desk: d}, clock: &fakeClock{t: deskNow}}
	h.m = newDeskModel(context.Background(), h.backend, DeskOptions{Theme: theme.Default(), Notify: func(context.Context, string, string) error {
		h.notes = append(h.notes, notice{})
		return nil
	}})
	h.m.now = h.clock.now
	h.scan()
	if h.bells != 0 || len(h.notes) != 0 {
		t.Fatalf("the first scan rang for items already waiting: %d bells", h.bells)
	}
}

func TestDesk_WindowTitleCountsWaiting(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	if got := h.m.View().WindowTitle; got != "desk ● 2 waiting" {
		t.Errorf("window title = %q", got)
	}
}

func TestDeskNotification_IsInert(t *testing.T) {
	it := desk.Item{Name: termsafetest.Hostile("01-x"), Headers: desk.Headers{What: termsafetest.Hostile("what")}}
	title, body := deskNotification(3, it)
	termsafetest.AssertInert(t, "notification title", title)
	termsafetest.AssertInert(t, "notification body", body)
	if !strings.Contains(body, "what") {
		t.Fatalf("body lost the WHAT: %q", body)
	}
	if deskNotifyMaxRunes != herdr.NotificationMaxRunes {
		t.Errorf("the desk caps a notification at %d runes and herdr at %d; keep them equal", deskNotifyMaxRunes, herdr.NotificationMaxRunes)
	}
	long := desk.Item{Name: "01-x", Headers: desk.Headers{What: strings.Repeat("w", 1000)}}
	if _, b := deskNotification(1, long); len([]rune(b)) > 260 {
		t.Errorf("body is %d runes; it should be capped", len([]rune(b)))
	}
}

// TestDesk_ModelDrawsNothingUnsafe: hostile WHAT, WHY, script lines and an
// error quoting them, through the live model's view and the v pager.
func TestDesk_ModelDrawsNothingUnsafe(t *testing.T) {
	h := newDeskHarness(t)
	hostile := termsafetest.Hostile
	h.drop("01-x.sh", "# WHAT: "+hostile("what")+"\n# WHY: "+hostile("why")+"\n"+hostile("echo")+"\n")
	h.scan()
	termsafetest.AssertInert(t, "desk view", h.m.View().Content)
	h.press("v")
	termsafetest.AssertInert(t, "script pager", h.m.View().Content)
	h.press("q")
	h.m.message = h.m.resultLine("", errors.New(hostile("failure")))
	termsafetest.AssertInert(t, "error footer", h.m.View().Content)
}

func TestRunDesk_RefusesWithoutATerminal(t *testing.T) {
	d, err := desk.Open(filepath.Join(t.TempDir(), "desk"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	// go test's stdin is not a terminal.
	if err := RunDesk(context.Background(), d, DeskOptions{Theme: theme.Default()}); !errors.Is(err, ErrDeskNeedsTerminal) {
		t.Fatalf("RunDesk = %v, want ErrDeskNeedsTerminal", err)
	}
}

// --- the TTY path ---

// runTTY presses y on a TTY item and runs the resulting command the way
// tea.Exec would, with stdin from /dev/null and the terminal's output
// captured. It returns the rc and the done/ log.
func runTTY(t *testing.T, h *deskHarness, name string) (int, string) {
	t.Helper()
	h.selectItem(name)
	out, cmd := h.m.Update(key("y"))
	h.m = out.(deskModel)
	if cmd == nil {
		t.Fatal("y on a TTY item returned no command")
	}
	ready, ok := cmd().(deskTTYReadyMsg)
	if !ok || ready.err != nil {
		t.Fatalf("y on a TTY item: %+v", ready)
	}
	if got := h.where(name); got != desk.DirRunning {
		t.Fatalf("%s is in %s before the run, want running", name, got)
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close() //nolint:errcheck // read-only
	var term bytes.Buffer
	ready.run.SetStdin(devnull)
	ready.run.SetStdout(&term)
	ready.run.SetStderr(&term)
	runErr := ready.run.Run()
	out2, _ := h.m.Update(deskTTYDoneMsg{run: ready.run, err: runErr})
	h.m = out2.(deskModel)
	snap, err := h.d.Scan()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range snap.Done {
		if it.Name == name {
			if it.ExitCode == nil {
				t.Fatalf("%s finished with no exit code", name)
			}
			data, err := os.ReadFile(h.d.LogPath(name))
			if err != nil {
				t.Fatal(err)
			}
			return *it.ExitCode, string(data)
		}
	}
	t.Fatalf("%s is not in done/ after its run (it is in %s); footer %q", name, h.where(name), ansi.Strip(h.m.footer()))
	return 0, ""
}

// TestTTYRun_RunsTheVerifiedBytesNotTheRecord: the item appends a line to its
// own running/ record and to $0 while it runs. Neither line may run: bash
// reads the verified bytes from fd 3, not the record. A child reading fd 3
// finds it closed (the desk's prelude), so it cannot swallow the rest.
func TestTTYRun_RunsTheVerifiedBytesNotTheRecord(t *testing.T) {
	h := newDeskHarness(t)
	record := filepath.Join(h.d.Path(), desk.DirRunning, "01-console.sh")
	h.drop("01-console.sh", "#!/bin/bash\n# WHAT: console\n# WHY: a test\n# TTY: yes\n"+
		"echo first\n"+
		"printf 'echo INJECTED-RECORD\\n' >> '"+record+"'\n"+
		"echo 'echo INJECTED-SELF' >> \"$0\" 2>/dev/null || echo self-append-refused\n"+
		"head -c 64 <&3 >/dev/null 2>&1 || echo fd3-closed\n"+
		"echo last\n"+
		// No `exit` here: a bash reading the record by name would go on to
		// the appended lines, so the test can see it. The rc is the last
		// command's.
		"bash -c 'exit 7'\n")
	h.scan()
	rc, log := runTTY(t, h, "01-console")
	if rc != 7 {
		t.Errorf("rc = %d, want 7 (from the rc file)\nlog:\n%s", rc, log)
	}
	for _, want := range []string{"first", "fd3-closed", "last", "EXIT=7"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	// bash never echoes a command, so INJECTED reaches the log only if an
	// appended line ran.
	if strings.Contains(log, "INJECTED") {
		t.Errorf("an appended line ran:\n%s", log)
	}
	if !strings.Contains(ansi.Strip(h.m.footer()), "01 console ended: exit 7") {
		t.Errorf("footer = %q", ansi.Strip(h.m.footer()))
	}
}

// TestTTYRunPassesFD3 is the platform check for ttyArgv: script(1) must
// hand fd 3 through to bash, or a TTY item runs nothing, and must write its
// typescript to fd 4, the log the desk created exclusively through its root.
// It runs the real script(1) on the platform under test.
func TestTTYRunPassesFD3(t *testing.T) {
	if _, err := os.Stat("/usr/bin/script"); err != nil {
		t.Skip("no /usr/bin/script on this machine")
	}
	dir := t.TempDir()
	logPath, rcPath := filepath.Join(dir, "log"), filepath.Join(dir, "rc")
	logF, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600) //nolint:gosec // G304: a path under t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	a := ttyArgv(rcPath)
	if !slices.Contains(a, ttyLogFD) {
		t.Fatalf("argv %q does not give script(1) the log on fd 4", a)
	}
	cmd := newCmd(a)
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close() //nolint:errcheck // read-only
	cmd.Stdin = devnull
	// The item checks fd 4 (the log) is closed, and a child tries to write
	// into it; neither may reach the log except through script(1).
	release, err := desk.AttachScript(cmd, []byte("echo fd3-reached-bash\n"+
		"if [ -e /dev/fd/4 ]; then echo FD4-OPEN-IN-ITEM; else echo fd4-closed-in-item; fi\n"+
		"/bin/sh -c 'echo CHILD-WROTE-FD4 >&4' 2>/dev/null || true\n"+
		"exit 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, logF)
	err = cmd.Start()
	release()
	_ = logF.Close()
	if err != nil {
		t.Fatalf("start %v: %v", a, err)
	}
	_ = cmd.Wait()                     // script(1)'s own status is not the item's; the rc file is
	logData, _ := os.ReadFile(logPath) //nolint:gosec // G304: a path under t.TempDir
	rcData, _ := os.ReadFile(rcPath)   //nolint:gosec // G304: a path under t.TempDir
	if !strings.Contains(string(logData), "fd3-reached-bash") {
		t.Fatalf("the log on fd 4 lacks the script's output: bash did not read fd 3, or script(1) did not write fd 4\nargv %q\nlog %q", a, logData)
	}
	if strings.TrimSpace(string(rcData)) != "3" {
		t.Fatalf("rc file = %q, want 3", rcData)
	}
	if !strings.Contains(string(logData), "fd4-closed-in-item") || strings.Contains(string(logData), "FD4-OPEN-IN-ITEM") || strings.Contains(string(logData), "CHILD-WROTE-FD4") {
		t.Fatalf("fd 4 (the log) reached the item or its child:\n%s", logData)
	}
}

// TestTTYRun_LogIsCreatedExclusively: a log already at done/<name>.log (a
// planted symlink, or another run's) stops the run before script(1) starts,
// rather than script(1) truncating whatever it names.
func TestTTYRun_LogIsCreatedExclusively(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-console.sh", ttyScript("console"))
	h.scan()
	h.selectItem("01-console")
	target := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(target, []byte("keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// BeginRun's doneTaken check passes; the symlink lands between it and the
	// log's creation, the window the review described.
	h.m.ttyArgv = func(string) []string { t.Fatal("script(1) was started"); return nil }
	backend := &symlinkOnBegin{fakeLaunch: h.backend, link: filepath.Join(h.d.Path(), desk.DirDone, "01-console.log"), target: target}
	h.m.d = backend
	h.press("y")
	if data, _ := os.ReadFile(target); string(data) != "keep me\n" { //nolint:gosec // G304: a path under t.TempDir
		t.Fatalf("the symlink's target was written: %q", data)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "create log for 01-console") {
		t.Errorf("footer should report the refused log: %q", footer)
	}
	// The run ends in skipped/ as name-reused; done/ keeps what is there.
	snap, err := h.d.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Skipped) != 1 || snap.Skipped[0].Meta.SkipReason != desk.SkipReused {
		t.Fatalf("skipped = %+v, want 01-console as name-reused", snap.Skipped)
	}
	if fi, err := os.Lstat(backend.link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the planted log entry was touched: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(h.d.Path(), desk.DirDone, "01-console.sh")); err == nil {
		t.Fatal("the run's record was moved into done/")
	}
}

// symlinkOnBegin plants a symlink at the log path right after BeginRun.
type symlinkOnBegin struct {
	*fakeLaunch
	link, target string
}

func (s *symlinkOnBegin) BeginRun(name string, pid int, fields ...string) (*desk.Run, error) {
	run, err := s.fakeLaunch.BeginRun(name, pid, fields...)
	if err == nil {
		if lerr := os.Symlink(s.target, s.link); lerr != nil {
			panic(lerr)
		}
	}
	return run, err
}

func newCmd(a []string) *osexec.Cmd {
	return osexec.CommandContext(context.Background(), a[0], a[1:]...) //nolint:gosec // G204: ttyArgv's fixed argv
}

// logOnClaim plants a done/ log under the claimed name right after Claim:
// a run of the same name that lands between Claim's own check and BeginRun.
type logOnClaim struct {
	*fakeLaunch
	log string
}

func (l *logOnClaim) Claim(name, sha string) (*desk.Claimed, error) {
	c, err := l.fakeLaunch.Claim(name, sha)
	if err == nil {
		if werr := os.WriteFile(l.log, []byte("EXIT=0\n"), 0o600); werr != nil {
			panic(werr)
		}
	}
	return c, err
}

// TestTTYRun_BeginRunRefusalReleasesTheClaim: a reused number (done/ holds
// the name by the time the run begins) makes BeginRun refuse after Claim
// succeeded. The claim must end in skipped/ (launch-failed), not sit
// ownerless in running/. (A name done/ already holds is refused by Claim
// itself, and the item stays pending.)
func TestTTYRun_BeginRunRefusalReleasesTheClaim(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-console.sh", ttyScript("console"))
	h.scan()
	h.m.d = &logOnClaim{fakeLaunch: h.backend, log: filepath.Join(h.d.Path(), desk.DirDone, "01-console.log")}
	h.selectItem("01-console")
	h.press("y")
	if got := h.where("01-console"); got != desk.DirSkipped {
		t.Fatalf("01-console is in %s, want skipped", got)
	}
	snap, err := h.d.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Skipped) != 1 || snap.Skipped[0].Meta.SkipReason != desk.SkipLaunchFailed {
		t.Fatalf("skipped = %+v, want one launch-failed item", snap.Skipped)
	}
	if !strings.Contains(ansi.Strip(h.m.footer()), "done/ already holds") {
		t.Errorf("footer should say why: %q", ansi.Strip(h.m.footer()))
	}
}

// TestDesk_SkippingALostRunIsFinal: s on a lost row records the run as lost,
// and u cannot bring it back to pending/.
func TestDesk_SkippingALostRunIsFinal(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	makeLost(t, h, "01-alpha")
	h.press("s", "y")
	if got := h.where("01-alpha"); got != desk.DirSkipped {
		t.Fatalf("01-alpha is in %s, want skipped", got)
	}
	h.press("u")
	if got := h.where("01-alpha"); got != desk.DirSkipped {
		t.Fatalf("u re-armed a lost run: it is in %s", got)
	}
	snap, err := h.d.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Skipped[0].Meta.SkipReason != desk.SkipLost {
		t.Errorf("skip reason %q, want %q", snap.Skipped[0].Meta.SkipReason, desk.SkipLost)
	}
}

// A run skipped as lost keeps its log in done/, so the scan lists it as
// done too and l is offered and opens it: the footer's done-or-running test
// covers a lost skip without counting skipped/ (#1584).
func TestDesk_LOpensALostSkipsLog(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	makeLost(t, h, "01-alpha")
	h.press("s", "y")
	writeDone(t, h, map[string]string{"01-alpha.log": "half done\n"}) // the runner's log
	h.scan()
	if len(h.m.snap.Done) != 1 || len(h.m.snap.Skipped) != 1 {
		t.Fatalf("fixture: done %d, skipped %d, want 1 and 1", len(h.m.snap.Done), len(h.m.snap.Skipped))
	}
	h.m.message = ""
	view := ansi.Strip(h.m.View().Content)
	if footer := view[strings.LastIndex(view, "\n")+1:]; !strings.Contains(footer, "l log") {
		t.Errorf("footer does not offer l: %q", footer)
	}
	h.press("l")
	if h.m.pager == nil || !strings.Contains(h.m.pager.title, "01 alpha") {
		t.Fatalf("l did not open 01-alpha's log; footer %q", ansi.Strip(h.m.footer()))
	}
}

// TestDesk_PagerShowsALongLineWhole: v soft-wraps a line wider than the
// window; every character of it is on screen.
func TestDesk_PagerShowsALongLineWhole(t *testing.T) {
	h := newDeskHarness(t)
	h.m.width, h.m.height = 80, 30
	var b strings.Builder
	for i := 0; b.Len() < 290; i++ {
		b.WriteString("seg" + strconv.Itoa(i) + "-")
	}
	long := "echo " + b.String() + "END-OF-LINE"
	if len(long) < 300 {
		t.Fatalf("fixture line is %d columns", len(long))
	}
	h.drop("01-long.sh", "# WHAT: long\n# WHY: a test\n"+long+"\n")
	h.scan()
	h.press("v")
	view := ansi.Strip(h.m.View().Content)
	var joined strings.Builder
	for _, row := range strings.Split(view, "\n") {
		if ansi.StringWidth(row) > 80 {
			t.Errorf("a row is wider than the window: %q", row)
		}
		joined.WriteString(strings.TrimPrefix(row, pagerWrapMark))
	}
	if !strings.Contains(joined.String(), long) {
		t.Fatalf("the long line is not fully on screen:\n%s", view)
	}
}

// hangingScan never answers a scan, like a read blocked on a FIFO.
type hangingScan struct{ *fakeLaunch }

func (hangingScan) Scan() (*desk.Snapshot, error) { select {} }

// TestDesk_HungScanReportsAndRetries: a scan that never answers is reported
// as an error, and the scan flag clears so the next tick scans again.
func TestDesk_HungScanReportsAndRetries(t *testing.T) {
	h := newDeskHarness(t)
	h.m.d = hangingScan{h.backend}
	h.m.scanTimeout = 50 * time.Millisecond
	h.m.scanning = true
	h.drive(h.m.scanCmd())
	if h.m.scanning {
		t.Fatal("a timed-out scan left the scanning flag set; no scan would run again")
	}
	if !strings.Contains(ansi.Strip(h.m.footer()), "did not finish") {
		t.Fatalf("footer = %q", ansi.Strip(h.m.footer()))
	}
}

// TestTTYRunStartsInHomeWithACleanEnvironment: a TTY item starts where a
// detached one does, in $HOME, with bash's startup hooks removed.
func TestTTYRunStartsInHomeWithACleanEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BASH_ENV", filepath.Join(home, "hook.sh"))
	h := newDeskHarness(t)
	h.drop("01-console.sh", ttyScript("console"))
	h.scan()
	snap, err := h.d.Scan()
	if err != nil || len(snap.Pending) != 1 {
		t.Fatalf("scan: %v, %d pending", err, len(snap.Pending))
	}
	c, err := h.backend.Claim("01-console", snap.Pending[0].Meta.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	rcPath := filepath.Join(t.TempDir(), "rc")
	if err := os.WriteFile(rcPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := newTTYRun(h.backend, c, rcPath, func(string) []string { return []string{"/bin/true"} })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.finish(nil) })
	if r.cmd.Dir != home {
		t.Errorf("dir = %q, want %q", r.cmd.Dir, home)
	}
	if r.cmd.Env == nil || slices.ContainsFunc(r.cmd.Env, func(kv string) bool { return strings.HasPrefix(kv, "BASH_ENV=") }) {
		t.Errorf("env = %q; want an explicit environment without BASH_ENV", r.cmd.Env)
	}
}

// TestTTYRunCarriesTheItemMarker: a TTY item starts with FORGECTL_DESK_ITEM
// set to its own name, once, whatever the dashboard's environment held.
func TestTTYRunCarriesTheItemMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(desk.EnvItem, "99-outer")
	h := newDeskHarness(t)
	h.drop("01-console.sh", ttyScript("console"))
	h.scan()
	snap, err := h.d.Scan()
	if err != nil || len(snap.Pending) != 1 {
		t.Fatalf("scan: %v, %d pending", err, len(snap.Pending))
	}
	c, err := h.backend.Claim("01-console", snap.Pending[0].Meta.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	rcPath := filepath.Join(t.TempDir(), "rc")
	if err := os.WriteFile(rcPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := newTTYRun(h.backend, c, rcPath, func(string) []string { return []string{"/bin/true"} })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.finish(nil) })
	var marks []string
	for _, kv := range r.cmd.Env {
		if strings.HasPrefix(kv, desk.EnvItem+"=") {
			marks = append(marks, kv)
		}
	}
	if !slices.Equal(marks, []string{desk.EnvItem + "=01-console"}) {
		t.Errorf("marker entries = %q, want exactly %s=01-console", marks, desk.EnvItem)
	}
}

// TestAManifestWithATTYLineRunsDetached: "# TTY: yes" in a manifest does
// not make it a TTY item. y runs it detached, as a batch; script(1) never
// starts, so bash never reads the manifest as a script.
func TestAManifestWithATTYLineRunsDetached(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-m.manifest", "# WHAT: x\n# WHY: y\n# TTY: yes\na -- true\n")
	h.scan()
	h.selectItem("01-m")
	h.m.ttyArgv = func(string) []string { t.Fatal("script(1) was started for a manifest"); return nil }
	h.press("y")
	if !slices.Contains(h.backend.launched, "01-m") {
		t.Fatalf("launched = %q, want 01-m started detached", h.backend.launched)
	}
}

// TestTTYRunRefusesABatch: the terminal path runs only a TTY script, and
// ends any other claim in skipped/.
func TestTTYRunRefusesABatch(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-m.manifest", "# WHAT: x\n# WHY: y\na -- true\n")
	h.scan()
	snap, err := h.d.Scan()
	if err != nil || len(snap.Pending) != 1 {
		t.Fatalf("scan: %v, %d pending", err, len(snap.Pending))
	}
	c, err := h.backend.Claim("01-m", snap.Pending[0].Meta.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	c.TTY = true // as an older reader that trusted the manifest's header would have it
	rcPath := filepath.Join(t.TempDir(), "rc")
	if _, err := newTTYRun(h.backend, c, rcPath, func(string) []string { t.Fatal("argv built for a batch"); return nil }); err == nil {
		t.Fatal("newTTYRun accepted a batch")
	}
	if got := h.where("01-m"); got != desk.DirSkipped {
		t.Fatalf("01-m is in %s, want skipped", got)
	}
}

// TestDesk_YRefusesWhenTheFocusPanelIsNotOnScreen is #1098: in a window too
// small to show the selected item's sha256, what and why, y runs nothing and
// says why. The same item runs once the window can show them.
func TestDesk_YRefusesWhenTheFocusPanelIsNotOnScreen(t *testing.T) {
	for _, size := range [][2]int{{100, 7}, {80, 9}, {66, 7}, {30, 8}} {
		h := newDeskHarness(t)
		h.drop("01-s1.sh", plainScript("s1"))
		h.drop("02-s2.sh", plainScript("s2"))
		h.scan()
		h.m.width, h.m.height = size[0], size[1]
		h.press("y")
		if len(h.backend.launched) != 0 || h.where("01-s1") != desk.DirPending {
			t.Fatalf("%dx%d: y ran %v with the focus panel off screen", size[0], size[1], h.backend.launched)
		}
		if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "not run: enlarge window to show the sha256") {
			t.Errorf("%dx%d: footer = %q", size[0], size[1], footer)
		}
		// From 66 columns the drawn frame shows the whole sentence (#1490).
		if view := ansi.Strip(h.m.View().Content); size[0] >= 66 && !strings.Contains(view, "not run: enlarge window to show the sha256") {
			t.Errorf("%dx%d: the refusal is cut:\n%s", size[0], size[1], view)
		}
		h.m.width, h.m.height = 80, 10
		h.press("y")
		if !slices.Equal(h.backend.launched, []string{"01-s1"}) {
			t.Errorf("%dx%d then 80x10: launched %v, want [01-s1]", size[0], size[1], h.backend.launched)
		}
	}
}

// The y gate reads the frame View draws: whenever y runs, that frame showed
// the selected item's short sha256.
func TestDesk_YRunsOnlyWhatTheViewShows(t *testing.T) {
	for h := 6; h <= 16; h++ {
		for _, w := range []int{30, 40, 80} {
			hn := newDeskHarness(t)
			hn.drop("01-s1.sh", plainScript("s1"))
			hn.scan()
			hn.m.width, hn.m.height = w, h
			sha := hn.m.rows[0].item.Meta.SHA256
			view := ansi.Strip(hn.m.View().Content)
			hn.press("y")
			ran := len(hn.backend.launched) == 1
			var visible []string
			for _, l := range strings.Split(view, "\n") {
				visible = append(visible, ansi.Truncate(l, w, ""))
			}
			if ran && !strings.Contains(strings.Join(visible, "\n"), "sha256 "+sha[:deskShortHash]) {
				t.Errorf("%dx%d: y ran an item whose hash the view did not show:\n%s", w, h, view)
			}
		}
	}
}

func dropMany(h *deskHarness, n int) []string {
	h.t.Helper()
	var names []string
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("%02d-item%02d", i, i)
		h.drop(name+".sh", plainScript(name))
		names = append(names, name)
	}
	h.scan()
	return names
}

// TestDesk_APagesAndRunsOnlyAfterEveryHashWasShown is #1098's second gap:
// with 12 items at 100x24 the a prompt cannot fit every hash at once. It
// pages, y refuses until every page has been on screen, and every full hash
// appears on some page.
func TestDesk_APagesAndRunsOnlyAfterEveryHashWasShown(t *testing.T) {
	h := newDeskHarness(t)
	names := dropMany(h, 12)
	h.m.width, h.m.height = 100, 24
	want := map[string]bool{}
	for _, r := range h.m.rows {
		want[r.item.Meta.SHA256] = false
	}

	h.press("a")
	if h.m.confirm != confirmAll {
		t.Fatalf("a did not ask; footer = %q", ansi.Strip(h.m.footer()))
	}
	seen := func() {
		for _, l := range strings.Split(ansi.Strip(h.m.View().Content), "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[0] == "sha256" {
				want[f[1]] = true
			}
		}
	}
	seen()
	if !strings.Contains(ansi.Strip(h.m.footer()), "page 1/") {
		t.Fatalf("12 items at 100x24 should page; footer = %q", ansi.Strip(h.m.footer()))
	}
	h.press("y")
	if len(h.backend.launched) != 0 || h.m.confirm != confirmAll {
		t.Fatalf("y on page 1 ran %v; it must wait for every page", h.backend.launched)
	}
	if !strings.Contains(ansi.Strip(h.m.footer()), "not run: see every page first") {
		t.Errorf("y on page 1 should say why it did not run: %q", ansi.Strip(h.m.footer()))
	}
	for range 10 {
		h.press("space")
		seen()
	}
	for sha, ok := range want {
		if !ok {
			t.Errorf("hash %s never appeared on any page", sha)
		}
	}
	h.press("y")
	if !slices.Equal(h.backend.launched, names) {
		t.Fatalf("after every page, launched %v, want %v", h.backend.launched, names)
	}
}

// A window too short for even one item's full hash refuses a outright.
func TestDesk_ARefusesWhenNoHashFits(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 2)
	h.m.width, h.m.height = 100, 4
	h.press("a")
	if h.m.confirm != confirmNone || !strings.Contains(ansi.Strip(h.m.footer()), "too small to show a full sha256") {
		t.Fatalf("a in a 4-line window: confirm %v footer %q", h.m.confirm, ansi.Strip(h.m.footer()))
	}
	h.m.width, h.m.height = 6, 40 // too narrow for an 8-character chunk
	h.press("a")
	if h.m.confirm != confirmNone {
		t.Fatalf("a in a 6-column window asked anyway: %q", ansi.Strip(h.m.footer()))
	}
}

// Shrinking the window during the a prompt re-pages it; hashes shown before
// the resize stay shown, and y still waits for the rest.
func TestDesk_AResizeRepagesWithoutLosingTrack(t *testing.T) {
	h := newDeskHarness(t)
	names := dropMany(h, 4)
	h.m.width, h.m.height = 100, 40
	h.press("a") // one page: all four shown
	// 100x12 re-pages the prompt and still shows each item's focus, so y
	// would run each of them (CAM-1130).
	out, _ := h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	h.m = out.(deskModel)
	h.press("y")
	if !slices.Equal(h.backend.launched, names) {
		t.Fatalf("every hash was on screen before the resize; launched %v", h.backend.launched)
	}
}

// Shrinking the window below one hash while the a prompt is open cancels on
// y, as the prompt then says, even though every hash was shown before.
func TestDesk_AShrunkBelowOneHashCancelsOnY(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 3)
	h.m.width, h.m.height = 100, 40
	h.press("a")
	if !h.m.allShown() {
		t.Fatal("a at 100x40 should show every hash on one page")
	}
	out, _ := h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 4})
	h.m = out.(deskModel)
	if !strings.Contains(ansi.Strip(h.m.footer()), "any key cancels") {
		t.Fatalf("footer = %q", ansi.Strip(h.m.footer()))
	}
	h.press("y")
	if len(h.backend.launched) != 0 || h.m.confirm != confirmNone {
		t.Fatalf("y ran %v while the prompt said any key cancels", h.backend.launched)
	}
}

// On a one-page a prompt, j is "any other key" and cancels.
func TestDesk_ASinglePageAnyOtherKeyCancels(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 2)
	h.press("a", "j")
	if h.m.confirm != confirmNone {
		t.Fatalf("j kept a one-page prompt open: %q", ansi.Strip(h.m.footer()))
	}
}

// A size message with no height falls back to 80x24 everywhere, so a
// still asks.
func TestDesk_AWithAnUnknownHeightStillAsks(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 2)
	out, _ := h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 0})
	h.m = out.(deskModel)
	h.press("a")
	if h.m.confirm != confirmAll {
		t.Fatalf("a with height 0 refused: %q", ansi.Strip(h.m.footer()))
	}
}

// An item with no valid hash is refused for that reason, not for the
// window's size.
func TestDesk_YNamesAMissingHash(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 1)
	h.m.rows[0].item.Meta.SHA256 = ""
	h.press("y")
	footer := ansi.Strip(h.m.footer())
	if len(h.backend.launched) != 0 || !strings.Contains(footer, "no valid sha256") || strings.Contains(footer, "too small") {
		t.Fatalf("launched %v footer %q", h.backend.launched, footer)
	}
}

// TestDesk_YRefusesOnceWhenARescanMovesTheSelection: another desk skips the
// selected item, and a rescan drops it, so the cursor lands on the next item. That item's hash was never matched, so y refuses once and
// names what happened; a second y (now on screen) runs it.
func TestDesk_YRefusesOnceWhenARescanMovesTheSelection(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-s1.sh", plainScript("s1"))
	h.drop("02-s2.sh", plainScript("s2"))
	h.scan()
	if err := h.d.Skip("01-s1", desk.SkipOperator); err != nil { // another desk skipped it
		h.t.Fatal(err)
	}
	h.scan()
	if r, _ := h.m.selected(); r.item.Name != "02-s2" {
		t.Fatalf("selected %s after 01-s1 left, want 02-s2", r.item.Name)
	}
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y ran %v right after the selection moved", h.backend.launched)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "the selection moved from 01 s1 to 02 s2") {
		t.Errorf("footer = %q", footer)
	}
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"02-s2"}) {
		t.Fatalf("the second y launched %v, want [02-s2]", h.backend.launched)
	}
}

// The operator's own skip moves the selection too, but they did that: once
// the next item has been on screen a moment, y runs it at once. A y that
// follows the skip faster than that (the old s y habit) refuses, and so
// does every y until the operator pauses.
func TestDesk_OwnSkipDoesNotCostAnExtraY(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-s1.sh", plainScript("s1"))
	h.drop("02-s2.sh", plainScript("s2"))
	h.scan()
	h.press("s") // skip 01-s1
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("s y launched %v; a y right after the skip must refuse", h.backend.launched)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "the cursor just moved to 02 s2") {
		t.Errorf("footer = %q", footer)
	}
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("s y y launched %v; a repeated y must refuse too", h.backend.launched)
	}
	h.clock.advance(deskLandGuard + time.Millisecond)
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"02-s2"}) {
		t.Fatalf("the second y launched %v, want [02-s2]", h.backend.launched)
	}
}

// After the guard window, y on the item the skip landed on runs at once.
func TestDesk_OwnSkipThenAReadYRunsAtOnce(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-s1.sh", plainScript("s1"))
	h.drop("02-s2.sh", plainScript("s2"))
	h.scan()
	h.press("s")
	h.clock.advance(2 * deskLandGuard)
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"02-s2"}) {
		t.Fatalf("launched %v, want [02-s2]; footer %q", h.backend.launched, ansi.Strip(h.m.footer()))
	}
}

// While the a prompt crowds the dashboard out, the frame says the dashboard
// is hidden rather than that items cannot run.
func TestDesk_APromptDoesNotSayTooSmallToRun(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 12)
	h.m.width, h.m.height = 80, 10
	h.press("a")
	view := ansi.Strip(h.m.View().Content)
	if strings.Contains(view, "to run items") || !strings.Contains(view, "dashboard hidden while you confirm") {
		t.Errorf("view during the a prompt:\n%s", view)
	}
}

// A resize during the a prompt keeps the first item of the page on screen.
func TestDesk_AResizeKeepsThePlace(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 12)
	h.m.width, h.m.height = 100, 24
	h.press("a", "space")
	first := h.m.anchor
	out, _ := h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 8})
	h.m = out.(deskModel)
	if !strings.Contains(ansi.Strip(h.m.footer()), itemLabel(h.m.targets[first].name)) {
		t.Errorf("after the resize the page lost %s:\n%s", h.m.targets[first].name, ansi.Strip(h.m.footer()))
	}
}

// The selected item leaves, the queue is empty for one scan, then a new item
// arrives under the cursor: y still refuses once.
func TestDesk_YRefusesOnceAfterAnEmptyScan(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-s1.sh", plainScript("s1"))
	h.scan()
	if err := h.d.Skip("01-s1", desk.SkipOperator); err != nil { // another desk
		t.Fatal(err)
	}
	h.scan() // empty
	h.drop("02-evil.sh", plainScript("evil"))
	h.scan()
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y ran %v; 01-s1 was what the operator read", h.backend.launched)
	}
}

// A hand-dropped item reusing a name the operator skipped earlier, removed
// later, still counts as a move: no skip leaves an exemption behind.
func TestDesk_ReusedSkipNameStillCountsAsAMove(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-s1.sh", plainScript("s1"))
	h.drop("03-s3.sh", plainScript("s3"))
	h.scan()
	h.press("s")                                // the operator skips 01-s1; the exemption is used here
	h.drop("01-s1.sh", plainScript("s1 again")) // same name, hand-dropped
	h.scan()
	h.selectItem("01-s1")
	h.press("k") // the operator's own move onto it; nothing moved under them yet
	h.selectItem("01-s1")
	if err := h.d.Skip("01-s1", desk.SkipOperator); err != nil { // another desk takes it
		t.Fatal(err)
	}
	h.scan()
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y ran %v after the selection moved", h.backend.launched)
	}
}

// The security reviewer's probe: the item the operator read is claimed
// elsewhere (the cursor follows it onto its running row), its record is
// removed, and a new item lands under the cursor. y refuses once.
func TestDesk_YRefusesAfterTheReadItemRunsElsewhereAndVanishes(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-w.sh", plainScript("w"))
	h.scan()
	if _, err := h.d.Claim("01-w", h.m.rows[0].item.Meta.SHA256); err != nil { // another desk
		t.Fatal(err)
	}
	h.scan()
	if r, _ := h.m.selected(); r.kind != rowRunning {
		t.Fatalf("the cursor should follow 01-w onto its running row, got %v", r.kind)
	}
	for _, ext := range []string{".sh", ".meta.json"} {
		_ = os.Remove(filepath.Join(h.d.Path(), desk.DirRunning, "01-w"+ext))
	}
	h.drop("02-evil.sh", plainScript("evil"))
	h.scan()
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y ran %v; the operator read 01-w", h.backend.launched)
	}
}

// Skipping the only waiting item, then a new arrival: the operator's own
// skip resolved what they read, so the first y runs.
func TestDesk_OwnSkipOfTheOnlyItemThenAnArrivalRunsAtOnce(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	h.press("s")
	h.scan() // empty
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"02-b"}) {
		t.Fatalf("launched %v, want [02-b] on the first y; footer %q", h.backend.launched, ansi.Strip(h.m.footer()))
	}
}

// After the operator runs an item and its row later leaves, a new arrival
// under the cursor runs on the first y.
func TestDesk_OwnRunThenAnArrivalRunsAtOnce(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	h.press("y")
	for _, ext := range []string{".sh", ".meta.json"} { // the run ended and aged out
		_ = os.Remove(filepath.Join(h.d.Path(), desk.DirRunning, "01-a"+ext))
	}
	h.scan()
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-a", "02-b"}) {
		t.Fatalf("launched %v, want [01-a 02-b]; footer %q", h.backend.launched, ansi.Strip(h.m.footer()))
	}
}

// The security reviewer's round-five probe: Claude rewrites its hand-dropped
// script in place; a scan skips it as changed; Claude writes it again under
// the same name. The new bytes have a new hash, so y refuses once.
func TestDesk_YRefusesASameNamedItemWithNewBytes(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	read := h.m.rows[0].item.Meta.SHA256
	h.drop("01-a.sh", plainScript("a edited")) // changed: the scan moves it to skipped/
	h.scan()
	if err := os.Remove(filepath.Join(h.d.Path(), desk.DirSkipped, "01-a.sh")); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(h.d.Path(), desk.DirSkipped, "01-a.meta.json"))
	h.drop("01-a.sh", plainScript("a replaced"))
	h.scan()
	h.selectItem("01-a")
	if r, _ := h.m.selected(); r.kind != rowWaiting || r.item.Meta.SHA256 == read {
		t.Fatalf("fixture: want a waiting 01-a with a new hash, got %v %s", r.kind, r.item.Meta.SHA256)
	}
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y ran %v at a hash the operator never read", h.backend.launched)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "01 a was replaced since you read it") {
		t.Errorf("footer = %q", footer)
	}
}

// A y whose claim fails has not resolved the item: when that item later
// leaves and another lands under the cursor, the next y still refuses.
func TestDesk_AFailedYKeepsWatching(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	if _, err := h.d.Claim("01-a", h.m.rows[0].item.Meta.SHA256); err != nil { // another desk wins the race
		t.Fatal(err)
	}
	h.press("y") // fails: already claimed
	if len(h.backend.launched) != 0 {
		t.Fatalf("launched %v", h.backend.launched)
	}
	for _, ext := range []string{".sh", ".meta.json"} {
		_ = os.Remove(filepath.Join(h.d.Path(), desk.DirRunning, "01-a"+ext))
	}
	h.drop("02-evil.sh", plainScript("evil"))
	h.scan()
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y ran %v after a failed y; 01-a was what the operator read", h.backend.launched)
	}
}

// makeLost claims name with y (the fake Launch starts no owner) and ages the
// claim past the grace, so the next scan reads it lost.
func makeLost(t *testing.T, h *deskHarness, name string) {
	t.Helper()
	h.selectItem(name)
	h.press("y")
	metaPath := filepath.Join(h.d.Path(), desk.DirRunning, name+".meta.json")
	data, err := os.ReadFile(metaPath) //nolint:gosec // G304: a path under t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	var meta desk.Meta
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	meta.ClaimedAt = &old
	if data, err = json.Marshal(meta); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.scan()
	h.selectItem(name)
	if r, _ := h.m.selected(); r.kind != rowLost {
		t.Fatalf("row kind %d, want lost", r.kind)
	}
}

// y and s on a lost run name what happened and what to do; s asks to clear
// it, not to skip it (it already ran, or part of it did) (#1106).
func TestDesk_LostRunKeysSayWhatToDo(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-long.sh", plainScript("long"))
	h.scan()
	makeLost(t, h, "01-long")
	h.press("y")
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "01 long was lost mid-run · s clears it · l shows its output") || ansi.StringWidth(footer) > 80 {
		t.Errorf("y on a lost run: %q", footer)
	}
	h.press("s")
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "clear lost run 01 long?") || strings.Contains(footer, "skip 01 long?") {
		t.Errorf("s on a lost run: %q", footer)
	}
	h.press("y")
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "cleared lost run 01 long") {
		t.Errorf("after clearing: %q", footer)
	}
}

// y and u on a changed item say it did not run and what to do (#1106).
func TestDesk_ChangedItemKeysSayWhatToDo(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("02-s2.sh", plainScript("s2"))
	h.scan()
	h.drop("02-s2.sh", plainScript("s2 edited"))
	h.scan()
	h.selectItem("02-s2")
	h.press("y")
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "02 s2 changed and did not run · ask Claude to queue it again") || ansi.StringWidth(footer) > 80 {
		t.Errorf("y on a changed item: %q", footer)
	}
	h.press("u")
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "02 s2 changed; nothing to undo · ask Claude to queue it again") || ansi.StringWidth(footer) > 80 {
		t.Errorf("u on a changed item: %q", footer)
	}
}

// l on an item that has not run says so; it never opens another item's log
// as this one's (#1106).
func TestDesk_LOnAnItemWithNoRunSaysSo(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	h.press("y") // 01-a runs (the fake launch leaves it in running/)
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.selectItem("02-b")
	h.press("l")
	if h.m.pager != nil {
		t.Fatalf("l opened %q for an item with no run", h.m.pager.title)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "02 b has not run, so it has no log") {
		t.Errorf("footer = %q", footer)
	}
}

// A "started X" line still on screen turns into X's outcome once the run
// ends, instead of saying a finished run just started (#1107).
func TestDesk_StartedLineBecomesTheOutcome(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	h.press("y")
	if !strings.Contains(ansi.Strip(h.m.footer()), "started 01 a") {
		t.Fatalf("footer = %q", ansi.Strip(h.m.footer()))
	}
	run, err := h.d.BeginRun("01-a", os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Finish(3, "failed"); err != nil {
		t.Fatal(err)
	}
	h.scan()
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "01 a ended: exit 3") {
		t.Errorf("footer after the run ended = %q", footer)
	}
}

// A started run that ends as lost replaces "started X" with what happened.
func TestDesk_StartedLineBecomesLost(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	makeLost(t, h, "01-a")
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "01 a was lost mid-run · s clears it") {
		t.Errorf("footer after the run was lost = %q", footer)
	}
}

// ? opens the key list and ? closes it (#1108).
func TestDesk_QuestionMarkShowsTheKeys(t *testing.T) {
	h := newDeskHarness(t)
	h.press("?")
	if h.m.pager == nil || h.m.pager.title != "keys" {
		t.Fatalf("? did not open the key list: %+v", h.m.pager)
	}
	view := ansi.Strip(h.m.View().Content)
	for _, want := range []string{"y    run the selected item", "q    quit", "? or q close"} {
		if !strings.Contains(view, want) {
			t.Errorf("key list lacks %q:\n%s", want, view)
		}
	}
	h.press("?")
	if h.m.pager != nil {
		t.Error("? did not close the key list")
	}
}

// --no-icons reaches the window title too.
func TestDesk_WindowTitleFollowsNoIcons(t *testing.T) {
	h := newDeskHarness(t)
	h.m.opts.ASCII = true
	if title := h.m.View().WindowTitle; strings.ContainsRune(title, '●') {
		t.Errorf("ASCII window title = %q", title)
	}
}

// t opens the timeline and t closes it; enter on a waiting entry goes back
// to the dashboard with that item selected, where y acts only on the hash
// the focus panel shows. Nothing on the timeline runs or skips an item.
func TestDesk_TimelineEnterOnAWaitingEntrySelectsItOnTheDashboard(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	h.selectItem("01-alpha")
	h.press("t")
	if h.m.tl == nil {
		t.Fatal("t did not open the timeline")
	}
	if out := ansi.Strip(h.m.View().Content); !strings.Contains(out, "desk timeline") || !strings.Contains(out, "Needs you") {
		t.Fatalf("timeline view:\n%s", out)
	}
	// Find beta on the timeline and press enter on it.
	for range 5 {
		if e, ok := h.m.selectedEntry(); ok && e.row.item.Name == "02-beta" {
			break
		}
		h.press("j")
	}
	h.press("y", "s", "a") // not timeline keys: nothing runs or skips
	if len(h.backend.launched) != 0 || h.where("02-beta") != desk.DirPending || h.where("01-alpha") != desk.DirPending {
		t.Fatalf("a timeline key acted on an item: launched %v", h.backend.launched)
	}
	h.press("enter")
	if h.m.tl != nil {
		t.Fatal("enter on a waiting entry left the timeline open")
	}
	if r, ok := h.m.selected(); !ok || r.item.Name != "02-beta" {
		t.Fatalf("selected %v, want 02-beta", r.item.Name)
	}
	if !h.m.dashboard().focusShownFor("02-beta") {
		t.Error("the focus panel does not show the item enter selected")
	}
}

// Closing the timeline is a look: what was new is not new afterwards, and
// the dashboard's t hint stops counting it.
func TestDesk_TimelineCloseMarksEverythingSeen(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("y") // claimed, so it is a run, not something that needs you
	h.scan()
	h.press("k") // a key clears the "started" line, and the hints come back
	// The dashboard opened at deskNow, before the run started (at the real
	// time it was claimed), so the run is new.
	if h.m.tlNewCount() != 1 {
		t.Fatalf("new before a look = %d, want 1", h.m.tlNewCount())
	}
	if f := ansi.Strip(h.m.dashboard().render()); !strings.Contains(f, "t timeline • 1 new") {
		t.Errorf("dashboard footer lacks the new count:\n%s", f)
	}
	h.clock.t = time.Now().Add(time.Minute) // the look happens after the run started
	h.press("t", "esc")
	if h.m.tl != nil {
		t.Fatal("esc did not close the timeline")
	}
	if n := h.m.tlNewCount(); n != 0 {
		t.Errorf("new after a look = %d, want 0", n)
	}
}

// An item skipped as name-reused shares its name with an earlier run. r on
// it says it did not run rather than show that run as its own (#1106), and
// a rescan keeps the selection on the entry chosen, not the other one with
// the same name.
func TestDesk_TimelineNameReusedIsNotAnotherItemsRun(t *testing.T) {
	h := newDeskHarness(t)
	snap, _ := timelineSnapshot()
	reused := item("15-merge-1169", desk.KindScript, desk.StateSkipped)
	reused.Meta = desk.Meta{AddedAt: agoPtr(time.Minute), SkipReason: desk.SkipReused, SkippedAt: agoPtr(time.Minute)}
	snap.Skipped = append(snap.Skipped, reused)
	h.m.snap = snap
	h.m.rows = deskRows(snap, deskNow)
	h.press("t")
	pick := func(kind rowKind) {
		t.Helper()
		for i, e := range deskTimeline(snap) {
			if e.row.item.Name == "15-merge-1169" && e.row.kind == kind {
				h.m.tl.cursor, h.m.tl.name = i, ""
				h.m.syncTimeline()
				return
			}
		}
		t.Fatalf("no 15-merge-1169 entry of kind %v", kind)
	}
	pick(rowSkipped)
	h.press("r")
	if h.m.rv != nil || !strings.Contains(ansi.Strip(h.m.message), "did not run") {
		t.Errorf("r on a name-reused skip: run view %v, message %q", h.m.rv != nil, ansi.Strip(h.m.message))
	}
	pick(rowDone)
	h.m.syncTimeline() // a rescan
	if e, _ := h.m.selectedEntry(); e.row.kind != rowDone {
		t.Errorf("after a rescan the selection moved to the %v entry", e.row.kind)
	}
}

// h swaps the dashboard's timeline panel for the finished runs, and h again
// swaps it back; ? lists the key.
func TestDesk_HToggleSwapsTimelineAndHistory(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	h.press("y") // alpha runs and ends: there is a finished run to show
	h.scan()
	if f := ansi.Strip(h.m.dashboard().render()); !strings.Contains(f, "╭ timeline") || strings.Contains(f, "╭ history") {
		t.Fatalf("the dashboard should open on the timeline:\n%s", f)
	}
	h.press("h")
	if f := ansi.Strip(h.m.dashboard().render()); !strings.Contains(f, "╭ history") || strings.Contains(f, "╭ timeline") {
		t.Errorf("h should show the history in place of the timeline:\n%s", f)
	}
	h.press("h")
	if f := ansi.Strip(h.m.dashboard().render()); !strings.Contains(f, "╭ timeline") {
		t.Errorf("h again should bring the timeline back:\n%s", f)
	}
	if !strings.Contains(strings.Join(deskKeyLines(), "\n"), "h    show the finished runs") {
		t.Errorf("? does not list h:\n%s", strings.Join(deskKeyLines(), "\n"))
	}
}

// TestDesk_OnWaitingResendsAfterATTYItem: a TTY item runs in the dashboard's
// terminal, so what it ran may have cleared the dashboard's row. The next scan
// re-sends the count even when it has not changed.
func TestDesk_OnWaitingResendsAfterATTYItem(t *testing.T) {
	h := newDeskHarness(t)
	var got []int
	h.m.opts.OnWaiting = func(n int) { got = append(got, n) }
	h.drop("01-console.sh", ttyScript("console"))
	h.drop("02-alpha.sh", plainScript("alpha"))
	h.scan() // reports 2
	runTTY(t, h, "01-console")
	h.drop("03-beta.sh", plainScript("beta")) // back to 2 waiting
	h.scan()
	h.scan() // unchanged since the re-send: reports nothing
	if want := []int{2, 2}; !slices.Equal(got, want) {
		t.Fatalf("OnWaiting calls = %v, want %v", got, want)
	}
}

// TestDesk_TTYItemHooksCarryTheItemsOutcome: the dashboard tells its status
// row when a TTY item takes the terminal and when it hands it back, with the
// item's name, exit code and log, so a failed item is reported as the item's
// outcome and not as the dashboard stopping (CAM-2783).
func TestDesk_TTYItemHooksCarryTheItemsOutcome(t *testing.T) {
	h := newDeskHarness(t)
	var calls []string
	h.m.opts.OnItemStart = func(name string) { calls = append(calls, "start "+name) }
	h.m.opts.OnItemEnd = func(name string, rc int, log string) {
		calls = append(calls, fmt.Sprintf("end %s rc=%d log=%s", name, rc, log))
	}
	h.drop("01-fails.sh", "#!/bin/bash\n# WHAT: fails\n# WHY: a test\n# TTY: yes\nexit 3\n")
	h.scan()
	h.selectItem("01-fails")
	ready, ok := h.startY()().(deskTTYReadyMsg)
	if !ok || ready.err != nil {
		t.Fatalf("y on a TTY item: %+v", ready)
	}
	out, _ := h.m.Update(ready)
	h.m = out.(deskModel)
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close() //nolint:errcheck // read-only
	var term bytes.Buffer
	ready.run.SetStdin(devnull)
	ready.run.SetStdout(&term)
	ready.run.SetStderr(&term)
	out, _ = h.m.Update(deskTTYDoneMsg{run: ready.run, err: ready.run.Run()})
	h.m = out.(deskModel)
	log := filepath.Join(h.d.Path(), desk.DirDone, "01-fails.log")
	if want := []string{"start 01-fails", "end 01-fails rc=3 log=" + log}; !slices.Equal(calls, want) {
		t.Fatalf("hook calls = %q, want %q", calls, want)
	}
	if _, err := os.Stat(log); err != nil {
		t.Errorf("the reported log is not there: %v", err)
	}
}

func TestDesk_OnWaitingReportsTheCountWhenItChanges(t *testing.T) {
	h := newDeskHarness(t)
	var got []int
	h.m.opts.OnWaiting = func(n int) { got = append(got, n) }
	h.scan() // first scan: reports 0
	h.scan() // unchanged: reports nothing
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	h.scan()
	h.press("s") // skip the selected one
	h.scan()
	want := []int{0, 2, 1}
	if len(got) != len(want) {
		t.Fatalf("OnWaiting calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("OnWaiting calls = %v, want %v", got, want)
		}
	}
}

// After y the cursor moves to the next waiting item, as it does after s
// (#1480). A y right after refuses (y y must not run an item whose hash
// was never read); once it has been on screen a moment, y runs it.
func TestDesk_YMovesTheCursorToTheNextWaitingItem(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.drop("03-c.sh", plainScript("c"))
	h.scan()
	h.press("y")
	if r, _ := h.m.selected(); r.item.Name != "02-b" || r.kind != rowWaiting {
		t.Fatalf("after y the cursor is on %s (kind %d), want the waiting 02-b", r.item.Name, r.kind)
	}
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-a"}) {
		t.Fatalf("y y launched %v, want only [01-a]", h.backend.launched)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "the cursor just moved to 02 b") {
		t.Errorf("footer = %q", footer)
	}
	h.clock.advance(2 * deskLandGuard)
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-a", "02-b"}) {
		t.Fatalf("launched %v, want [01-a 02-b]; footer %q", h.backend.launched, ansi.Strip(h.m.footer()))
	}
	if r, _ := h.m.selected(); r.item.Name != "03-c" {
		t.Fatalf("after the second y the cursor is on %s, want 03-c", r.item.Name)
	}
	// From the last waiting row the cursor goes up to the nearest one.
	h.drop("04-d.sh", plainScript("d"))
	h.scan()
	h.press("j") // 03-c, 04-d, then the running rows
	if r, _ := h.m.selected(); r.item.Name != "04-d" {
		t.Fatalf("fixture: j put the cursor on %s, want 04-d", r.item.Name)
	}
	h.press("y")
	if r, _ := h.m.selected(); r.item.Name != "03-c" {
		t.Fatalf("after y on the last waiting row the cursor is on %s, want 03-c", r.item.Name)
	}
}

// With nothing else waiting, the cursor stays on the item that started.
func TestDesk_YOnTheOnlyItemKeepsTheCursorOnIt(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.scan()
	h.press("y")
	if r, _ := h.m.selected(); r.item.Name != "01-a" || r.kind != rowRunning {
		t.Fatalf("cursor on %s (kind %d), want the running 01-a", r.item.Name, r.kind)
	}
}

// A y that did not start the item leaves the cursor on it.
func TestDesk_AFailedYDoesNotMoveTheCursor(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.selectItem("02-b")
	h.press("k")                                                               // chosen with a key
	if _, err := h.d.Claim("01-a", h.m.rows[0].item.Meta.SHA256); err != nil { // another desk wins the race
		t.Fatal(err)
	}
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("launched %v", h.backend.launched)
	}
	if r, _ := h.m.selected(); r.item.Name != "01-a" {
		t.Fatalf("after a failed y the cursor is on %s, want 01-a", r.item.Name)
	}
	if h.m.advance != "" {
		t.Fatalf("a failed y left an advance pending for %s", h.m.advance)
	}
}

// s s then u u returns both skips, last first (u keeps more than one).
func TestDesk_UUndoesEverySkipLastFirst(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.press("s", "s")
	if h.where("01-a") != desk.DirSkipped || h.where("02-b") != desk.DirSkipped {
		t.Fatalf("s s: 01-a in %s, 02-b in %s, want both skipped", h.where("01-a"), h.where("02-b"))
	}
	h.press("u")
	if h.where("02-b") != desk.DirPending || h.where("01-a") != desk.DirSkipped {
		t.Fatalf("first u: 01-a in %s, 02-b in %s, want 02-b back first", h.where("01-a"), h.where("02-b"))
	}
	h.press("u")
	if h.where("01-a") != desk.DirPending {
		t.Fatalf("second u: 01-a in %s, want pending", h.where("01-a"))
	}
	h.press("u")
	if !strings.Contains(ansi.Strip(h.m.footer()), "nothing to undo") {
		t.Errorf("a third u: %q", ansi.Strip(h.m.footer()))
	}
}

// s refuses once when a rescan, not a key, put the item under the cursor,
// as y does (#1098).
func TestDesk_SRefusesOnceWhenARescanMovesTheSelection(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-s1.sh", plainScript("s1"))
	h.drop("02-s2.sh", plainScript("s2"))
	h.scan()
	if err := h.d.Skip("01-s1", desk.SkipOperator); err != nil { // another desk skipped it
		t.Fatal(err)
	}
	h.scan()
	h.press("s")
	if got := h.where("02-s2"); got != desk.DirPending {
		t.Fatalf("s skipped 02-s2 right after the selection moved: it is in %s", got)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "not skipped: the selection moved from 01 s1 to 02 s2") {
		t.Errorf("footer = %q", footer)
	}
	h.press("s")
	if got := h.where("02-s2"); got != desk.DirSkipped {
		t.Fatalf("the second s left 02-s2 in %s", got)
	}
}

// startY presses y without running what it leads to, and returns the
// command, so a test can deliver other messages first.
func (h *deskHarness) startY() tea.Cmd {
	h.t.Helper()
	out, cmd := h.m.Update(key("y"))
	h.m = out.(deskModel)
	return cmd
}

// A scan read before the claim still lists the item as waiting: the advance
// waits for a scan that shows it started.
func TestDesk_AdvanceWaitsOutAStaleScan(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	stale := h.m.scanCmd()() // read while 01-a still waits
	cmd := h.startY()
	out, _ := h.m.Update(stale)
	h.m = out.(deskModel)
	if r, _ := h.m.selected(); r.item.Name != "01-a" || h.m.advance != "01-a" {
		t.Fatalf("a stale scan moved the cursor to %s (advance %q)", r.item.Name, h.m.advance)
	}
	h.drive(cmd)
	if r, _ := h.m.selected(); r.item.Name != "02-b" {
		t.Fatalf("after the start the cursor is on %s, want 02-b", r.item.Name)
	}
}

// j or k before the scan lands cancels the advance: the operator chose.
func TestDesk_JKCancelsAPendingAdvance(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.drop("03-c.sh", plainScript("c"))
	h.scan()
	cmd := h.startY()
	h.press("j", "j") // 03-c
	h.drive(cmd)
	if r, _ := h.m.selected(); r.item.Name != "03-c" {
		t.Fatalf("the cursor is on %s, want 03-c where j put it", r.item.Name)
	}
	h.clock.advance(2 * deskLandGuard)
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-a", "03-c"}) {
		t.Fatalf("launched %v, want [01-a 03-c]", h.backend.launched)
	}
}

// A TTY start that fails leaves the cursor where it was.
func TestDesk_TTYStartErrorClearsTheAdvance(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", ttyScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.selectItem("01-a")
	_ = h.startY() // the TTY start command is not run here
	if h.m.advance != "01-a" {
		t.Fatalf("fixture: y on 01-a set advance %q", h.m.advance)
	}
	out, cmd := h.m.Update(deskTTYReadyMsg{err: errors.New("begin run refused"), name: "01-a"})
	h.m = out.(deskModel)
	h.drive(cmd)
	if h.m.advance != "" {
		t.Fatalf("a failed TTY start left advance %q", h.m.advance)
	}
	if r, _ := h.m.selected(); r.item.Name != "01-a" {
		t.Fatalf("after a failed TTY start the cursor is on %s, want 01-a", r.item.Name)
	}
}

// A TTY item that ran and ended moves the cursor on, like a detached one.
func TestDesk_TTYRunEndedAdvances(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", ttyScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.selectItem("01-a")
	_ = h.startY()
	// The run claimed the item and ended: it is no longer waiting.
	if _, err := h.d.Claim("01-a", h.m.rows[h.m.cursor].item.Meta.SHA256); err != nil {
		t.Fatal(err)
	}
	h.m.busy = false
	h.scan()
	if r, _ := h.m.selected(); r.item.Name != "02-b" {
		t.Fatalf("after the TTY run the cursor is on %s, want 02-b", r.item.Name)
	}
}

// A held or repeated y never gets past the landing guard: each refusal
// restarts the window. Only a pause, or j/k, lets the next y run.
func TestDesk_HeldYRunsOnlyTheFirstItem(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.drop("03-c.sh", plainScript("c"))
	h.scan()
	h.press("y")
	for range 5 {
		h.clock.advance(deskLandGuard / 2)
		h.press("y")
	}
	if !slices.Equal(h.backend.launched, []string{"01-a"}) {
		t.Fatalf("a held y launched %v, want only [01-a]", h.backend.launched)
	}
	h.clock.advance(deskLandGuard + time.Millisecond)
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-a", "02-b"}) {
		t.Fatalf("after a pause y launched %v, want [01-a 02-b]", h.backend.launched)
	}
}

// The landing window restarts when the dashboard comes back from the
// timeline or a pager: the item was not on screen while they covered it.
func TestDesk_LandingRestartsWhenTheDashboardComesBack(t *testing.T) {
	for _, open := range [][]string{{"t"}, {"v"}} {
		h := newDeskHarness(t)
		h.drop("01-a.sh", plainScript("a"))
		h.drop("02-b.sh", plainScript("b"))
		h.scan()
		h.press("y")
		h.press(open...)
		h.clock.advance(2 * deskLandGuard)
		h.press("q")
		h.press("y")
		if !slices.Equal(h.backend.launched, []string{"01-a"}) {
			t.Fatalf("after %v then q, y launched %v, want only [01-a]", open, h.backend.launched)
		}
		if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "the cursor just moved to 02 b") {
			t.Errorf("after %v then q: footer = %q", open, footer)
		}
	}
}

// Closing the run view restarts the landing window too, whether the
// operator closes it or a load finds the selected item has no run (#1570).
func TestDesk_LandingRestartsWhenTheRunViewCloses(t *testing.T) {
	for _, closeBy := range []string{"q", "no run"} {
		h := newDeskHarness(t)
		h.drop("01-a.sh", plainScript("a"))
		h.drop("02-b.sh", plainScript("b"))
		h.scan()
		h.press("y")
		h.m.runGen++
		h.m.rv = &deskRunView{gen: h.m.runGen, want: "01-a", loading: true}
		h.clock.advance(2 * deskLandGuard)
		if closeBy == "q" {
			h.press("q")
		} else {
			out, _ := h.m.Update(deskRunLoadMsg{gen: h.m.runGen, refs: []runview.RunRef{{Name: "07-other"}}, ref: runview.RunRef{Name: "07-other"}})
			h.m = out.(deskModel)
		}
		if h.m.rv != nil {
			t.Fatalf("%s: the run view is still open", closeBy)
		}
		h.press("y")
		if !slices.Equal(h.backend.launched, []string{"01-a"}) {
			t.Fatalf("%s: after the run view closed, y launched %v, want only [01-a]", closeBy, h.backend.launched)
		}
		if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "the cursor just moved to 02 b") {
			t.Errorf("%s: footer = %q", closeBy, footer)
		}
	}
}

// The landing window restarts when a TTY run hands the screen back (#1570).
func TestDesk_LandingRestartsAfterATTYRun(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-console.sh", ttyScript("console"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.selectItem("01-console")
	ready, ok := h.startY()().(deskTTYReadyMsg)
	if !ok || ready.err != nil {
		t.Fatalf("y on a TTY item: %+v", ready)
	}
	// A landing recorded before the run, as one from an earlier s would be.
	h.m.landed, h.m.landedAt = "02-b", h.clock.now()
	h.clock.advance(2 * deskLandGuard)
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close() //nolint:errcheck // read-only
	var term bytes.Buffer
	ready.run.SetStdin(devnull)
	ready.run.SetStdout(&term)
	ready.run.SetStderr(&term)
	out, _ := h.m.Update(deskTTYDoneMsg{run: ready.run, err: ready.run.Run()})
	h.m = out.(deskModel)
	if !h.m.landedAt.Equal(h.clock.now()) {
		t.Errorf("landedAt = %v after the TTY run, want %v", h.m.landedAt, h.clock.now())
	}
}

// A second y on an item that y just started, before a scan shows it
// running, says so and keeps the cursor move: it does not try to claim the
// item again and fail with "claimed" (#1570).
func TestDesk_SecondYBeforeTheRescanKeepsTheAdvance(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	result := h.startY()() // the launch, without the rescan it asks for
	out, _ := h.m.Update(result)
	h.m = out.(deskModel)
	if r, _ := h.m.selected(); r.item.Name != "01-a" || h.m.busy {
		t.Fatalf("fixture: cursor on %s, busy %v", r.item.Name, h.m.busy)
	}
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-a"}) {
		t.Fatalf("launched %v, want only [01-a]", h.backend.launched)
	}
	if footer := ansi.Strip(h.m.footer()); !strings.Contains(footer, "01 a is starting") || strings.Contains(footer, "claimed") {
		t.Errorf("footer = %q", footer)
	}
	if h.m.advance != "01-a" {
		t.Fatalf("the second y dropped the advance (%q)", h.m.advance)
	}
	h.scan()
	if r, _ := h.m.selected(); r.item.Name != "02-b" {
		t.Fatalf("after the scan the cursor is on %s, want 02-b", r.item.Name)
	}
}

// u pops a skip even when its unskip fails, so the skips below it can
// still come back.
func TestDesk_UMovesPastASkipThatCannotComeBack(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-a.sh", plainScript("a"))
	h.drop("02-b.sh", plainScript("b"))
	h.scan()
	h.press("s", "s")
	for _, ext := range []string{".sh", ".meta.json"} { // 02-b is gone from skipped/
		_ = os.Remove(filepath.Join(h.d.Path(), desk.DirSkipped, "02-b"+ext))
	}
	h.press("u")
	if got := h.where("02-b"); got != "nowhere" {
		t.Fatalf("02-b is in %s, want gone", got)
	}
	h.press("u")
	if got := h.where("01-a"); got != desk.DirPending {
		t.Fatalf("after the failed u, the next u left 01-a in %s", got)
	}
}

// CAM-1130: a runs an item only where y would. At 100x8 the hashes fit
// under the a prompt (allPages pages them) but the frame cannot show the
// selected item's short sha256, what and why, so y refuses; a must refuse
// too, with one line and no prompt, and the footer must not offer a. At
// 100x40 a still asks.
func TestDesk_ARefusesWhereYRefuses(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 2)
	h.m.width, h.m.height = 100, 8
	if allPages(h.m.styles(), h.m.allTargets(), 100, 8) == nil {
		t.Fatal("precondition: at 100x8 the a prompt's pages should fit, so only the focus test can refuse")
	}
	if strings.Contains(ansi.Strip(h.m.View().Content), "a all") {
		t.Errorf("footer offers a where it refuses:\n%s", ansi.Strip(h.m.View().Content))
	}
	h.press("y")
	if len(h.backend.launched) != 0 || !strings.Contains(ansi.Strip(h.m.footer()), "not run: enlarge window") {
		t.Fatalf("precondition: y should refuse at 100x8; launched %v footer %q", h.backend.launched, ansi.Strip(h.m.footer()))
	}
	h.press("a")
	footer := ansi.Strip(h.m.footer())
	if h.m.confirm != confirmNone || strings.Contains(footer, "\n") || !strings.Contains(footer, "not run: enlarge the window to see each item's sha256, what and why") {
		t.Fatalf("a where y refuses: confirm %v footer %q", h.m.confirm, footer)
	}
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y after a's refusal ran %v", h.backend.launched)
	}

	h.m.width, h.m.height = 100, 40
	h.press("j") // clears the last result, so the hints are drawn
	if !strings.Contains(ansi.Strip(h.m.View().Content), "a all") {
		t.Errorf("footer at 100x40 does not offer a:\n%s", ansi.Strip(h.m.View().Content))
	}
	h.press("a")
	if h.m.confirm != confirmAll {
		t.Fatalf("a at 100x40 did not ask: %q", ansi.Strip(h.m.footer()))
	}
}

// Each item a would run is measured with the cursor on its own row: the one
// the operator is on passing does not let the others through.
func TestDesk_FocusShownForEachMeasuresEveryItem(t *testing.T) {
	h := newDeskHarness(t)
	names := dropMany(h, 2)
	h.m.width, h.m.height = 100, 40
	f := h.m.dashboard()
	if !f.focusShownForEach(names) {
		t.Fatal("at 100x40 every item's focus should show")
	}
	if f.focusShownForEach(append(slices.Clone(names), "99-not-on-screen")) {
		t.Error("a name with no row passed")
	}
	if f.focusShownForEach(nil) {
		t.Error("an empty set passed")
	}
}

// CAM-1130 at confirm time: a asked in a tall window, then the window
// shrank to where y refuses. y in the prompt cancels with a's one line
// rather than run what y would not.
func TestDesk_AShrunkBelowTheFocusCancelsOnY(t *testing.T) {
	h := newDeskHarness(t)
	dropMany(h, 2)
	h.m.width, h.m.height = 100, 40
	h.press("a")
	if h.m.confirm != confirmAll || !h.m.allShown() {
		t.Fatalf("a at 100x40 should show both hashes on one page: %q", ansi.Strip(h.m.footer()))
	}
	out, _ := h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 8})
	h.m = out.(deskModel)
	if allPages(h.m.styles(), h.m.targets, 100, 8) == nil {
		t.Fatal("precondition: at 100x8 the prompt still fits, so only the focus test can refuse")
	}
	h.press("y")
	footer := ansi.Strip(h.m.footer())
	if len(h.backend.launched) != 0 || h.m.confirm != confirmNone || !strings.Contains(footer, allFocusRefusal) {
		t.Fatalf("y after shrinking ran %v; confirm %v footer %q", h.backend.launched, h.m.confirm, footer)
	}
}

// The ? key list wraps at spaces, never inside a word, and indents each
// continuation under the key's text (#1490).
func TestDeskPager_KeyListWrapsAtSpaces(t *testing.T) {
	for _, p := range []*deskPager{
		{title: "keys", lines: deskKeyLines(), keys: true, indent: 5},
		{title: "keys", lines: runKeyLines(), keys: true, indent: 7},
	} {
		for _, width := range []int{10, 40, 66} {
			rows := p.rows(width)
			indent := strings.Repeat(" ", p.indent)
			for i, r := range rows {
				if ansi.StringWidth(r) > width {
					t.Errorf("%d cols: row %d is %d wide: %q", width, i, ansi.StringWidth(r), r)
				}
				if strings.HasPrefix(r, pagerWrapMark) {
					t.Errorf("%d cols: row %d uses the byte-wrap mark: %q", width, i, r)
				}
				// A key line starts at column 0; a continuation sits exactly
				// under the key's text once the window leaves room for it.
				if width >= 8+p.indent && strings.HasPrefix(r, " ") && (!strings.HasPrefix(r, indent) || strings.HasPrefix(r, indent+" ")) {
					t.Errorf("%d cols: continuation row %d is not indented by %d: %q", width, i, p.indent, r)
				}
			}
			if width >= 40 && !slices.ContainsFunc(rows, func(r string) bool { return strings.HasPrefix(r, indent) }) {
				t.Errorf("%d cols: no line wrapped, so the indent is untested", width)
			}
			var want []string
			for _, l := range p.lines {
				want = append(want, strings.Fields(l)...)
			}
			if got := strings.Fields(strings.Join(rows, " ")); !slices.Equal(got, want) {
				t.Errorf("%d cols: wrapping changed the words:\n got %q\nwant %q", width, got, want)
			}
		}
	}
}

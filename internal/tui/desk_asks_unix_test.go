//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/desk/ask"
)

// deskAskStub is an in-memory asks store. Respond applies the store's own
// checks (ask.CheckResponse) so a refused response is refused here too.
type deskAskStub struct {
	records   []ask.Record
	responses []ask.Response
	notifyErr error
	readErr   error
}

func (s *deskAskStub) ReadFrom(off int64) ([]ask.Record, int64, int, error) {
	if s.readErr != nil {
		return nil, off, 0, s.readErr
	}
	return slices.Clone(s.records[off:]), int64(len(s.records)), 0, nil
}

func (s *deskAskStub) Respond(_ context.Context, r ask.Response) (ask.Item, ask.Response, error, error) {
	it, ok := ask.Find(ask.Fold(s.records, deskNow), r.Ask)
	if !ok {
		return ask.Item{}, r, nil, ask.ErrNotFound
	}
	r, err := ask.CheckResponse(it, r, deskNow)
	if err != nil {
		return ask.Item{}, r, nil, err
	}
	s.responses = append(s.responses, r)
	s.close(r)
	return it, r, s.notifyErr, nil
}

// close appends r to the log, as this desk or another front end would.
func (s *deskAskStub) close(r ask.Response) {
	r.ID, r.At = fmt.Sprintf("resp-%08d", len(s.records)), deskNow
	s.records = append(s.records, ask.Record{Response: &r})
}

func (s *deskAskStub) withdraw(id string) {
	s.close(ask.Response{Ask: id, Kind: ask.KindWithdrawn, Text: "merged elsewhere"})
}

func (s *deskAskStub) add(a ask.Ask) string {
	a.ID = fmt.Sprintf("ask-%08d", len(s.records))
	if a.At.IsZero() {
		a.At = deskNow.Add(-time.Hour)
	}
	if len(a.Allow) == 0 {
		a.Allow = ask.Kinds
	}
	if a.Bucket == "" {
		a.Bucket = ask.BucketNow
	}
	s.records = append(s.records, ask.Record{Ask: &a})
	return a.ID
}

// newAskHarness is a dashboard over a fresh desk and an asks log with asks.
func newAskHarness(t *testing.T, asks ...ask.Ask) (*deskHarness, *deskAskStub) {
	t.Helper()
	h, s := newDeskHarness(t), &deskAskStub{}
	for _, a := range asks {
		s.add(a)
	}
	h.m.askLog = &deskAskLog{store: s}
	h.scan()
	return h, s
}

// pressAsk is press for keys that can open a text prompt: the text cursor's
// blink is a timer, so only an answer's command is run.
func (h *deskHarness) pressAsk(keys ...tea.KeyPressMsg) {
	h.t.Helper()
	for _, k := range keys {
		out, cmd := h.m.Update(k)
		h.m = out.(deskModel)
		if h.m.askPrompt == nil || !h.m.askPrompt.typing() {
			h.drive(cmd)
		}
	}
}

func (h *deskHarness) typeText(s string) {
	h.t.Helper()
	for _, r := range s {
		h.pressAsk(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

var (
	enterKey = tea.KeyPressMsg{Code: tea.KeyEnter}
	escKey   = tea.KeyPressMsg{Code: tea.KeyEscape}
)

func (h *deskHarness) at() string {
	r, _ := h.m.selected()
	return r.item.Name
}

// Open asks are queue rows, after the pending scripts and before what runs,
// most urgent first; the header counts them.
func TestDeskAsks_ListedInTheQueue(t *testing.T) {
	h, s := newAskHarness(t,
		ask.Ask{Title: "Pick a plugin name", Bucket: ask.BucketOptional},
		ask.Ask{Title: "Approve the deploy key", From: "worker-a", Steps: "1. Open the vault"})
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.drop("02-beta.sh", plainScript("beta"))
	h.scan()
	h.selectItem("01-alpha")
	h.press("k", "y")
	var got []string
	for _, r := range h.m.rows {
		got = append(got, r.item.Name)
	}
	if want := []string{"02-beta", "ask-00000001", "ask-00000000", "01-alpha"}; !slices.Equal(got, want) {
		t.Fatalf("rows %v, want %v", got, want)
	}
	out := h.screen()
	for _, want := range []string{"desk ◌ 1 waiting · ◇ 2 asks", "◇ ask      now · Approve the deploy key", "optional · Pick a plugin name"} {
		if !strings.Contains(out, want) {
			t.Errorf("frame lacks %q:\n%s", want, out)
		}
	}
	h.press("j")
	for _, want := range []string{"Now · from worker-a · asked 1h ago", "1. Open the vault", "d done", "r reply", "l link", "s snooze"} {
		if out := h.screen(); !strings.Contains(out, want) {
			t.Errorf("with the ask selected the frame lacks %q:\n%s", want, out)
		}
	}
	s.withdraw("ask-00000001")
	h.scan()
	if strings.Contains(h.screen(), "Approve the deploy key") {
		t.Errorf("a withdrawn ask is still listed:\n%s", h.screen())
	}
}

func TestDeskAsks_AloneAreNotIdle(t *testing.T) {
	h, _ := newAskHarness(t, ask.Ask{Title: "one"})
	if out := h.screen(); !strings.Contains(out, "desk ◇ 1 ask") || strings.Contains(out, "idle") || strings.Contains(out, "y run") {
		t.Errorf("frame:\n%s", out)
	}
}

// y never does anything to a selected ask, with or without a prompt open, and
// is not even a cancel.
func TestDeskAsks_YDoesNothing(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"})
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	if h.at() != "ask-00000000" {
		t.Fatalf("cursor on %s, want the ask it was on", h.at())
	}
	before := h.screen()
	h.press("y", "y")
	if h.screen() != before {
		t.Errorf("y on an ask changed the frame:\n%s", h.screen())
	}
	for _, open := range []string{"d", "s"} {
		h.press(open, "y")
		if h.m.askPrompt == nil {
			t.Errorf("y closed the %s prompt", open)
		}
		h.press("esc")
	}
	if len(s.responses) != 0 || len(h.backend.launched) != 0 {
		t.Fatalf("y acted: responses %v launched %v", s.responses, h.backend.launched)
	}
}

func TestDeskAsks_DoneIsConfirmedWithEnter(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one", Notify: "t1k"}, ask.Ask{Title: "two"})
	h.press("d", "x")
	if len(s.responses) != 0 || h.m.askPrompt != nil {
		t.Fatalf("another key must cancel, got %v", s.responses)
	}
	// A held d opens the prompt and stops there, so it cannot run down the list.
	h.press("d", "d", "d", "d")
	if len(s.responses) != 0 || !strings.Contains(h.screen(), "mark “one” done? enter confirms") {
		t.Fatalf("responses %v, frame:\n%s", s.responses, h.screen())
	}
	h.press("enter")
	if len(s.responses) != 1 || s.responses[0].Kind != ask.KindDone || s.responses[0].Via != "ui" || s.responses[0].Ask != "ask-00000000" {
		t.Fatalf("responses %+v, want done via ui for the first ask", s.responses)
	}
	if out := h.screen(); !strings.Contains(out, "marked done ask-00000000 (notified t1k)") || h.at() != "ask-00000001" {
		t.Fatalf("cursor on %s, frame:\n%s", h.at(), out)
	}
}

func TestDeskAsks_ReplyTakesEveryLetter(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "which region?"})
	h.pressAsk(key("r"))
	h.typeText("yes, quite west")
	h.pressAsk(tea.KeyPressMsg{Code: 'y', Text: "y", IsRepeat: true})
	h.scan() // a rescan under the prompt loses nothing
	h.pressAsk(enterKey)
	if len(s.responses) != 1 || s.responses[0].Kind != ask.KindReply || s.responses[0].Text != "yes, quite westy" {
		t.Fatalf("responses %+v", s.responses)
	}
}

func TestDeskAsks_LinkRefusesUnsafeURL(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "paste the link"})
	h.pressAsk(key("l"))
	h.typeText("javascript:alert(1)")
	h.pressAsk(enterKey)
	if len(s.responses) != 0 || h.m.askPrompt == nil || !strings.Contains(h.screen(), "only http and https") {
		t.Fatalf("responses %+v, frame:\n%s", s.responses, h.screen())
	}
	h.pressAsk(escKey, key("l"))
	out, _ := h.m.Update(tea.PasteMsg{Content: "https://example.com/doc"})
	h.m = out.(deskModel)
	h.pressAsk(enterKey)
	if len(s.responses) != 1 || s.responses[0].URL != "https://example.com/doc" {
		t.Fatalf("responses %+v, want the pasted link", s.responses)
	}
}

// s on an ask snoozes it, every choice on screen at 66 columns, and it is
// back once the snooze ends.
func TestDeskAsks_Snooze(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "check the phone and then confirm that the rollout went well"})
	h.m.width, h.m.height = 66, 40
	h.press("s")
	for _, choice := range []string{"1 one hour", "2 four hours", "3 until 9:00 tomorrow", "4 one week"} {
		if out := h.screen(); !strings.Contains(out, choice) {
			t.Errorf("no %q in the prompt:\n%s", choice, out)
		}
	}
	h.press("2")
	if len(s.responses) != 1 || !s.responses[0].Until.Equal(deskNow.Add(4*time.Hour)) {
		t.Fatalf("responses %+v, want four hours", s.responses)
	}
	if len(h.m.rows) != 0 {
		t.Fatalf("a snoozed ask is still listed: %v", h.m.rows)
	}
	h.clock.t = deskNow.Add(5 * time.Hour)
	h.scan()
	if h.at() != "ask-00000000" {
		t.Fatal("the ask did not come back when its snooze ended")
	}
}

func TestDeskAsks_OnlyAllowedAnswers(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "tick it", Allow: []ask.Kind{ask.KindDone}})
	if out := h.screen(); !strings.Contains(out, "d done") || strings.Contains(out, "r reply") || strings.Contains(out, "s snooze") {
		t.Errorf("footer:\n%s", out)
	}
	for _, k := range []string{"r", "l", "s"} {
		h.pressAsk(key(k))
		if h.m.askPrompt != nil || len(s.responses) != 0 || !strings.Contains(h.screen(), "does not take") {
			t.Errorf("%s on an ask that takes only done:\n%s", k, h.screen())
		}
	}
}

// d is an ask's key only.
func TestDeskAsks_DOnAScriptDoesNothing(t *testing.T) {
	h, s := newAskHarness(t)
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("d")
	if h.m.askPrompt != nil || len(s.responses) != 0 || h.where("01-alpha") != desk.DirPending {
		t.Fatal("d acted on a script")
	}
}

// Answering an ask can leave the cursor on a waiting script. A y within the
// landing second refuses, and one after it runs.
func TestDeskAsks_LandingGuardAfterAnAnswer(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"})
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("d", "enter")
	if len(s.responses) != 1 || h.at() != "01-alpha" {
		t.Fatalf("fixture: responses %v, cursor on %s", s.responses, h.at())
	}
	h.press("y")
	if len(h.backend.launched) != 0 || !strings.Contains(h.screen(), "the cursor just moved to") {
		t.Fatalf("launched %v, frame:\n%s", h.backend.launched, h.screen())
	}
	h.clock.t = h.clock.t.Add(deskLandGuard)
	h.press("y")
	if !slices.Equal(h.backend.launched, []string{"01-alpha"}) {
		t.Fatalf("launched %v, want [01-alpha] after the pause", h.backend.launched)
	}
}

// The log can show the answer before the answer's notify returns. The guard
// is the same.
func TestDeskAsks_LandingGuardWhileTheAnswerIsRecorded(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"})
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("d")
	out, _ := h.m.Update(enterKey) // the answer's command is still running
	h.m = out.(deskModel)
	h.scan() // before the answer is in the log
	s.close(ask.Response{Ask: "ask-00000000", Kind: ask.KindDone})
	h.scan()
	if h.at() != "01-alpha" {
		t.Fatalf("fixture: cursor on %s", h.at())
	}
	h.press("y")
	if len(h.backend.launched) != 0 {
		t.Fatalf("y ran %v as the cursor landed", h.backend.launched)
	}
	h.clock.t = h.clock.t.Add(deskLandGuard)
	h.press("y")
	if len(h.backend.launched) != 1 {
		t.Fatalf("y after the pause ran nothing:\n%s", h.screen())
	}
}

// An ask that leaves by itself puts a script under the cursor that the
// operator never chose: y refuses once, however long after.
func TestDeskAsks_YRefusesWhenAnAskLeavesByItself(t *testing.T) {
	leave := map[string]func(h *deskHarness, s *deskAskStub){
		"withdrawn": func(_ *deskHarness, s *deskAskStub) { s.withdraw("ask-00000000") },
		"withdrawn under an open prompt": func(h *deskHarness, s *deskAskStub) {
			h.press("d")
			s.withdraw("ask-00000000")
			h.scan()
			h.press("esc")
		},
		"answer refused": func(h *deskHarness, s *deskAskStub) {
			h.press("d")
			s.withdraw("ask-00000000")
			h.press("enter")
			if len(s.responses) != 0 {
				h.t.Fatal("fixture: the answer was recorded")
			}
		},
		"answer failed, then withdrawn": func(h *deskHarness, s *deskAskStub) {
			h.m.askBusy, h.m.landFrom, h.m.watch = "ask-00000000", "ask-00000000", watched{}
			h.drive(func() tea.Msg { return deskAskDoneMsg{err: errors.New("log full")} })
			s.withdraw("ask-00000000")
		},
	}
	for name, f := range leave {
		t.Run(name, func(t *testing.T) {
			h, s := newAskHarness(t, ask.Ask{Title: "one"})
			h.drop("01-alpha.sh", plainScript("alpha"))
			h.scan()
			f(h, s)
			h.scan()
			if h.at() != "01-alpha" {
				t.Fatalf("fixture: cursor on %s", h.at())
			}
			h.clock.t = h.clock.t.Add(time.Hour)
			h.press("y")
			if len(h.backend.launched) != 0 || !strings.Contains(h.screen(), "the selection moved from ask-00000000 to 01 alpha") {
				t.Fatalf("launched %v, frame:\n%s", h.backend.launched, h.screen())
			}
			h.press("y")
			if len(h.backend.launched) != 1 {
				t.Fatalf("the second y ran nothing:\n%s", h.screen())
			}
		})
	}
}

// A scan that puts another ask under the cursor makes the first answer key
// refuse once: the operator was reading the one that left.
func TestDeskAsks_AnswerRefusesWhenTheSelectionMoved(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"}, ask.Ask{Title: "two"})
	s.withdraw("ask-00000000")
	h.scan()
	h.press("d", "enter")
	if len(s.responses) != 0 || h.at() != "ask-00000001" {
		t.Fatalf("answered %+v with the cursor on %s", s.responses, h.at())
	}
	h.press("d", "enter")
	if len(s.responses) != 1 || s.responses[0].Ask != "ask-00000001" {
		t.Fatalf("responses %+v, want the second ask done", s.responses)
	}
}

// Closing a prompt restarts the landing second: in a short window the prompt
// hid the script the cursor landed on. The ask was answered, so the
// selection-moved guard is not armed and only the landing one can refuse.
func TestDeskAsks_ClosingAPromptRestartsTheLandingWindow(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"})
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("d")
	out, cmd := h.m.Update(enterKey)
	out, _ = out.(deskModel).Update(cmd()) // recorded; the rescan has not run
	h.m = out.(deskModel)
	h.press("d")
	h.scan()
	if len(s.responses) != 1 || h.at() != "01-alpha" || h.m.askPrompt == nil || h.m.moved != (watched{}) {
		t.Fatalf("fixture: responses %v, cursor on %s, moved %v", s.responses, h.at(), h.m.moved)
	}
	h.clock.t = h.clock.t.Add(time.Minute)
	h.press("esc", "y")
	if len(h.backend.launched) != 0 || !strings.Contains(h.screen(), "the cursor just moved to") {
		t.Fatalf("y right after the prompt closed ran %v:\n%s", h.backend.launched, h.screen())
	}
}

// Text meant for an ask whose prompt is not open arrives as keys. Its k moves
// onto the script above and its y must not run it, however many letters come
// between them. After a pause y runs the script.
func TestDeskAsks_TextForAnAskNeverRunsAScript(t *testing.T) {
	reply := func(h *deskHarness) {
		h.pressAsk(key("r"))
		h.typeText("first line")
	}
	for name, tc := range map[string]struct {
		allow []ask.Kind
		setup func(h *deskHarness, s *deskAskStub)
		want  string // on screen before the text
	}{
		"r is not allowed": {
			allow: []ask.Kind{ask.KindDone},
			setup: func(h *deskHarness, _ *deskAskStub) { h.pressAsk(key("r")) },
			want:  "does not take",
		},
		"last answer still recording": {
			setup: func(h *deskHarness, _ *deskAskStub) {
				reply(h)
				out, _ := h.m.Update(enterKey)
				h.m = out.(deskModel)
				h.pressAsk(key("r"))
			},
			want: "still recording",
		},
		"selection moved": {
			setup: func(h *deskHarness, s *deskAskStub) {
				s.withdraw("ask-00000000")
				h.scan()
				h.pressAsk(key("r"))
			},
			want: "not answered: the selection moved",
		},
		"second line after enter": {
			setup: func(h *deskHarness, _ *deskAskStub) {
				reply(h)
				h.pressAsk(enterKey)
			},
			want: "replied",
		},
		"second line after enter, no ask left": {
			setup: func(h *deskHarness, s *deskAskStub) {
				s.withdraw("ask-00000001")
				h.scan()
				reply(h)
				h.pressAsk(enterKey)
			},
			want: "replied",
		},
		"ask withdrawn under the reply": {
			setup: func(h *deskHarness, s *deskAskStub) {
				s.withdraw("ask-00000001")
				reply(h)
				s.withdraw("ask-00000000")
				h.scan()
				h.clock.t = h.clock.t.Add(time.Minute)
				h.pressAsk(enterKey)
			},
			want: "not recorded",
		},
		"ask withdrawn before r": {
			setup: func(h *deskHarness, s *deskAskStub) {
				s.withdraw("ask-00000001")
				s.withdraw("ask-00000000")
				h.scan()
			},
			want: "01 alpha",
		},
	} {
		// "kk" also crosses from one script to the next.
		for _, text := range []string{"ok yes", "ok, a nice one, y", "kk y"} {
			t.Run(name+"/"+text, func(t *testing.T) {
				h, s := newAskHarness(t, ask.Ask{Title: "one", Allow: tc.allow}, ask.Ask{Title: "two", Allow: tc.allow})
				h.drop("01-alpha.sh", plainScript("alpha"))
				h.drop("02-beta.sh", plainScript("beta"))
				h.scan()
				tc.setup(h, s)
				if h.m.askPrompt != nil || !strings.Contains(h.screen(), tc.want) {
					t.Fatalf("fixture: want no prompt and %q:\n%s", tc.want, h.screen())
				}
				for _, r := range text[:strings.Index(text, "y")+1] {
					h.clock.t = h.clock.t.Add(deskLandGuard / 5)
					h.typeText(string(r))
				}
				if r, _ := h.m.selected(); r.kind != rowWaiting {
					t.Fatalf("fixture: the text left the cursor on %s, not a script", h.at())
				}
				if len(h.backend.launched) != 0 {
					t.Fatalf("%q ran %v", text, h.backend.launched)
				}
				h.clock.t = h.clock.t.Add(deskLandGuard)
				script := h.at()
				h.press("y")
				if !slices.Equal(h.backend.launched, []string{script}) {
					t.Fatalf("y after a pause ran %v:\n%s", h.backend.launched, h.screen())
				}
			})
		}
	}
}

// The asks-log note never makes y refuse a script it would otherwise run.
func TestDeskAsks_NoteNeverCostsAScriptItsRows(t *testing.T) {
	h, _ := newAskHarness(t)
	long := strings.Repeat("merge it now ", 30)
	h.drop("01-alpha.sh", "#!/bin/bash\n# WHAT: "+long+"\n# WHY: "+long+"\necho a\n")
	h.scan()
	for _, w := range []int{60, 80, 100} {
		for height := 8; height <= 40; height++ {
			h.m.width, h.m.height = w, height
			h.m.frame.AsksNote = ""
			plain := h.m.dashboard().focusShown()
			h.m.frame.AsksNote = "cannot read the asks log: x"
			if noted := h.m.dashboard().focusShown(); noted != plain {
				t.Errorf("%dx%d: focusShown %v with the note, %v without", w, height, noted, plain)
			}
		}
	}
}

// The prompt answers the ask it opened on, not the one a rescan has put under
// the cursor.
func TestDeskAsks_PromptKeepsItsAsk(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"}, ask.Ask{Title: "two"})
	h.press("d")
	s.withdraw("ask-00000000")
	h.scan()
	if h.at() != "ask-00000001" {
		t.Fatalf("fixture: cursor on %s", h.at())
	}
	h.press("enter")
	if len(s.responses) != 0 || !strings.Contains(h.screen(), "not recorded") {
		t.Fatalf("responses %+v, frame:\n%s", s.responses, h.screen())
	}
}

// A slow notify does not hold up a script.
func TestDeskAsks_ARecordingAnswerDoesNotBlockY(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"}, ask.Ask{Title: "two"})
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	h.press("d")
	out, _ := h.m.Update(enterKey)
	h.m = out.(deskModel)
	h.press("j", "d")
	if h.m.askPrompt != nil || !strings.Contains(h.screen(), "still recording") || len(s.responses) != 0 {
		t.Fatalf("a second answer started:\n%s", h.screen())
	}
	h.press("k", "k")
	h.clock.t = h.clock.t.Add(deskLandGuard)
	h.press("y")
	if len(h.backend.launched) != 1 {
		t.Fatalf("y ran nothing while an answer was being recorded:\n%s", h.screen())
	}
}

func TestDeskAsks_NotifyFailureShows(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "x", Notify: "t9"})
	s.notifyErr = errors.New("hc: terminal gone")
	h.press("d", "enter")
	if len(s.responses) != 1 || !strings.Contains(h.screen(), "notify failed: hc: terminal gone") {
		t.Fatalf("frame:\n%s", h.screen())
	}
}

// A log that cannot be read is said, keeps what was read, and stops no script.
func TestDeskAsks_UnreadableLog(t *testing.T) {
	h, s := newAskHarness(t, ask.Ask{Title: "one"})
	s.readErr = errors.New("permission denied")
	h.drop("01-alpha.sh", plainScript("alpha"))
	h.scan()
	if out := h.screen(); !strings.Contains(out, "cannot read the asks log: permission denied") || !strings.Contains(out, "now · one") {
		t.Errorf("frame:\n%s", out)
	}
	h.press("k")
	h.clock.t = h.clock.t.Add(deskLandGuard)
	h.press("y")
	if len(h.backend.launched) != 1 {
		t.Error("y ran nothing with the asks log unreadable")
	}
}

func TestDeskAsks_HostileTextIsInert(t *testing.T) {
	h, _ := newAskHarness(t, ask.Ask{
		Title: "evil\x1b]52;c;cGF3bmVk\x07 \x1b[2J\u202egnp.exe title",
		Steps: "step one \x1b[31mred\x1b[0m\n\u202eflipped",
		From:  "agent\x1b[1m\x07",
		Links: []ask.Link{{Label: "doc\x1b[5m\x07", URL: "https://example.com/\x1b\x07"}},
	})
	check := func(what string) {
		t.Helper()
		v := h.m.View().Content
		// The theme's own styling is the only escape allowed.
		for _, bad := range []string{"\x1b]", "\x1b[2J", "\x1b[5m", "\x07", "\u202e"} {
			if strings.Contains(v, bad) {
				t.Errorf("%s: raw %q reached the view:\n%q", what, bad, v)
			}
		}
		if !strings.Contains(ansi.Strip(v), "evil") {
			t.Errorf("%s: the title is missing", what)
		}
	}
	for _, w := range []int{50, 100, 140} {
		h.m.width = w
		h.m.drawn = nil
		check(fmt.Sprintf("dashboard at %d", w))
	}
	for _, k := range []string{"d", "s", "v"} {
		h.press(k)
		check(k)
		h.press("esc")
	}
}

// v shows the whole ask: every step, and the punycode name of a look-alike
// link host.
func TestDeskAsks_VShowsTheWholeAsk(t *testing.T) {
	h, _ := newAskHarness(t, ask.Ask{
		Title: "one", Steps: strings.Repeat("a step\n", 20) + "the last step",
		Links: []ask.Link{{Label: "repo", URL: "https://іthub.com/x"}},
	})
	if out := h.screen(); !strings.Contains(out, "more lines · v to view") {
		t.Errorf("the focus panel does not say it left lines out:\n%s", out)
	}
	h.press("v")
	if out := h.screen(); !strings.Contains(out, "the last step") || !strings.Contains(out, "(xn--") {
		t.Errorf("pager:\n%s", out)
	}
}

// Every frame with an ask selected is exactly the window's size.
func TestDeskAsks_FramesFitTheWindow(t *testing.T) {
	h, _ := newAskHarness(t, ask.Ask{Title: strings.Repeat("confirm the rollout ", 9), Steps: strings.Repeat("a long step ", 30)})
	for _, k := range []string{"", "d", "s", "r"} {
		if k != "" {
			h.pressAsk(key(k))
		}
		for _, w := range []int{40, 66, 100, 160} {
			for height := 6; height <= 50; height += 4 {
				out, _ := h.m.Update(tea.WindowSizeMsg{Width: w, Height: height})
				h.m = out.(deskModel)
				lines := strings.Split(h.screen(), "\n")
				if len(lines) != height {
					t.Errorf("key %q at %dx%d: %d lines", k, w, height, len(lines))
				}
				for _, l := range lines {
					if ansi.StringWidth(l) > w {
						t.Errorf("key %q at %dx%d: line wider than the window: %q", k, w, height, l)
					}
				}
			}
		}
		h.pressAsk(escKey)
	}
}

// The remedy for a full log is to move it aside. A dashboard left open then
// drops the old log's asks and follows the new one.
func TestDeskAsks_FollowsAReplacedLog(t *testing.T) {
	for name, tc := range map[string]struct{ readGone, long bool }{
		"seen while it is gone":        {readGone: true},
		"new one is longer":            {long: true},
		"seen once a new one is there": {},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := ask.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			add := func(title, steps string) {
				if _, err := s.Add(ask.Ask{Title: title, Steps: steps, Bucket: ask.BucketNow}); err != nil {
					t.Fatal(err)
				}
			}
			add("old one", "")
			add("old two", "")
			l := &deskAskLog{store: s}
			if open, note := l.open(time.Now()); len(open) != 2 || note != "" {
				t.Fatalf("first read: %d asks, %q", len(open), note)
			}
			if err := os.Rename(s.LogPath(), s.LogPath()+".old"); err != nil {
				t.Fatal(err)
			}
			if tc.readGone {
				if open, note := l.open(time.Now()); len(open) != 0 || note != "" {
					t.Fatalf("with no log: %d asks, %q", len(open), note)
				}
			}
			steps := ""
			if tc.long {
				steps = strings.Repeat("x", 4000)
			}
			add("new", steps)
			open, note := l.open(time.Now())
			if note != "" || len(open) != 1 || open[0].Ask.Title != "new" {
				t.Fatalf("asks %+v (%q), want only the new log's", open, note)
			}
		})
	}
}

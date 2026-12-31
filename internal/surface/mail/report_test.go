package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func TestParseClaudeHookWaits(t *testing.T) {
	for _, in := range []string{
		`{"hook_event_name":"StopFailure","error":"rate_limit"}`,
		`{"hook_event_name":"Notification","notification_type":"permission_prompt"}`,
		`{"hook_event_name":"Notification","notification_type":"elicitation_dialog"}`,
		`{"hook_event_name":"Notification","notification_type":"elicitation_url_dialog"}`,
	} {
		if got, err := ParseClaudeHook([]byte(in)); err != nil || got != StateWaiting {
			t.Errorf("ParseClaudeHook(%s) = %q, %v; want waiting", in, got, err)
		}
	}
	for _, in := range []string{
		`{"hook_event_name":"Notification","notification_type":"idle_prompt"}`,
		`{"hook_event_name":"Notification"}`,
	} {
		if _, err := ParseClaudeHook([]byte(in)); !errors.Is(err, ErrNotTurnEvent) {
			t.Errorf("ParseClaudeHook(%s) = %v; want ErrNotTurnEvent", in, err)
		}
	}
}

// TestRowStaysBounded: neither a long-lived worker nor a feed that never takes
// a write grows the roster row without end, and the newest entries stay.
func TestRowStaysBounded(t *testing.T) {
	dir := t.TempDir()
	r := FileRoster{Dir: dir}
	if err := r.Put(Worker{Name: "w1", Harness: HarnessClaude}); err != nil {
		t.Fatal(err)
	}
	kinds := []string{"done", "idle"}
	i := 0
	svc := &Service{Box: Mailbox{Dir: dir}, Roster: r, Transition: func(_, _ Worker) string { return kinds[i%2] }}
	last := ""
	for ; i < maxReported+5; i++ {
		last = fmt.Sprintf("%012x", i)
		if _, err := svc.ApplyEvent(t.Context(), Event{Worker: "w1", State: StateIdle, Report: last}); err != nil {
			t.Fatal(err)
		}
	}
	w, err := r.Get("w1")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(w.Reported); n != maxReported || w.Reported[n-1] != last {
		t.Errorf("Reported = %q, want the newest %d", w.Reported, maxReported)
	}
	if len(w.Owed) != 2 || w.Owed[0].Kind != "idle" || w.Owed[1].Kind != "done" {
		t.Errorf("Owed = %+v, want one idle then one done", w.Owed)
	}
}

func TestReportMarker(t *testing.T) {
	const m = "0123456789ab"
	for text, want := range map[string]string{
		"All done.\n\nREPORT " + m + ": fixed it on feat/x":                  m,
		"**REPORT " + m + ":** fixed it":                                     m,
		"REPORT aaaaaaaaaaaa: old\n\nREPORT " + m + ": new":                  m,
		"Done.\r\n \r\nREPORT " + m + ": fixed\r\nit all\r\n":                m,
		"Tests pass.\nREPORT " + m + ": fixed it\n\n":                        m,
		"REPORT aaaaaaaaaaaa: old\nREPORT " + m + ": new":                    m,
		"The brief asks for:\n\nREPORT " + m + ": summary\n\nI am not done.": "",
		"The brief asks for:\nREPORT " + m + ": summary\nI am not done.":     "",
		"": "",
		"I will end with the word REPORT and the code " + m + ", then:": "",
		"see REPORT " + m + ": mid-line":                                "",
		"REPORT 0123: short":                                            "",
	} {
		for _, key := range []string{"last_assistant_message", "last-assistant-message"} {
			data, err := json.Marshal(map[string]string{key: text})
			if err != nil {
				t.Fatal(err)
			}
			if got := ReportMarker(data); got != want {
				t.Errorf("ReportMarker(%s) = %q, want %q", data, got, want)
			}
		}
	}
	if got := ReportMarker([]byte("not json")); got != "" {
		t.Errorf("ReportMarker of a bad payload = %q", got)
	}
}

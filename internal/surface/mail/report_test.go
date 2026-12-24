package mail

import (
	"encoding/json"
	"errors"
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

func TestReportMarker(t *testing.T) {
	const m = "0123456789ab"
	for text, want := range map[string]string{
		"All done.\n\nREPORT " + m + ": fixed it on feat/x": m,
		"**REPORT " + m + ":** fixed it":                    m,
		"REPORT aaaaaaaaaaaa: old\nREPORT " + m + ": new":   m,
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

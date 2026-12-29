// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/sessions"
)

type unsafeRune struct {
	name string
	r    rune
}

var invisibleFormatting = []unsafeRune{
	{name: "LINE SEPARATOR", r: 0x2028},
	{name: "PARAGRAPH SEPARATOR", r: 0x2029},
	{name: "ZERO WIDTH SPACE", r: 0x200b},
	{name: "SOFT HYPHEN", r: 0x00ad},
	{name: "WORD JOINER", r: 0x2060},
}

type humanSink struct {
	name   string
	render func(t *testing.T, value string) string
}

func sessionsHumanSinks() []humanSink {
	return []humanSink{
		{
			name: "sessions-search-text-row",
			render: func(t *testing.T, value string) string {
				t.Helper()
				var out bytes.Buffer
				hit := sessions.SearchHit{
					Path: value, Title: value, Type: value,
					Project: value, Machine: value, Snippet: value,
				}
				if err := printSearchHits(&out, []sessions.SearchHit{hit}); err != nil {
					t.Fatalf("printSearchHits: %v", err)
				}
				return out.String()
			},
		},
		{
			name: "sessions-last-human-header",
			render: func(t *testing.T, value string) string {
				t.Helper()
				summary := &sessions.SessionSummary{
					SessionID: value, Project: value, GitBranch: value,
				}
				out, _ := renderCmd(t, func(cmd *cobra.Command) error {
					return printLastSession(cmd, "repo", summary, false)
				})
				return out
			},
		},
	}
}

func assertValueQuoted(t *testing.T, sink, got string, r rune) {
	t.Helper()
	if strings.Contains(got, "before"+string(r)+"after") {
		t.Fatalf("%s passed %U through to the terminal inside the value: %q", sink, r, got)
	}
	if r != '\t' && r != '\n' && r != '\r' && strings.ContainsRune(got, r) {
		t.Fatalf("%s passed %U through to the terminal: %q", sink, r, got)
	}
}

func TestSessionsHumanSinks_QuoteInvisibleFormatting(t *testing.T) {
	for _, sink := range sessionsHumanSinks() {
		for _, tt := range invisibleFormatting {
			t.Run(sink.name+"/"+tt.name, func(t *testing.T) {
				got := sink.render(t, "before"+string(tt.r)+"after")
				assertValueQuoted(t, sink.name, got, tt.r)
				if !strings.Contains(got, "before") || !strings.Contains(got, "after") {
					t.Fatalf("%s dropped the surrounding text: %q", sink.name, got)
				}
			})
		}
	}
}

func TestSessionsHumanSinks_QuoteEveryUnsafeRuneClass(t *testing.T) {
	classes := []unsafeRune{
		{name: "ESC", r: 0x1b},
		{name: "CSI-C1", r: 0x9b},
		{name: "DEL", r: 0x7f},
		{name: "RIGHT-TO-LEFT-OVERRIDE", r: 0x202e},
		{name: "TAB", r: 0x09},
		{name: "LINE-FEED", r: 0x0a},
	}
	for _, sink := range sessionsHumanSinks() {
		for _, tt := range classes {
			t.Run(sink.name+"/"+tt.name, func(t *testing.T) {
				assertValueQuoted(t, sink.name, sink.render(t, "before"+string(tt.r)+"after"), tt.r)
			})
		}
	}
}

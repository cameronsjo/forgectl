//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// The remedy for a full log is to move it aside. A desk ui left open then
// drops the old log's asks and follows the new one.
func TestDeskAsksFollowsAReplacedLog(t *testing.T) {
	for name, replace := range map[string]func(t *testing.T, s *ask.Store, m *deskAsksModel){
		"seen while it is gone": func(t *testing.T, s *ask.Store, m *deskAsksModel) {
			if err := m.readLog(); err != nil || len(m.items) != 0 {
				t.Fatalf("with no log: %d items, %v", len(m.items), err)
			}
			if _, err := s.Add(ask.Ask{Title: "new", Bucket: ask.BucketNow}); err != nil {
				t.Fatal(err)
			}
		},
		"new one is longer": func(t *testing.T, s *ask.Store, _ *deskAsksModel) {
			if _, err := s.Add(ask.Ask{Title: "new", Steps: strings.Repeat("x", 4000), Bucket: ask.BucketNow}); err != nil {
				t.Fatal(err)
			}
		},
		"seen once a new one is there": func(t *testing.T, s *ask.Store, _ *deskAsksModel) {
			if _, err := s.Add(ask.Ask{Title: "new", Bucket: ask.BucketNow}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := ask.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, title := range []string{"old one", "old two"} {
				if _, err := s.Add(ask.Ask{Title: title, Bucket: ask.BucketNow}); err != nil {
					t.Fatal(err)
				}
			}
			m := newDeskAsksModel(context.Background(), DeskAsksOptions{Store: s, Theme: theme.Default()})
			if err := m.readLog(); err != nil || len(m.items) != 2 {
				t.Fatalf("first read: %d items, %v", len(m.items), err)
			}
			if err := os.Rename(s.LogPath(), s.LogPath()+".old"); err != nil {
				t.Fatal(err)
			}
			replace(t, s, &m)
			if err := m.readLog(); err != nil {
				t.Fatalf("read after the log was replaced: %v", err)
			}
			if len(m.items) != 1 || m.items[0].Ask.Title != "new" {
				t.Fatalf("items = %+v, want only the new log's ask", m.items)
			}
		})
	}
}

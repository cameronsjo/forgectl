package resume

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
)

// TestLastReplMode covers which transcript lines count as the session's Code
// Mode record and which one wins. The record shape is the one Claude Code
// 2.1.337 writes for `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1`.
func TestLastReplMode(t *testing.T) {
	on := `{"type":"repl-mode","replMode":true,"sessionId":"` + testSID + `"}`
	off := `{"type":"repl-mode","replMode":false,"sessionId":"` + testSID + `"}`
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"empty transcript", nil, false},
		{"ordinary session", []string{`{"type":"user","message":{"content":"hi"}}`, `{"type":"permission-mode","permissionMode":"plan"}`}, false},
		{"started in code mode", []string{on, `{"type":"user","message":{"content":"hi"}}`, on}, true},
		{"left code mode", []string{on, off}, false},
		{"turned on later", []string{off, on}, true},
		{"typedEvents field tolerated", []string{`{"type":"repl-mode","replMode":true,"typedEvents":true,"sessionId":"` + testSID + `"}`}, true},
		{"another session's record ignored", []string{`{"type":"repl-mode","replMode":true,"sessionId":"bbbbbbbb-0000-0000-0000-000000000002"}`}, false},
		{"record without a session id ignored", []string{`{"type":"repl-mode","replMode":true}`}, false},
		{"non-boolean value ignored", []string{on, `{"type":"repl-mode","replMode":"false","sessionId":"` + testSID + `"}`}, true},
		{"quoted text in a body ignored", []string{`{"type":"user","message":{"content":"{\"type\":\"repl-mode\",\"replMode\":true}"},"sessionId":"` + testSID + `"}`}, false},
		{"malformed line skipped", []string{on, `{"type":"repl-mode","replMode":`}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Join(tc.lines, "\n")
			if body != "" {
				body += "\n"
			}
			if got := lastModes(strings.NewReader(body), testSID).CodeMode; got != tc.want {
				t.Errorf("lastModes(...).CodeMode = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestReadModes_CodeMode checks ReadModes reads Code Mode from the
// transcript the permission mode comes from, in the same pass, and is false
// with no transcript.
func TestReadModes_CodeMode(t *testing.T) {
	root := t.TempDir()
	p := Paths{ClaudeHome: filepath.Join(root, ".claude"), StoreDir: filepath.Join(root, "store")}
	cwd := filepath.Join(root, "repo")
	d := filepath.Join(p.projectsDir(), claudeproject.Slug(cwd))
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"repl-mode","replMode":true,"sessionId":"` + testSID + `"}` + "\n" +
		`{"type":"permission-mode","permissionMode":"acceptEdits"}` + "\n"
	if err := os.WriteFile(filepath.Join(d, testSID+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadModes(p, testSID, cwd); !got.CodeMode || got.PermissionMode != "acceptEdits" {
		t.Errorf("ReadModes = %+v, want Code Mode on and acceptEdits", got)
	}
	if got := ReadModes(p, "cccccccc-0000-0000-0000-000000000003", cwd); got != (Modes{}) {
		t.Errorf("ReadModes = %+v with no transcript, want zero", got)
	}
	if got := ReadModes(p, "", cwd); got != (Modes{}) {
		t.Errorf("ReadModes = %+v with no id, want zero", got)
	}
}

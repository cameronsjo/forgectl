package ready

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// untouchedQuestions are the captured screens that show a question nobody has
// started to answer. Every other capture must be refused.
var untouchedQuestions = map[string]bool{
	"claude-question":                  true,
	"claude-question-free-text":        true,
	"claude-question-tabs":             true,
	"claude-question-multi-select":     true,
	"claude-question-multi-free-text":  true,
	"claude-question-multi-submit-row": true,
}

// TestUntouchedQuestionOverEveryCapture runs the recognizer over every
// captured screen, so a permission, trust, plan or MCP dialog, a menu, a
// draft answer and a plain prompt are all refused, and a capture added later
// is covered without being listed here.
func TestUntouchedQuestionOverEveryCapture(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.screen"))
	if err != nil || len(files) < len(untouchedQuestions) {
		t.Fatalf("captures: %v, %v", files, err)
	}
	seen := 0
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".screen")
		b, err := os.ReadFile(f) //nolint:gosec // G304: a fixture this test globbed
		if err != nil {
			t.Fatal(err)
		}
		reason, ok := UntouchedQuestion("claude", string(b))
		if ok != untouchedQuestions[name] {
			t.Errorf("%s: ok = %v (%s), want %v", name, ok, reason, untouchedQuestions[name])
		}
		if !ok && reason == "" {
			t.Errorf("%s: refused with no reason", name)
		}
		if ok {
			seen++
		}
	}
	if seen != len(untouchedQuestions) {
		t.Errorf("%d captures recognized, want %d", seen, len(untouchedQuestions))
	}
}

func TestUntouchedQuestionRefusals(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "claude-question.screen"))
	if err != nil {
		t.Fatal(err)
	}
	question := strings.TrimRight(string(b), "\n")
	for name, tc := range map[string]struct{ harness, text string }{
		"empty":                  {"claude", ""},
		"another harness":        {"codex", question},
		"rows under the footer":  {"claude", question + "\n Do you want to proceed?\n ❯ 1. Yes\n\n esc to cancel · tab to amend"},
		"question in scrollback": {"claude", question + "\n" + strings.Repeat("─", 40) + "\n❯ \n" + strings.Repeat("─", 40)},
		"no Ask header":          {"claude", strings.Replace(question, "  Ask · Cache", " Bash command", 1)},
		"no rule above":          {"claude", question[strings.Index(question, "  Ask · Cache"):]},
		"draft beside option 1":  {"claude", strings.Replace(question, "Type something else", "use tmpfs", 1)},
		"option 1 hidden":        {"claude", strings.Replace(question, "  ❯ 1. Local disk\n       Fast, per machine\n", "", 1)},
		"count of hidden rows":   {"claude", strings.Replace(question, "  ↑/↓ to nav", "  +1 more option\n  ↑/↓ to nav", 1)},
		"permission footer":      {"claude", strings.Replace(question, "  ↑/↓ to navigate · enter to select · esc to cancel", " tab to amend · esc to cancel", 1)},
	} {
		if reason, ok := UntouchedQuestion(tc.harness, tc.text); ok || reason == "" {
			t.Errorf("%s: ok = %v, reason %q, want a refusal", name, ok, reason)
		}
	}
	if reason, ok := UntouchedQuestion("claude", question+"  \n\n"); !ok {
		t.Errorf("trailing blanks: refused: %s", reason)
	}
}

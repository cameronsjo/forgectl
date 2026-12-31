package claudeproject

import "testing"

// TestSlug pins the project-directory encoding against the real names
// observed on disk.
func TestSlug(t *testing.T) {
	cases := map[string]string{
		"/Users/cameron/Projects/claude-configurations/forgectl": "-Users-cameron-Projects-claude-configurations-forgectl",
		"/Users/cameron/.dotfiles":                               "-Users-cameron--dotfiles",
		"/private/tmp/drill-396-proj":                            "-private-tmp-drill-396-proj",
		"/Users/c/Projects/forgectl/.claude/worktrees/fix_it":    "-Users-c-Projects-forgectl--claude-worktrees-fix-it",
	}
	for dir, want := range cases {
		if got := Slug(dir); got != want {
			t.Errorf("Slug(%q) = %q, want %q", dir, got, want)
		}
	}
}

// TestSlugCountsUTF16CodeUnits pins the encoding of characters outside [A-Za-z0-9]
// that are not ASCII. Claude Code replaces per UTF-16 code unit, so a
// character outside the Basic Multilingual Plane (a surrogate pair) becomes
// two dashes and a BMP character becomes one (forgectl#1708).
func TestSlugCountsUTF16CodeUnits(t *testing.T) {
	cases := map[string]string{
		"/Users/x/\U0001F600proj": "-Users-x---proj",
		"/Users/x/caf\u00e9":      "-Users-x-caf-",
		"/Users/x/\u65e5\u672c":   "-Users-x---",
	}
	for dir, want := range cases {
		if got := Slug(dir); got != want {
			t.Errorf("Slug(%q) = %q, want %q", dir, got, want)
		}
	}
}

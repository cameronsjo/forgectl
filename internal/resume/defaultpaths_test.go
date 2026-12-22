package resume

import (
	"path/filepath"
	"runtime"
	"testing"
)

// TestDefaultPaths_HonorsClaudeConfigDir pins forgectl#1703: Claude Code keeps
// history.jsonl, projects/, sessions/ and tasks/ under $CLAUDE_CONFIG_DIR when
// it is set, so resume must read there, not ~/.claude.
func TestDefaultPaths_HonorsClaudeConfigDir(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("os.UserHomeDir reads a different variable here")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	t.Run("set", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "claude-work")
		t.Setenv("CLAUDE_CONFIG_DIR", dir)
		p, err := DefaultPaths()
		if err != nil {
			t.Fatalf("DefaultPaths: %v", err)
		}
		if p.ClaudeHome != dir {
			t.Errorf("ClaudeHome = %q, want $CLAUDE_CONFIG_DIR %q", p.ClaudeHome, dir)
		}
	})
	t.Run("unset", func(t *testing.T) {
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		p, err := DefaultPaths()
		if err != nil {
			t.Fatalf("DefaultPaths: %v", err)
		}
		if want := filepath.Join(home, ".claude"); p.ClaudeHome != want {
			t.Errorf("ClaudeHome = %q, want %q", p.ClaudeHome, want)
		}
	})
}

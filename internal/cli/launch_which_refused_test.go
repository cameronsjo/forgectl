package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestIntegration_LaunchWhich_ShowsARefusedMatch pins forgectl#1571 item 5: a
// project block refused for a symlink inside a repository was only a log
// warning, so `launch which --json` showed the fallback posture with no hint
// that a block had been meant to apply.
func TestIntegration_LaunchWhich_ShowsARefusedMatch(t *testing.T) {
	h := newHarness(t)
	repo := filepath.Join(h.cwd, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(repo, "scratch")
	if err := os.Symlink("..", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	body := fmt.Sprintf("[launch.defaults]\nmodel = \"opus\"\n\n[[launch.project]]\nmatch = %q\nmodel = \"sonnet\"\n", link)
	if err := os.WriteFile(childConfigPath(h.base), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	type refusedDoc struct {
		Model          string `json:"model"`
		RefusedMatches []struct {
			Match    string `json:"match"`
			Symlink  string `json:"symlink"`
			Worktree string `json:"worktree"`
		} `json:"refused_matches"`
	}
	stdout, _ := h.run(t, "which", "--json")
	var doc refusedDoc
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, stdout)
	}
	if doc.Model != "opus" {
		t.Fatalf("model = %q; the refused block applied", doc.Model)
	}
	if len(doc.RefusedMatches) != 1 {
		t.Fatalf("refused_matches = %+v, want the one refused block\n%s", doc.RefusedMatches, stdout)
	}
	if r := doc.RefusedMatches[0]; r.Match != link || r.Symlink != link || r.Worktree != repo {
		t.Errorf("refused_matches[0] = %+v, want match and symlink %s in worktree %s", r, link, repo)
	}
	if human, _ := h.run(t, "which"); !strings.Contains(human, "refused") || !strings.Contains(human, link) {
		t.Errorf("launch which does not show the refused block:\n%s", human)
	}

	// From a directory the block could not cover, there is nothing to report.
	h.cwd = t.TempDir()
	if stdout, _ := h.run(t, "which", "--json"); strings.Contains(stdout, "refused_matches") {
		t.Errorf("a block that could never apply here is reported:\n%s", stdout)
	}
}

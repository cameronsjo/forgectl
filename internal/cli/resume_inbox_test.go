package cli

import (
	"slices"
	"strings"
	"testing"
)

// TestResumeSession_StripsTheLaunchersInbox: a session `forgectl resume` starts
// from a Claude shell must not inherit that shell's inbox, or surface send in
// it would resolve as the coordinator. TestLaunchExec_StripsTheLaunchersInbox
// covers launch; dropping withoutClaudeInbox from resumeSession left it green
// (forgectl#1193).
func TestResumeSession_StripsTheLaunchersInbox(t *testing.T) {
	fakeClaudeBin(t)
	pinResumePaths(t)
	pinCwd(t)
	t.Setenv("CLAUDE_CODE_MESSAGING_SOCKET", "/tmp/claude/inbox.sock")
	t.Setenv("CLAUDE_CODE_MESSAGING_TOKEN", "secret")
	t.Setenv("RESUME_INBOX_CONTROL", "kept")
	var env []string
	prev := execHarness
	execHarness = func(_, _ string, _, e []string) error {
		env = e
		return nil
	}
	t.Cleanup(func() { execHarness = prev })

	cmd, _, _ := newTestCmd()
	if err := resumeSession(cmd, usageResumeConfig(false), nil, deadSession(t), false, false); err != nil {
		t.Fatalf("resumeSession: %v", err)
	}
	if !slices.Contains(env, "RESUME_INBOX_CONTROL=kept") {
		t.Fatal("the exec seam did not see this process's environment")
	}
	for _, entry := range env {
		if key, _, _ := strings.Cut(entry, "="); slices.Contains(claudeMessagingEnv, key) {
			t.Errorf("%s reached the resumed session", key)
		}
	}
}

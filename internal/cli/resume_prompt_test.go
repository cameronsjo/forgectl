package cli

import (
	"strings"
	"testing"
)

// TestSplitResumeArgs pins the argv shape of `resume [filter] [-- prompt]`:
// at most one filter before the dash, at most one prompt after it, and a
// prompt never mistaken for a filter.
func TestSplitResumeArgs(t *testing.T) {
	cases := []struct {
		name                string
		args                []string
		dash                int
		filter, prompt, err string
	}{
		{name: "nothing", args: nil, dash: -1},
		{name: "filter only", args: []string{"forgectl"}, dash: -1, filter: "forgectl"},
		{name: "two filters", args: []string{"a", "b"}, dash: -1, err: "at most one filter"},
		{name: "filter and prompt", args: []string{"abc", "say hi"}, dash: 1, filter: "abc", prompt: "say hi"},
		{name: "prompt only", args: []string{"say hi"}, dash: 0, prompt: "say hi"},
		{name: "dash with nothing after", args: []string{"abc"}, dash: 1, filter: "abc"},
		{name: "prompt starting with a dash", args: []string{"abc", "--not-a-flag"}, dash: 1, filter: "abc", prompt: "--not-a-flag"},
		{name: "multi-line prompt", args: []string{"abc", "line one\nline two"}, dash: 1, filter: "abc", prompt: "line one\nline two"},
		{name: "two words after the dash", args: []string{"abc", "say", "hi"}, dash: 1, err: "one argument"},
		{name: "two filters before the dash", args: []string{"a", "b", "hi"}, dash: 2, err: "at most one filter"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filter, prompt, err := splitResumeArgs(tc.args, tc.dash)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want one containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if filter != tc.filter || prompt != tc.prompt {
				t.Errorf("got filter %q prompt %q, want %q %q", filter, prompt, tc.filter, tc.prompt)
			}
		})
	}
}

// TestResumeSession_DryRunCarriesThePrompt pins where the prompt lands in
// claude's argv: last, behind its own "--", so a prompt starting with "-" is
// never read as a flag and --add-dir (variadic) cannot swallow it.
func TestResumeSession_DryRunCarriesThePrompt(t *testing.T) {
	fakeClaudeBin(t)
	pinResumePaths(t)
	pinCwd(t)

	execLine := func(t *testing.T, prompt string) string {
		t.Helper()
		cmd, out, _ := newTestCmd()
		if err := resumeSessionWith(cmd, usageResumeConfig(false), nil, deadSession(t), resumeFlags{fork: true, dryRun: true, prompt: prompt}); err != nil {
			t.Fatalf("dry run failed: %v", err)
		}
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(line, "exec ") {
				return line
			}
		}
		t.Fatalf("no exec line in %q", out.String())
		return ""
	}

	if line := execLine(t, ""); strings.Contains(line, " -- ") {
		t.Errorf("no prompt, yet the exec line has an end-of-options dash: %q", line)
	}
	line := execLine(t, "-x check the pin drift")
	if !strings.HasSuffix(line, "--fork-session -- -x check the pin drift") {
		t.Errorf("exec line = %q, want it to end with --fork-session -- <prompt>", line)
	}
	// execLine splits the output on newlines, so a raw newline in the prompt
	// would cut the exec line short: the second half must still be on it.
	if line := execLine(t, "one\ntwo"); !strings.HasSuffix(line, "two") || !strings.Contains(line, "one") {
		t.Errorf("a multi-line prompt broke the exec line: %q", line)
	}
}

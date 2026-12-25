package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
)

// TestSplitResumeArgs pins the argv shape of `resume [filter...] [-- prompt]`:
// any number of filters before the dash, at most one prompt after it and only
// with one filter, and a prompt never mistaken for a filter.
func TestSplitResumeArgs(t *testing.T) {
	cases := []struct {
		name                string
		args                []string
		dash                int
		filter, prompt, err string // filter is the filters joined with "|"
	}{
		{name: "nothing", args: nil, dash: -1},
		{name: "filter only", args: []string{"forgectl"}, dash: -1, filter: "forgectl"},
		{name: "two filters", args: []string{"a", "b"}, dash: -1, filter: "a|b"},
		{name: "an empty filter is no filter", args: []string{""}, dash: -1},
		{name: "an empty filter among several", args: []string{"a", ""}, dash: -1, err: "empty"},
		{name: "filter and prompt", args: []string{"abc", "say hi"}, dash: 1, filter: "abc", prompt: "say hi"},
		{name: "prompt with no filter", args: []string{"say hi"}, dash: 0, err: "needs a filter"},
		{name: "empty prompt is no prompt", args: []string{"abc", ""}, dash: 1, filter: "abc"},
		{name: "a flag after the dash", args: []string{"abc", "p", "--fork"}, dash: 1, err: "put flags before --"},
		{name: "dash with nothing after", args: []string{"abc"}, dash: 1, filter: "abc"},
		{name: "prompt starting with a dash", args: []string{"abc", "--not-a-flag"}, dash: 1, filter: "abc", prompt: "--not-a-flag"},
		{name: "multi-line prompt", args: []string{"abc", "line one\nline two"}, dash: 1, filter: "abc", prompt: "line one\nline two"},
		{name: "two words after the dash", args: []string{"abc", "say", "hi"}, dash: 1, err: "one argument"},
		{name: "two filters before the dash", args: []string{"a", "b", "hi"}, dash: 2, err: "one session"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filters, prompt, err := splitResumeArgs(tc.args, tc.dash)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want one containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			filter := strings.Join(filters, "|")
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
	// The prompt is one argv item, so the line quotes it as one: unquoted,
	// "-x check the pin drift" reads as four.
	line := execLine(t, "-x check the pin drift")
	if !strings.HasSuffix(line, "--fork-session -- '-x check the pin drift'") {
		t.Errorf("exec line = %q, want it to end with --fork-session -- '<prompt>'", line)
	}
	if line := execLine(t, "it's"); !strings.HasSuffix(line, ` -- 'it'\''s'`) {
		t.Errorf("a quote in the prompt is not shell-escaped: %q", line)
	}
	// execLine splits the output on newlines, so a raw newline in the prompt
	// would cut the exec line short: the second half must still be on it.
	if line := execLine(t, "one\ntwo"); !strings.HasSuffix(line, ` -- "one\ntwo"`) {
		t.Errorf("a multi-line prompt broke the exec line: %q", line)
	}
}

// A resume runs claude, so the model of a harness declared in config.toml must
// not reach it.
func TestResumeSession_DeclaredHarnessModelStaysOut(t *testing.T) {
	fakeClaudeBin(t)
	pinResumePaths(t)
	pinCwd(t)
	cfg := usageResumeConfig(false)
	cfg.Launch.Defaults.Harness, cfg.Launch.Defaults.Model = "mycli", "gemini-x"
	cfg.Launch.Harnesses = map[string]config.LaunchHarness{"mycli": {}}
	cmd, out, _ := newTestCmd()
	if err := resumeSessionWith(cmd, cfg, nil, deadSession(t), resumeFlags{dryRun: true}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "gemini-x") || !strings.Contains(got, "--model opus") {
		t.Errorf("claude was given the other harness's model:\n%s", got)
	}
}

// TestResumeCmd_WiresTheDashThroughCobra runs the real command, so Args and
// RunE must both read cobra's ArgsLenAtDash: a literal -1 in either would put
// the prompt in the filter slot and this test would fail.
func TestResumeCmd_WiresTheDashThroughCobra(t *testing.T) {
	fakeClaudeBin(t)
	pinResumePaths(t)
	pinCwd(t)
	only := resume.Session{
		ID: "aaaaaaaa-0000-0000-0000-00000000000f", Name: "lone-anvil",
		Repo: "cc", Branch: "main", Cwd: t.TempDir(), LastActive: time.Now(),
	}
	pinScan(t, only)
	pinTTY(t, false)

	cmd := newResumeCmd(module.Deps{})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"--dry-run", "--fork", "cc", "--", "-x hi there"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("resume --dry-run --fork cc -- <prompt> failed: %v (stderr %q)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "--fork-session -- '-x hi there'\n") {
		t.Errorf("stdout = %q, want the exec line to end with --fork-session -- <prompt>", out.String())
	}
}

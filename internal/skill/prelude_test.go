// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package skill

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// prelude returns the bash block in desk-script-output.md, the text a desk
// script pastes at its top.
func prelude(t *testing.T) string {
	t.Helper()
	text, err := Reference("desk-script-output.md")
	if err != nil {
		t.Fatal(err)
	}
	const open = "```bash\n# --- desk prelude"
	start := strings.Index(text, open)
	if start < 0 {
		t.Fatal("desk-script-output.md has no prelude block")
	}
	body := text[start+len("```bash\n"):]
	end := strings.Index(body, "\n```")
	if end < 0 {
		t.Fatal("the prelude block is not closed")
	}
	return body[:end+1]
}

type preludeRun struct {
	stdout, stderr string
	code           int
}

// runPrelude sources the prelude under `set -u` with the given locale and
// extra environment, then runs script.
func runPrelude(t *testing.T, lang, script string, env ...string) preludeRun {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	file := filepath.Join(t.TempDir(), "prelude.sh")
	if err := os.WriteFile(file, []byte(prelude(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bash, "-c", "set -u; . \"$1\"; "+script, "bash", file) //nolint:gosec // G204: a fixed test script
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "LANG=" + lang, "TERM=dumb"}, env...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	run := preludeRun{}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("bash: %v", err)
		}
		run.code = exit.ExitCode()
	}
	run.stdout, run.stderr = stdout.String(), stderr.String()
	return run
}

func TestPrelude_HelpersPrintTheirLines(t *testing.T) {
	for _, tc := range []struct {
		lang, step, info, quote, ok, fail string
	}{
		{"en_US.UTF-8", "━━ Step 1 of 3 · Read", "  · note", "      │ out", "  ✓ ok    good", "  ✗ FAIL  bad"},
		{"C", "== Step 1 of 3 - Read", "  - note", "      | out", "  + ok    good", "  x FAIL  bad"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			r := runPrelude(t, tc.lang, `step 1 3 Read; info note; quote echo out; ok good; kv key value; fail bad; warn careful`)
			if r.code != 0 {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			for _, want := range []string{"\n" + tc.step + "\n", tc.info + "\n", tc.quote + "\n", tc.ok + "\n", "  key                    value\n"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout missing %q:\n%s", want, r.stdout)
				}
			}
			for _, want := range []string{tc.fail + "\n", "  ! WARN  careful\n"} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, r.stderr)
				}
			}
			if tc.lang == "C" && strings.ContainsFunc(r.stdout+r.stderr, func(c rune) bool { return c > 127 }) {
				t.Errorf("non-ASCII output under LANG=C:\n%s%s", r.stdout, r.stderr)
			}
		})
	}
}

func TestPrelude_VerdictIgnoresCaseAndExitsOnce(t *testing.T) {
	for _, tc := range []struct {
		script, line string
		code         int
		usage        bool
	}{
		{`verdict PASS done`, "PASS  done", 0, false},
		{`verdict pass done`, "PASS  done", 0, false},
		{`verdict Fail broke`, "FAIL  broke", 1, false},
		{`verdict maybe hmm`, "FAIL  hmm", 1, true},
		{`verdict`, "FAIL  ", 1, true},
		{`die "no route"`, "FAIL  no route", 1, false},
	} {
		// set -e as well: a usage line must not end the run before the verdict.
		r := runPrelude(t, "C", "set -e; "+tc.script+"; echo after")
		if r.code != tc.code {
			t.Errorf("%s: exit %d, want %d", tc.script, r.code, tc.code)
		}
		if !strings.HasSuffix(r.stdout, "\n"+tc.line+"\n") {
			t.Errorf("%s: stdout %q, want it to end with %q", tc.script, r.stdout, tc.line)
		}
		if got := strings.Contains(r.stderr, "usage: verdict"); got != tc.usage {
			t.Errorf("%s: usage line printed = %v, want %v (stderr %q)", tc.script, got, tc.usage, r.stderr)
		}
	}
}

func TestPrelude_MissingArgumentsPrintUsage(t *testing.T) {
	for _, call := range []string{"step 1", "kv", "quote"} {
		r := runPrelude(t, "C", call+"; echo rc=$?")
		if !strings.Contains(r.stderr, "usage: "+strings.Fields(call)[0]+" ") {
			t.Errorf("%s: no usage line, stderr %q", call, r.stderr)
		}
		if r.stdout != "rc=2\n" {
			t.Errorf("%s: stdout %q, want rc=2 (and no set -u abort)", call, r.stdout)
		}
	}
}

// TestPrelude_MisuseUnderSetEEndsWithAVerdict pins forgectl#1552: under set -e
// a misused helper ends the run, so it must still end with one verdict line.
func TestPrelude_MisuseUnderSetEEndsWithAVerdict(t *testing.T) {
	for _, call := range []string{"step 1", "kv", "quote"} {
		name := strings.Fields(call)[0]
		r := runPrelude(t, "C", "set -e; ok before; "+call+"; echo after")
		if want := "\nFAIL  stopped early: " + name + " was called with too few arguments\n"; !strings.HasSuffix(r.stdout, want) || strings.Count(r.stdout, "FAIL") != 1 {
			t.Errorf("%s: stdout %q, want it to end with one %q", call, r.stdout, want)
		}
		if r.code != 1 || strings.Contains(r.stdout, "after") {
			t.Errorf("%s: exit %d, stdout %q, want the run to stop with exit 1", call, r.code, r.stdout)
		}
		if !strings.Contains(r.stderr, "usage: "+name+" ") {
			t.Errorf("%s: no usage line, stderr %q", call, r.stderr)
		}
	}
}

// A misuse that set -e would not have ended the run for still does not: the
// script reaches its own verdict, and prints only that one.
func TestPrelude_HandledMisuseKeepsTheScriptsOwnVerdict(t *testing.T) {
	for _, script := range []string{
		`kv || echo handled; verdict PASS d`,
		`if ! step 1; then echo handled; fi; verdict PASS d`,
		`f() { kv; echo in-f; }; f || echo handled; verdict PASS d`,
		`kv | cat; verdict PASS d`,
		`(kv) || echo handled; verdict PASS d`,
	} {
		r := runPrelude(t, "C", "set -e; "+script)
		if r.code != 0 || strings.Contains(r.stdout, "FAIL") || !strings.HasSuffix(r.stdout, "\nPASS  d\n") {
			t.Errorf("%s: exit %d, stdout %q, want one PASS verdict", script, r.code, r.stdout)
		}
	}
	r := runPrelude(t, "C", `set -e; quote || die "what failed"`)
	if r.code != 1 || r.stdout != "\nFAIL  what failed\n" {
		t.Errorf("quote || die: exit %d, stdout %q, want the script's own FAIL line", r.code, r.stdout)
	}
}

func TestPrelude_QuoteKeepsExitCodeAndDropsControlBytes(t *testing.T) {
	r := runPrelude(t, "C", `quote sh -c 'printf "a\033]52;c;aGk=\007b\tc\r\n"; exit 3'; echo rc=$?`)
	if want := "      | a]52;c;aGk=b\tc\nrc=3\n"; r.stdout != want {
		t.Errorf("stdout %q, want %q", r.stdout, want)
	}
}

// TestPrelude_QuoteSplitsRedrawsOnCarriageReturn pins forgectl#1552: a lone
// carriage return (a progress bar redrawing its line) starts a new line, and
// one that ends a line (CRLF output) is dropped, never joined into one line.
func TestPrelude_QuoteSplitsRedrawsOnCarriageReturn(t *testing.T) {
	r := runPrelude(t, "C", `quote printf '10%%\r50%%\r100%%\r\ndone\r\n'`)
	if want := "      | 10%\n      | 50%\n      | 100%\n      | done\n"; r.stdout != want {
		t.Errorf("stdout %q, want %q", r.stdout, want)
	}
	// CR CR LF: every carriage return at a line's end goes, so no blank
	// quoted line appears.
	r = runPrelude(t, "C", `quote printf 'a\r\r\nb\n'`)
	if want := "      | a\n      | b\n"; r.stdout != want {
		t.Errorf("CR CR LF: stdout %q, want %q", r.stdout, want)
	}
}

func TestPrelude_ColorFollowsNoColorAndDeskColor(t *testing.T) {
	if r := runPrelude(t, "C", `ok x`, "DESK_COLOR=1"); !strings.Contains(r.stdout, "\033[32m") {
		t.Errorf("DESK_COLOR=1 should force color, got %q", r.stdout)
	}
	if r := runPrelude(t, "C", `ok x`, "DESK_COLOR=1", "NO_COLOR=1"); strings.Contains(r.stdout, "\033") {
		t.Errorf("NO_COLOR must win, got %q", r.stdout)
	}
}

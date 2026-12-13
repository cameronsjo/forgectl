//go:build unix

package desk

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTTYStdinLines(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		want         []int
	}{
		{"redirect on a command", "set -e\nbun run login < /dev/tty\n", []int{2}},
		{"no space", "bun login </dev/tty", []int{1}},
		{"explicit fd 0", "bun login 0</dev/tty", []int{1}},
		{"read-write open", "bun login <>/dev/tty", []int{1}},
		{"quoted target", `bun login < "/dev/tty"`, []int{1}},
		{"redirect before the command", "</dev/tty bun login", []int{1}},
		{"exec for the whole script", "exec < /dev/tty", []int{1}},
		{"after an assignment", "A=1 bun login < /dev/tty", []int{1}},
		{"with other redirects", "bun login 2>/dev/null </dev/tty >out", []int{1}},
		{"both outputs redirected first", "bun login &>out </dev/tty", []int{1}},
		{"in a substitution", "x=$(bun login < /dev/tty)", []int{1}},
		{"in a condition", "if ! bun login < /dev/tty; then exit 1; fi", []int{1}},
		{"on a loop", "while true; do\n  bun x\ndone < /dev/tty", []int{3}},
		{"on a group", "( bun x ) < /dev/tty", []int{1}},
		{"continued line", "bun login \\\n  --web \\\n  < /dev/tty", []int{3}},
		{"each line once", "a </dev/tty; b </dev/tty\nc </dev/tty", []int{1, 2}},
		{"after a here-document", "cat <<EOF\nit's\nEOF\nbun x </dev/tty", []int{4}},
		{"after a multi-line string", "echo 'a\nb'\nbun x </dev/tty", []int{3}},
		{"after an ANSI-C string", `echo $'it\'s'; bun x </dev/tty`, []int{1}},
		{"after a shift", "x=$((1 << 3))\nbun x </dev/tty", []int{2}},
		{"after a here-string", "cat <<<hi\nbun x </dev/tty", []int{2}},
		{"after a parameter length", "echo ${#x} $#\nbun x </dev/tty", []int{2}},

		{"in a quoted substitution", `x="$(bun login < /dev/tty)"`, []int{1}},
		{"outer and inner, in order", "a </dev/tty \"$(\nb </dev/tty)\"", []int{1, 2}},
		{"after nested quotes", "m=\"$(echo \"don't\")\"\nbun x </dev/tty", []int{2}},
		{"after a quoted here-document", "m=\"$(cat <<'EOF'\nit's \"\nEOF\n)\"\nbun x </dev/tty", []int{5}},
		{"after a subshell in a substitution", "m=\"$( (a); b \"'\" )\"\nbun x </dev/tty", []int{2}},
		{"on a function call after its body", "f() { bun x; }; f </dev/tty", []int{1}},

		{"presence check", ": < /dev/tty", nil},
		{"presence check in a function", "have_tty() { </dev/tty; } 2>/dev/null", nil},
		{"presence check after an assignment", "LC_ALL=C : </dev/tty", nil},
		{"text in nested quotes", `echo "$(echo "run: bun login < /dev/tty now")"`, nil},
		{"unclosed substitution", `echo "$(echo "`, nil},
		{"presence check, quiet", "{ : </dev/tty; } 2>/dev/null || exit 1", nil},
		{"presence check in a subshell", "( : < /dev/tty ) 2>/dev/null", nil},
		{"presence check in a condition", "if ! : < /dev/tty; then exit 1; fi", nil},
		{"presence check in a case", "case $x in\ny) : < /dev/tty ;;\nesac", nil},
		{"true as the check", "true < /dev/tty", nil},
		{"no command", "< /dev/tty", nil},
		{"comment", "# bun login < /dev/tty", nil},
		{"trailing comment", "bun login # not < /dev/tty", nil},
		{"single-quoted text", "echo 'bun login < /dev/tty'", nil},
		{"double-quoted text", `echo "say \" bun login < /dev/tty"`, nil},
		{"here-document body", "cat <<'EOF'\nbun login < /dev/tty\nEOF\n", nil},
		{"tab-stripped here-document", "cat <<-EOF\n\tbun login < /dev/tty\n\tEOF\n", nil},
		{"another fd", "exec 3</dev/tty", nil},
		{"a named fd", "exec {tty}</dev/tty", nil},
		{"output", "echo hi >/dev/tty", nil},
		{"another file", "bun x < /dev/ttys001", nil},
		{"an argument", "stty -f /dev/tty", nil},
		{"unfinished", "bun x <", nil},
		{"unfinished escape", `bun x \`, nil},
		{"unclosed arithmetic", "echo $((1 < /dev/tty", nil},
		{"unclosed quote", "echo 'a < /dev/tty\n", nil},
		{"empty", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ttyStdinLines(tc.script); !slices.Equal(got, tc.want) {
				t.Errorf("ttyStdinLines(%q) = %v, want %v", tc.script, got, tc.want)
			}
		})
	}
}

// A script at the 1 MiB cap that nests substitutions all the way down is read
// in one pass; copying the text at each level took minutes.
func TestTTYStdinLinesDeepNesting(t *testing.T) {
	const unit = "\"$("
	start := time.Now()
	if got := ttyStdinLines(strings.Repeat(unit, maxItemBytes/len(unit))); len(got) != 0 {
		t.Errorf("lines = %v, want none", got)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("scan took %v", took)
	}
}

// The warning never refuses the item or touches its bytes, and the line it
// names is the caller's own, before the header lines are inserted.
func TestAddWarnsOnTTYStdinRedirect(t *testing.T) {
	const want = "line 2 redirects stdin from /dev/tty, but a TTY item already has a terminal on stdin; drop the redirect unless a pipe, a loop's input or exec replaced stdin there"
	for _, tc := range []struct {
		name, body string
		tty        bool
		warns      bool
	}{
		{"redirect on a command", "#!/bin/bash\nbun login < /dev/tty\n", true, true},
		{"TTY line in the file", "# TTY: yes\nbun login < /dev/tty\n", false, true},
		{"presence check", "#!/bin/bash\n: < /dev/tty\nbun login\n", true, false},
		{"not a TTY item", "#!/bin/bash\nbun login < /dev/tty\n", false, false},
		{"commented line", "#!/bin/bash\n# bun login < /dev/tty\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openDesk(t)
			src := filepath.Join(t.TempDir(), "login.sh")
			writeFile(t, src, tc.body, 0o600)
			h := Headers{What: "log in", Why: "it asks", TTY: tc.tty}
			a, _, err := d.AddWith(src, h, true)
			if err != nil {
				t.Fatalf("AddWith: %v", err)
			}
			if !tc.warns && len(a.Warnings) != 0 {
				t.Errorf("warnings = %q, want none", a.Warnings)
			}
			if tc.warns && (len(a.Warnings) != 1 || !strings.HasPrefix(a.Warnings[0], want)) {
				t.Errorf("warnings = %q, want one starting %q", a.Warnings, want)
			}
			body, err := insertHeaders([]byte(tc.body), KindScript, h)
			if err != nil {
				t.Fatal(err)
			}
			queued, err := os.ReadFile(a.Path)
			if err != nil {
				t.Fatal(err)
			}
			if string(queued) != string(body) || a.SHA256 != SHA256Hex(body) {
				t.Errorf("queued %q sha256 %s, want %q unchanged by the warning", queued, a.SHA256, body)
			}
			again, duplicate, err := d.AddWith(src, h, true)
			if err != nil || !duplicate || !slices.Equal(again.Warnings, a.Warnings) {
				t.Errorf("retry = %+v duplicate %v err %v, want the same warnings", again, duplicate, err)
			}
		})
	}
}

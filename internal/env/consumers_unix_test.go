//go:build unix

package env

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// consumerCases is what `env set` writes for values that need quoting, and
// which of the two outside readers gives the value back unchanged. A false is
// a measured mismatch with no encoding that suits all three readers; the
// table in docs/commands/env.md lists them.
var consumerCases = []struct {
	name   string
	value  string
	want   string // the right-hand side written to disk
	bash   bool
	dotenv bool // python-dotenv with its default interpolation
}{
	{"space", "has space", `'has space'`, true, true},
	{"empty", "", `''`, true, true},
	{"dollar alone", "cost $5", `'cost $5'`, true, true},
	{"apostrophe alone", "can't", `"can't"`, true, true},
	{"backslash", `C:\path`, `'C:\path'`, true, true},
	{"hash", "a #b", `'a #b'`, true, true},

	// forgectl#1694: a "$" bash would not expand needs no escape.
	{"apostrophe, dollar at the end", "it's 5$", `"it's 5$"`, true, true},
	{"apostrophe, dollar then space", "it's $ 5", `"it's $ 5"`, true, true},
	{"apostrophe, dollar then quote", `it's $"x"`, `"it's $\"x\""`, true, true},
	{"apostrophe, dollar then backslash", `it's $\x`, `"it's $\\x"`, true, true},
	{"apostrophe, dollar then percent", "it's $%", `"it's $%"`, true, true},

	// python-dotenv reads \\ as \ inside single quotes, and \' as a quote.
	{"double backslash", `\\host\share`, `"\\\\host\\share"`, true, true},
	{"trailing backslash", `C:\dir\`, `"C:\\dir\\"`, true, true},

	// A line break is written as one, which bash reads and "\n" is not.
	{"two lines", "l1\nl2", "'l1\nl2'", true, true},
	{"two lines and a dollar", "l1\n$5", "'l1\n$5'", true, true},
	{"two lines and an apostrophe", "it's\nl2", "\"it's\nl2\"", true, true},

	// No encoding suits all three; bash and forgectl win.
	{"apostrophe, dollar then name", "it's $5", `"it's \$5"`, true, false},
	{"apostrophe, one safe and one unsafe dollar", "it's $ $x", `"it's \$ \$x"`, true, false},
	{"apostrophe, dollar then non-ASCII", "it's $é", `"it's \$é"`, true, false},
	{"double backslash, dollar then name", `\\$x`, `"\\\\\$x"`, true, false},
	{"trailing backslash, dollar then name", `$x\`, `"\$x\\"`, true, false},
	{"braced name", "a${HOME}b", `'a${HOME}b'`, true, false},
	// Bash runs the backquoted text: there is no form python-dotenv and
	// forgectl's decoder also read. docs/commands/env.md warns about it.
	{"apostrophe and backquotes", "it's `true`", "\"it's `true`\"", false, true},
}

func TestEncodeValue_ConsumerCases(t *testing.T) {
	for _, c := range consumerCases {
		t.Run(c.name, func(t *testing.T) {
			if got := encodeValue(c.value, false, false); got != c.want {
				t.Errorf("encodeValue(%q) = %s, want %s", c.value, got, c.want)
			}
			assertForgectlReads(t, setValue(t, c.value), c.value)
		})
	}
}

// TestEncodeValue_BashReadsTheValue sources each file in a real bash.
func TestEncodeValue_BashReadsTheValue(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	for _, c := range consumerCases {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), bash, "--norc", "-c", `. "$1" && printf %s "$K"`, "bash", setValue(t, c.value)) //nolint:gosec // G204: bash from PATH, over a file this test wrote
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent"}
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("source: %v", err)
			}
			if same := string(out) == c.value; same != c.bash {
				t.Errorf("bash read %q for %q; agrees=%v, want %v", out, c.value, same, c.bash)
			}
		})
	}
}

// TestEncodeValue_PythonDotenvReadsTheValue loads each file with a real
// python-dotenv. Point FORGECTL_PYTHON at an interpreter that has it, and set
// FORGECTL_REQUIRE_PYTHON_DOTENV=1 to fail rather than skip without one.
func TestEncodeValue_PythonDotenvReadsTheValue(t *testing.T) {
	python := os.Getenv("FORGECTL_PYTHON")
	if python == "" {
		python = "python3"
	}
	probe := exec.CommandContext(t.Context(), python, "-I", "-c", "import dotenv") //nolint:gosec // G204: the interpreter the developer named
	if err := probe.Run(); err != nil {
		if os.Getenv("FORGECTL_REQUIRE_PYTHON_DOTENV") != "" {
			t.Fatalf("%s cannot import dotenv: %v", python, err)
		}
		t.Skipf("%s cannot import dotenv", python)
	}
	const script = `import dotenv, json, sys; print(json.dumps(dotenv.dotenv_values(sys.argv[1]).get("K")))`
	for _, c := range consumerCases {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), python, "-I", "-c", script, setValue(t, c.value)) //nolint:gosec // G204: as above
			cmd.Env = []string{"HOME=/nonexistent"}
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("python-dotenv: %v", err)
			}
			var got *string
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("decode %q: %v", out, err)
			}
			if same := got != nil && *got == c.value; same != c.dotenv {
				t.Errorf("python-dotenv read %s for %q; agrees=%v, want %v", out, c.value, same, c.dotenv)
			}
		})
	}
}

// setValue sets K to value between two other keys and returns the file. The
// neighbours hold quotes, so a value whose closing quote is misread swallows
// them instead of passing by luck.
func setValue(t *testing.T, value string) string {
	t.Helper()
	doc := parseString(t, "BEFORE='b'\nK=old\nAFTER=\"it's\"\n")
	if err := doc.Set("K", value); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, doc.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertForgectlReads(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file this test wrote
	if err != nil {
		t.Fatal(err)
	}
	doc := parseString(t, string(data))
	if got, ok := doc.Get("K"); !ok || got != want {
		t.Errorf("forgectl read %q, %v; want %q", got, ok, want)
	}
	if got, ok := doc.Get("AFTER"); !ok || got != "it's" {
		t.Errorf("the next key reads %q, %v; want it untouched", got, ok)
	}
}

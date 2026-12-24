//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/module"
)

const importURL = "https://linear.app/acme/issue/ENG-12"

// deskImport runs `desk import-linear` through the registered desk module,
// which is where the verb is attached, with doc on stdin.
func deskImport(t *testing.T, doc string, args ...string) (string, string, error) {
	t.Helper()
	prevIn, prevTTY := deskAskStdin, deskStdinIsTerminal
	deskAskStdin, deskStdinIsTerminal = strings.NewReader(doc), func() bool { return false }
	t.Cleanup(func() { deskAskStdin, deskStdinIsTerminal = prevIn, prevTTY })
	i := slices.IndexFunc(allModules(), func(m module.Manifest) bool { return m.Name == "desk" })
	cmd := allModules()[i].New(deskDeps())
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"import-linear"}, args...))
	err := cmd.ExecuteContext(t.Context())
	return out.String(), errOut.String(), err
}

func TestDeskImportLinear_AddsOnceAndReportsSkipped(t *testing.T) {
	newDeskDir(t)
	doc := "## Now\n- [ ] Approve the key\n  on the settings page\n- [x] Done already\n## Optional\n- [ ] Rename it\n## Acceptance criteria\n- [ ] Tests pass\n"
	out, errOut, err := deskImport(t, doc, importURL+"/a-title-slug")
	wantExit(t, err, 0)
	for _, want := range []string{"now       Approve the key", "optional  Rename it", "added=2", "known=0", "skipped=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "Acceptance criteria: Tests pass") {
		t.Errorf("stderr does not list the skipped item: %q", errOut)
	}
	list, _, err := deskRun(t, deskDeps(), "asks", "--json")
	wantExit(t, err, 0)
	var items []struct {
		Ask struct {
			Title, Steps, Bucket string
			Links                []struct{ Label, URL string }
		}
	}
	if err := json.Unmarshal([]byte(list), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Ask.Steps != "on the settings page" || items[0].Ask.Links[0].Label != "ENG-12" ||
		!strings.HasPrefix(items[0].Ask.Links[0].URL, importURL+"#ask-") {
		t.Fatalf("asks = %+v", items)
	}

	out, _, err = deskImport(t, doc, importURL, "--bucket", "soon", "--json")
	wantExit(t, err, 0)
	var got deskImportJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Known) != 2 || got.Known[0].Title != "Approve the key" || len(got.Added) != 1 || got.Added[0].Title != "Tests pass" || got.Added[0].Bucket != "soon" || len(got.Skipped) != 0 {
		t.Fatalf("the rerun with --bucket = %+v", got)
	}
}

// An item is asked once for its text, wherever the text sits.
func TestDeskImportLinear_RepeatsAndMoves(t *testing.T) {
	type counts struct{ added, known, repeats int }
	for name, tc := range map[string]struct {
		first, then string
		want        counts // of the second import
		bucket      string // of the first import's one ask
	}{
		"a repeat added in an earlier bucket": {"## Coming\n- [ ] Review\n", "## Now\n- [ ] Review\n## Coming\n- [ ] Review\n", counts{0, 1, 1}, "coming"},
		"an item that moves between buckets":  {"## Coming\n- [ ] Review\n", "## Now\n- [ ] Review\n", counts{0, 1, 0}, "coming"},
		"a removed repeat":                    {"## Now\n- [ ] Review\n## Coming\n- [ ] Review\n", "## Coming\n- [ ] Review\n", counts{0, 1, 0}, "now"},
		"a ticked parent":                     {"## Now\n- [ ] Review\n", "## Now\n- [x] P\n  - [ ] Review\n- [ ] Review\n", counts{0, 1, 1}, "now"},
		"a repeat under no bucket heading":    {"## Notes\n- [ ] Review\n## Now\n- [ ] Review\n", "## Now\n- [ ] Review it\n", counts{1, 0, 0}, "now"},
	} {
		t.Run(name, func(t *testing.T) {
			newDeskDir(t)
			run := func(doc string) (got deskImportJSON) {
				t.Helper()
				out, _, err := deskImport(t, doc, importURL, "--json")
				wantExit(t, err, 0)
				if err := json.Unmarshal([]byte(out), &got); err != nil {
					t.Fatal(err)
				}
				return got
			}
			if got := run(tc.first); len(got.Added) != 1 || string(got.Added[0].Bucket) != tc.bucket {
				t.Fatalf("first import = %+v, want one ask in %s", got, tc.bucket)
			}
			got := run(tc.then)
			repeats := 0
			for _, s := range got.Skipped {
				if s.Reason == skipRepeat {
					repeats++
				}
			}
			if c := (counts{len(got.Added), len(got.Known), repeats}); c != tc.want {
				t.Errorf("second import = %+v, want %+v", c, tc.want)
			}
		})
	}
	newDeskDir(t)
	doc := "## Now\n- [ ] Review\n## Coming\n- [ ] Review\n"
	_, errOut, err := deskImport(t, doc, importURL)
	wantExit(t, err, 0)
	if !strings.Contains(errOut, "word them differently to ask each:\n  Coming: Review\n") || strings.Contains(errOut, "already asked") {
		t.Errorf("stderr = %q", errOut)
	}
	_, errOut, err = deskImport(t, doc, importURL)
	wantExit(t, err, 0)
	if !strings.Contains(errOut, "1 item was already asked; reword an item to ask it again:\n  Review\n") {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestDeskImportLinear_DryRunCreatesNothing(t *testing.T) {
	dir := newDeskDir(t)
	out, _, err := deskImport(t, "## Now\n- [ ] A\n", importURL, "--dry-run")
	wantExit(t, err, 0)
	if !strings.Contains(out, "would_add=1") {
		t.Errorf("stdout = %q", out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("a dry run created the desk: %v", err)
	}
}

func TestDeskImportLinear_LimitIsReported(t *testing.T) {
	newDeskDir(t)
	out, errOut, err := deskImport(t, "## Now\n"+numberedItems(22), importURL, "--json")
	wantExit(t, err, 1)
	var got deskImportJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Added) != 20 || len(got.Left) != 2 || strings.Contains(errOut, "limit") {
		t.Fatalf("added %d, left %d, stderr %q", len(got.Added), len(got.Left), errOut)
	}
}

func numberedItems(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("- [ ] item " + strings.Repeat("x", i+1) + "\n")
	}
	return b.String()
}

func TestDeskImportLinear_Refusals(t *testing.T) {
	dir := newDeskDir(t)
	for _, tc := range []struct {
		doc  string
		args []string
		exit int
	}{
		{"- [ ] a", []string{"ENG-12"}, deskExitUsage},
		{"- [ ] a", []string{importURL, "--bucket", "urgent"}, deskExitUsage},
		{"- [ ] a", []string{importURL, "--file", filepath.Join(t.TempDir(), "none.md")}, deskExitUsage},
		{"- [ ] \xff", []string{importURL}, deskExitUsage},
		{strings.Repeat("x", maxChecklistBytes+1), []string{importURL}, deskExitUsage},
		{`{"description":"- [ ] a"}`, []string{importURL}, 1},
	} {
		_, _, err := deskImport(t, tc.doc, tc.args...)
		wantExit(t, err, tc.exit)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("a refused import created the desk: %v", err)
	}
}

func TestDeskImportLinear_RunsOnTheAsksHost(t *testing.T) {
	stubDeskEnv(t, map[string]string{deskAsksHostEnv: "m5"})
	calls := stubDeskRemote(t, 0, "added=1\n")
	doc := "## Now\n- [ ] A\n"
	out, _, err := deskImport(t, doc, importURL+"/slug", "--from", "-w", "--bucket", "soon", "--dry-run")
	wantExit(t, err, 0)
	if len(*calls) != 1 || (*calls)[0].stdin != doc || out != "added=1\n" {
		t.Fatalf("calls = %+v, out = %q", *calls, out)
	}
	want := []string{"'import-linear'", "'--file=-'", "'--bucket=soon'", "'--from=-w'", "'--dry-run'", "'--'", "'" + importURL + "'"}
	argv := (*calls)[0].argv
	if got := argv[len(argv)-len(want):]; !slices.Equal(got, want) {
		t.Fatalf("remote words = %q, want %q", got, want)
	}
}

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const wireExe = "/opt/homebrew/bin/forgectl"

func wireHarnessNamed(t *testing.T, name string) wireHarness {
	t.Helper()
	hs, err := selectWireHarnesses(name)
	if err != nil {
		t.Fatal(err)
	}
	return hs[0]
}

// wireCommands lists, per event, the commands in a hook file.
func wireCommands(t *testing.T, data []byte) map[string][]string {
	t.Helper()
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, data)
	}
	out := map[string][]string{}
	for ev, groups := range doc.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				out[ev] = append(out[ev], h.Command)
			}
		}
	}
	return out
}

func TestPlanWire(t *testing.T) {
	codexLive := `{"hooks":{"Stop":[{"hooks":[{"command":"bash '/x/herdr-agent-state.sh' idle","timeout":10,"type":"command"}]}],"SessionStart":[{"hooks":[{"type":"command","command":"/bin/sh -c 'rex __internal session-start --agent codex 2>/dev/null || true'","timeout":5}]}]},"zeta":1,"alpha":{"b":2,"a":1}}`
	stale := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"/old/Cellar/forgectl/0.1/forgectl resume mark --harness codex --hook-stdin","timeout":10}]}],"Stop":[{"hooks":[{"type":"command","command":"keep-me"},{"type":"command","command":"forgectl resume mark --harness codex --hook-stdin"}]}]}}`
	for _, tc := range []struct {
		name, harness string
		in            string
		exists        bool
		want          wireStatus
		wantChanges   int
		check         func(t *testing.T, out []byte)
	}{
		{
			name: "fresh codex file", harness: "codex", exists: false, want: wireMissing, wantChanges: 2,
			check: func(t *testing.T, out []byte) {
				c := wireCommands(t, out)
				for _, ev := range []string{"SessionStart", "Stop"} {
					if len(c[ev]) != 1 || c[ev][0] != wireExe+" resume mark --harness codex --hook-stdin" {
						t.Errorf("%s = %q", ev, c[ev])
					}
				}
				if _, ok := c["SessionEnd"]; ok {
					t.Errorf("codex got a SessionEnd hook: %q", c["SessionEnd"])
				}
			},
		},
		{
			name: "unrelated hooks and keys kept", harness: "codex", in: codexLive, exists: true, want: wireMissing, wantChanges: 2,
			check: func(t *testing.T, out []byte) {
				if !bytes.Contains(out, []byte("2>/dev/null || true")) {
					t.Errorf("an existing command was re-escaped:\n%s", out)
				}
				s := string(out)
				if strings.Index(s, "\"hooks\"") > strings.Index(s, "\"zeta\"") || strings.Index(s, "\"zeta\"") > strings.Index(s, "\"alpha\"") || strings.Index(s, "\"b\"") > strings.Index(s, "\"a\"") {
					t.Errorf("key order changed:\n%s", out)
				}
				if strings.Index(s, "\"Stop\"") > strings.Index(s, "\"SessionStart\"") {
					t.Errorf("event order changed:\n%s", out)
				}
				c := wireCommands(t, out)
				if len(c["Stop"]) != 2 || c["Stop"][0] != "bash '/x/herdr-agent-state.sh' idle" {
					t.Errorf("Stop = %q", c["Stop"])
				}
				if len(c["SessionStart"]) != 2 || !strings.Contains(c["SessionStart"][0], "rex __internal") {
					t.Errorf("SessionStart = %q", c["SessionStart"])
				}
			},
		},
		{
			name: "stale entries replaced, not duplicated", harness: "codex", in: stale, exists: true, want: wireStale, wantChanges: 4,
			check: func(t *testing.T, out []byte) {
				c := wireCommands(t, out)
				want := wireExe + " resume mark --harness codex --hook-stdin"
				if len(c["SessionStart"]) != 1 || c["SessionStart"][0] != want {
					t.Errorf("SessionStart = %q", c["SessionStart"])
				}
				if len(c["Stop"]) != 2 || c["Stop"][0] != "keep-me" || c["Stop"][1] != want {
					t.Errorf("Stop = %q, want the neighbour kept and one fresh mark", c["Stop"])
				}
			},
		},
		{
			name: "claude adds SessionEnd with --state ended", harness: "claude", in: `{"model":"opus","hooks":{}}`, exists: true, want: wireMissing, wantChanges: 3,
			check: func(t *testing.T, out []byte) {
				c := wireCommands(t, out)
				if len(c["SessionEnd"]) != 1 || c["SessionEnd"][0] != wireExe+" resume mark --harness claude --hook-stdin --state ended" {
					t.Errorf("SessionEnd = %q", c["SessionEnd"])
				}
				if len(c["Stop"]) != 1 || strings.Contains(c["Stop"][0], "--state") {
					t.Errorf("Stop = %q", c["Stop"])
				}
			},
		},
		{
			name: "another harness's mark is not ours", harness: "claude",
			in:     `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"forgectl resume mark --harness codex --hook-stdin"}]}]}}`,
			exists: true, want: wireMissing, wantChanges: 3,
			check: func(t *testing.T, out []byte) {
				if c := wireCommands(t, out); len(c["Stop"]) != 2 {
					t.Errorf("Stop = %q, want the codex entry kept beside claude's", c["Stop"])
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := wireHarnessNamed(t, tc.harness)
			plan, err := planWire(h, []byte(tc.in), tc.exists, wireExe)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Status != tc.want || len(plan.Changes) != tc.wantChanges || plan.Out == nil {
				t.Fatalf("status %s, %d changes, out %v; want %s, %d changes, out", plan.Status, len(plan.Changes), plan.Out != nil, tc.want, tc.wantChanges)
			}
			tc.check(t, plan.Out)
			again, err := planWire(h, plan.Out, true, wireExe)
			if err != nil {
				t.Fatal(err)
			}
			if again.Status != wireWired || again.Out != nil || len(again.Changes) != 0 {
				t.Errorf("second run: status %s, %d changes, out %v; want wired and no change", again.Status, len(again.Changes), again.Out != nil)
			}
			moved, err := planWire(h, plan.Out, true, "/usr/local/bin/forgectl")
			if err != nil {
				t.Fatal(err)
			}
			if moved.Status != wireStale || moved.Out == nil {
				t.Errorf("a moved forgectl: status %s; want stale with a rewrite", moved.Status)
			}
		})
	}
}

func TestPlanWireRefusesBadFiles(t *testing.T) {
	h := wireHarnessNamed(t, "codex")
	for name, in := range map[string]string{
		"not JSON":            `{"hooks":`,
		"array":               `[]`,
		"hooks not object":    `{"hooks":[]}`,
		"event not array":     `{"hooks":{"Stop":{}}}`,
		"trailing data":       `{} {}`,
		"empty existing file": ``,
	} {
		if _, err := planWire(h, []byte(in), true, wireExe); err == nil {
			t.Errorf("%s: planWire accepted %q", name, in)
		}
	}
}

func TestPlanWireQuotesThePath(t *testing.T) {
	plan, err := planWire(wireHarnessNamed(t, "codex"), nil, false, "/Users/me/My Tools/forgectl")
	if err != nil {
		t.Fatal(err)
	}
	if c := wireCommands(t, plan.Out); c["Stop"][0] != "'/Users/me/My Tools/forgectl' resume mark --harness codex --hook-stdin" {
		t.Errorf("Stop = %q", c["Stop"])
	}
}

func TestApplyWireFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"keep"}]}]}}`), 0o640); err != nil { //nolint:gosec // G306: a group-readable mode, to prove wire keeps it
		t.Fatal(err)
	}
	h := wireHarnessNamed(t, "codex")
	var out bytes.Buffer
	if err := applyWireFile(&out, h, path, wireExe, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := readWireTestFile(t, path); strings.Contains(string(b), "resume mark") {
		t.Fatalf("--dry-run wrote the file: %s", b)
	}
	if err := applyWireFile(&out, h, path, wireExe, false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %o, want 0640 kept", fi.Mode().Perm())
	}
	first, _ := readWireTestFile(t, path)
	out.Reset()
	if err := applyWireFile(&out, h, path, wireExe, false); err != nil {
		t.Fatal(err)
	}
	second, _ := readWireTestFile(t, path)
	if !bytes.Equal(first, second) || !strings.Contains(out.String(), "already wired") {
		t.Errorf("second run changed the file or did not say so: %q", out.String())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
}

func TestApplyWireFileRefusals(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "settings.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := applyWireFile(io.Discard, wireHarnessNamed(t, "claude"), link, wireExe, false); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("symlinked settings: err = %v, want a symlink refusal", err)
	}
	if b, _ := readWireTestFile(t, target); string(b) != "{}" {
		t.Errorf("the symlink's target was written: %s", b)
	}
	missing := filepath.Join(dir, "absent", "settings.json")
	if err := applyWireFile(io.Discard, wireHarnessNamed(t, "claude"), missing, wireExe, false); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing claude settings: err = %v, want a refusal", err)
	}
	codexNew := filepath.Join(dir, "hooks.json")
	if err := applyWireFile(io.Discard, wireHarnessNamed(t, "codex"), codexNew, wireExe, false); err != nil {
		t.Errorf("missing codex hooks.json is a first run: %v", err)
	}
	if fi, err := os.Stat(codexNew); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("first-run hooks.json: %v, %v", fi, err)
	}
}

func readWireTestFile(t *testing.T, path string) ([]byte, error) {
	t.Helper()
	return os.ReadFile(path) //nolint:gosec // G304: a file under t.TempDir()
}

func TestWireExecutablePrefersTheStableLink(t *testing.T) {
	dir := t.TempDir()
	cask := filepath.Join(dir, "Caskroom", "forgectl", "1.0", "forgectl")
	if err := os.MkdirAll(filepath.Dir(cask), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cask, []byte("bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "bin", "forgectl")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cask, link); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldExe, oldLook := hooksExecutable, hooksLookPath
	t.Cleanup(func() { hooksExecutable, hooksLookPath = oldExe, oldLook })
	for _, tc := range []struct {
		name, exe, onPath, want string
		warns                   bool
	}{
		{"cask build, link on PATH", cask, link, link, false},
		{"link itself", link, link, link, false},
		{"PATH holds another forgectl", cask, other, cask, true},
		{"nothing on PATH", cask, "", cask, true},
	} {
		hooksExecutable = func() (string, error) { return tc.exe, nil }
		hooksLookPath = func(string) (string, error) {
			if tc.onPath == "" {
				return "", os.ErrNotExist
			}
			return tc.onPath, nil
		}
		var warn bytes.Buffer
		got, err := wireExecutable(&warn)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want || (warn.Len() > 0) != tc.warns {
			t.Errorf("%s: got %s (warn %q), want %s (warns %v)", tc.name, got, warn.String(), tc.want, tc.warns)
		}
	}
	hooksExecutable = func() (string, error) { return "/var/folders/x/go-build123/b001/exe/forgectl", nil }
	if _, err := wireExecutable(io.Discard); err == nil {
		t.Error("a go run build was accepted")
	}
}

func TestSelectWireHarnesses(t *testing.T) {
	if hs, err := selectWireHarnesses(""); err != nil || len(hs) != 2 {
		t.Errorf("default = %v, %v; want claude and codex", hs, err)
	}
	if _, err := selectWireHarnesses("pi"); err == nil || !strings.Contains(err.Error(), "outside forgectl") {
		t.Errorf("pi: %v", err)
	}
	if _, err := selectWireHarnesses("bash"); err == nil {
		t.Error("bash accepted")
	}
}

func TestWireOwnsOnlyItsOwnCommands(t *testing.T) {
	h := wireHarnessNamed(t, "claude")
	for cmd, want := range map[string]bool{
		wireExe + " resume mark --harness claude --hook-stdin":                true,
		wireExe + " resume mark --harness claude --hook-stdin --state ended":  true,
		"forgectl resume mark --harness claude --hook-stdin":                  true,
		"'/Users/a b/bin/forgectl' resume mark --harness claude --hook-stdin": true,
		`'/Users/it'\''s/forgectl' resume mark --harness claude --hook-stdin`: true,
		"foo && forgectl resume mark --harness claude --hook-stdin":           false,
		"forgectl resume mark --harness claude --hook-stdin; foo":             false,
		"/bin/echo resume mark --harness claude --hook-stdin":                 false,
		"bin/forgectl resume mark --harness claude --hook-stdin":              false,
		wireExe + " resume mark --harness claude --hook-stdin --verbose":      false,
		wireExe + " resume mark --harness codex --hook-stdin":                 false,
		"'/x/forgectl resume mark --harness claude --hook-stdin":              false,
	} {
		if got := wireOwnedCommand(h, cmd); got != want {
			t.Errorf("wireOwnedCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestPlanWireLeavesACompoundHook(t *testing.T) {
	h := wireHarnessNamed(t, "codex")
	compound := "foo && forgectl resume mark --harness codex --hook-stdin"
	in := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"` + compound + `"}]}]}}`
	plan, err := planWire(h, []byte(in), true, wireExe)
	if err != nil {
		t.Fatal(err)
	}
	stop := wireCommands(t, plan.Out)["Stop"]
	if len(stop) != 2 || stop[0] != compound {
		t.Errorf("Stop = %q, want the compound hook kept and wire's added", stop)
	}
	if len(plan.Foreign) != 1 || plan.Foreign[0].Command != compound {
		t.Errorf("foreign = %+v", plan.Foreign)
	}
	for _, c := range plan.Changes {
		if !c.Add {
			t.Errorf("removed %q", c.Command)
		}
	}
}

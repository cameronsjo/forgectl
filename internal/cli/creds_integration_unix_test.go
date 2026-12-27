// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These drive the built binary with real Git, real SOPS and a key made for the
// test. gh and the repository's two scripts are stand-ins, and the "service" is
// the deployed file: it takes a value when that value is the one in it.

//nolint:gosec // G101: a stand-in script, no secret in it
const credsFakeGH = `#!/usr/bin/env bash
set -euo pipefail
S="$CREDS_TEST_STATE" O="$CREDS_TEST_ORIGIN"
printf '%s\n' "$*" >>"$S/gh.log"
head() { git -C "$O" rev-parse "refs/heads/$(cat "$S/branch")"; }
case "$2" in
  create) while [[ "$1" != --head ]]; do shift; done; printf '%s' "$2" >"$S/branch"; echo https://github.com/example/estate/pull/7 ;;
  view)
    if [[ -f "$S/merged" ]]; then printf '{"state":"MERGED","headRefOid":"%s","mergeStateStatus":"UNKNOWN","mergeCommit":{"oid":"%s"}}' "$(head)" "$(cat "$S/merged")"
    else printf '{"state":"OPEN","headRefOid":"%s","mergeStateStatus":"CLEAN","mergeCommit":null}' "$(head)"; fi ;;
  checks) echo '[{"name":"scan","bucket":"pass"}]' ;;
  merge)
    D="$(mktemp -d)"; git clone -q "$O" "$D/c"; cd "$D/c"
    git merge -q --no-ff -m merge "origin/$(cat "$S/branch")"; git push -q origin HEAD:main; git rev-parse HEAD >"$S/merged"; rm -rf "$D" ;;
  *) exit 1 ;;
esac
`

//nolint:gosec // G101: a stand-in script, no secret in it
const credsFakeDeploy = `#!/usr/bin/env bash
set -euo pipefail
git -C "$CREDS_TEST_ORIGIN" show "$1:secrets.sops.yaml" >"$CREDS_TEST_STATE/live.sops.yaml"
`

//nolint:gosec // G101: a stand-in script, no secret in it
const credsFakeVerify = `#!/usr/bin/env bash
set -euo pipefail
value() { sops -d --extract "[\"app\"][\"${1#app.}\"]" "$2"; }
case "$1" in
  app.provider) [[ "$(value "$1" "$2")" == good-* ]] || exit 3 ;;
  *) [[ "$(value "$1" "$2")" == "$(value "$1" "$CREDS_TEST_STATE/live.sops.yaml")" ]] || exit 3 ;;
esac
`

type credsEstate struct {
	t                   *testing.T
	root, origin, state string
	env                 []string
}

func newCredsEstate(t *testing.T) *credsEstate {
	t.Helper()
	for _, bin := range []string{"sops", "age-keygen", "bash", "git"} {
		if _, err := osexec.LookPath(bin); err != nil {
			if os.Getenv("FORGECTL_REQUIRE_SOPS_INTEGRATION") == "1" {
				t.Fatalf("%s is not on PATH and FORGECTL_REQUIRE_SOPS_INTEGRATION=1", bin)
			}
			t.Skipf("%s is not on PATH", bin)
		}
	}
	// Short, because an age key path and SOPS' own scratch files live under it.
	dir, err := os.MkdirTemp("", "fcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e := &credsEstate{t: t, root: filepath.Join(dir, "c"), origin: filepath.Join(dir, "github.com", "example", "estate.git"), state: filepath.Join(dir, "s")}
	bin, home, key := filepath.Join(dir, "bin"), filepath.Join(dir, "home"), filepath.Join(dir, "k")
	for _, d := range []string{e.state, bin, home, filepath.Join(dir, "tmp")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "HOME="+home, "TMPDIR="+filepath.Join(dir, "tmp"),
		"XDG_CONFIG_HOME="+filepath.Join(home, "config"), "XDG_STATE_HOME="+filepath.Join(home, "state"),
		"SOPS_AGE_KEY_FILE="+key, "SOPS_AGE_KEY=", "CREDS_TEST_STATE="+e.state, "CREDS_TEST_ORIGIN="+e.origin,
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid",
		credsRepoEnv+"="+e.root)

	e.must("", "git", "init", "-q", "--bare", "--initial-branch=main", e.origin)
	e.must("", "git", "clone", "-q", e.origin, e.root)
	e.must("", "age-keygen", "-o", key)
	recipient := strings.TrimSpace(e.must("", "age-keygen", "-y", key))
	e.write(filepath.Join(bin, "gh"), credsFakeGH, 0o700)
	e.write(filepath.Join(e.root, "scripts/creds/verify.sh"), credsFakeVerify, 0o600)
	e.write(filepath.Join(e.root, "scripts/creds/deploy.sh"), credsFakeDeploy, 0o600)
	e.write(filepath.Join(e.root, "credential-catalog.yaml"), `stores:
  secrets.sops.yaml:
    app.token: {who: self, change: slot, make: hex32}
    app.provider: {who: you, change: slot, from: "Example, Settings"}
    app.other: {who: self}
`, 0o600)
	e.write(filepath.Join(e.root, ".sops.yaml"), "creation_rules:\n  - age: "+recipient+"\n", 0o600)
	store := filepath.Join(e.root, "secrets.sops.yaml")
	e.write(store, "app:\n    token: made-up-old-token\n    provider: good-made-up-old\n    other: made-up-other\n", 0o600)
	e.must(e.root, "sops", "--encrypt", "--in-place", store)
	e.must(e.root, "git", "add", "-A")
	e.must(e.root, "git", "commit", "-qm", "start")
	e.must(e.root, "git", "push", "-q", "origin", "HEAD:main")
	return e
}

func (e *credsEstate) write(path, text string, mode os.FileMode) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		e.t.Fatal(err)
	}
}

func (e *credsEstate) must(dir, name string, args ...string) string {
	e.t.Helper()
	cmd := osexec.CommandContext(e.t.Context(), name, args...) //nolint:gosec // G204: fixed tools with the test's own arguments
	cmd.Dir, cmd.Env = dir, e.env
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		e.t.Fatalf("%s %v: %v\n%s", name, args, err, errOut.String())
	}
	return string(out)
}

// replace runs the built binary with a value on stdin.
func (e *credsEstate) replace(stdin string, args ...string) (out credReplaceJSON, all string, err error) {
	e.t.Helper()
	cmd := osexec.CommandContext(e.t.Context(), builtBinPath, append([]string{"creds", "replace"}, args...)...) //nolint:gosec // G204: the binary this package built
	cmd.Env, cmd.Dir, cmd.Stdin = e.env, e.state, strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	all = stdout.String() + stderr.String()
	if jerr := json.Unmarshal(stdout.Bytes(), &out); jerr != nil {
		e.t.Fatalf("no JSON on stdout: %v\n%s", jerr, all)
	}
	return out, all, err
}

// value decrypts one slot of the file on main.
func (e *credsEstate) value(leaf string) string {
	e.t.Helper()
	path := filepath.Join(e.state, "main.sops.yaml")
	e.write(path, e.must("", "git", "-C", e.origin, "show", "main:secrets.sops.yaml"), 0o600)
	return e.must("", "sops", "-d", "--extract", `["app"]["`+leaf+`"]`, path)
}

func TestIntegration_CredsReplaceMadeValue(t *testing.T) {
	e := newCredsEstate(t)
	res, all, err := e.replace("", "app.token", "--yes", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, all)
	}
	if res.Stage != "live" || res.NewValue != "accepted" || res.OldValue != "refused" {
		t.Errorf("result = %+v", res)
	}
	got := e.value("token")
	if len(got) != 64 {
		t.Errorf("main holds a value of %d characters, want 64", len(got))
	}
	if strings.Contains(all, got) {
		t.Error("the new value was printed")
	}
	if e.value("other") != "made-up-other" || e.value("provider") != "good-made-up-old" {
		t.Error("another credential changed")
	}
	if out := e.must(e.root, "git", "status", "--porcelain"); out != "" {
		t.Errorf("the checkout was touched: %s", out)
	}
}

func TestIntegration_CredsReplacePastedValue(t *testing.T) {
	e := newCredsEstate(t)
	res, all, err := e.replace("good-made-up-new\n", "app.provider", "--yes", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, all)
	}
	if e.value("provider") != "good-made-up-new" || res.NewValue != "accepted" || res.OldValue != "accepted" {
		t.Errorf("result = %+v", res)
	}
	log, _ := os.ReadFile(filepath.Join(e.state, "gh.log"))
	if strings.Contains(all+string(log), "good-made-up-new") {
		t.Error("the value was printed or reached gh")
	}
}

func TestIntegration_CredsReplaceRefusedByTheProvider(t *testing.T) {
	e := newCredsEstate(t)
	before := e.must("", "git", "-C", e.origin, "for-each-ref")
	res, all, err := e.replace("bad-made-up-value\n", "app.provider", "--yes", "--json")
	if err == nil || res.Stage != "nothing_changed" {
		t.Fatalf("err = %v, result = %+v", err, res)
	}
	if strings.Contains(all, "bad-made-up-value") {
		t.Error("the value was printed")
	}
	if e.must("", "git", "-C", e.origin, "for-each-ref") != before {
		t.Error("something was pushed")
	}
}

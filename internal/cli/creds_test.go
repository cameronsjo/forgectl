// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	credspkg "github.com/cameronsjo/forgectl/internal/creds"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// The names and the ciphertext are made up.
const (
	//nolint:gosec // G101: made-up ciphertext
	credsTestStore = `app:
    token: ENC[AES256_GCM,data:YWFh,iv:YmJi,tag:Y2Nj,type:str]
    provider: ENC[AES256_GCM,data:ZGRk,iv:YmJi,tag:Y2Nj,type:str]
    master: ENC[AES256_GCM,data:ZWVl,iv:YmJi,tag:Y2Nj,type:str]
sops:
    mac: ENC[AES256_GCM,data:bWFj,iv:YmJi,tag:Y2Nj,type:str]
`
	//nolint:gosec // G101: names only
	credsTestCatalog = `after: Run the backup.
stores:
  secrets.sops.yaml:
    app.token: {who: self, change: slot, make: hex32}
    app.provider: {who: you, change: slot, from: "Example, Settings"}
    app.master: {who: locked}
`
)

type credsFixture struct {
	runner *exec.FakeRunner
	rt     credsRuntime
	// asked is every question; opts the options replace was called with.
	asked    []string
	replaced []credspkg.Options
	values   []string
	res      credspkg.Result
	err      error
}

func newCredsFixture(t *testing.T, tty bool) *credsFixture {
	t.Helper()
	isolateJSONContractEnv(t)
	root := t.TempDir()
	for name, text := range map[string]string{
		credspkg.CatalogFile: credsTestCatalog, "secrets.sops.yaml": credsTestStore,
		"web.tmpl": "{{ $secrets.app.token }}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(credsRepoEnv, root)
	f := &credsFixture{res: credspkg.Result{Stage: credspkg.StageLive, New: credspkg.Accepted, Old: credspkg.Refused, PullRequest: "https://github.com/example/estate/pull/7"}}
	f.runner = &exec.FakeRunner{RunFunc: func(_ string, args []string) (string, error) {
		if slices.Contains(args, "ls-files") {
			return "web.tmpl\x00", nil
		}
		return strings.Repeat("a", 40) + " 2 2 1\ncommitter-time 1800000000\n\t    token: x\n", nil
	}}
	f.rt = credsRuntime{
		stdinIsTerminal:  func(io.Reader) bool { return tty },
		stdoutIsTerminal: func(io.Writer) bool { return tty },
		screen: func(context.Context, []credspkg.Entry, theme.Theme) (string, error) {
			t.Error("the screen opened")
			return "", nil
		},
		confirm: func(_ theme.Theme, prompt string) (bool, error) {
			f.asked = append(f.asked, prompt)
			return true, nil
		},
		replace: func(_ context.Context, r *credspkg.Replacer, _ string, opt credspkg.Options) (credspkg.Result, error) {
			f.replaced = append(f.replaced, opt)
			if opt.Name == "app.provider" {
				v, err := opt.Value()
				if err != nil {
					return f.res, err
				}
				f.values = append(f.values, v)
			}
			ok, err := r.Confirm(credspkg.Plan{Entry: credspkg.Entry{Name: opt.Name}, Tested: credspkg.Accepted})
			if err != nil {
				return f.res, err
			}
			if !ok {
				return f.res, &credspkg.Error{Result: f.res, Err: credspkg.ErrDeclined}
			}
			f.res.Name = opt.Name
			return f.res, f.err
		},
	}
	return f
}

func (f *credsFixture) run(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newCredsCmdWith(module.Deps{Runner: f.runner, SensitiveRunner: &exec.FakeSensitiveRunner{}}, f.rt)
	var out, errOut bytes.Buffer
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	err = cmd.ExecuteContext(t.Context())
	return out.String(), errOut.String(), err
}

func TestCredsList(t *testing.T) {
	f := newCredsFixture(t, false)
	for _, args := range [][]string{{"list"}, {}} {
		out, _, err := f.run(t, "", args...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "app.token") || !strings.Contains(out, "by itself") || !strings.Contains(out, "web") {
			t.Errorf("creds %v:\n%s", args, out)
		}
		if strings.Contains(out, "ENC[") {
			t.Error("the table holds ciphertext")
		}
	}
	out, _, err := f.run(t, "", "list", "--group", "locked", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Credentials []credJSON `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Credentials) != 1 || got.Credentials[0].Name != "app.master" || got.Credentials[0].Replaceable || got.Credentials[0].UsedBy == nil {
		t.Errorf("got %+v", got.Credentials)
	}
}

func TestCredsShow(t *testing.T) {
	f := newCredsFixture(t, false)
	out, _, err := f.run(t, "", "show", "app.provider")
	if err != nil || !strings.Contains(out, "once you make a new one at Example, Settings") {
		t.Errorf("err = %v, out:\n%s", err, out)
	}
	if _, _, err := f.run(t, "", "show", "made-up-secret"); err == nil || strings.Contains(err.Error(), "made-up-secret") {
		t.Errorf("err = %v; it must fail and not repeat the argument", err)
	}
}

func TestCreds_ExitCodes(t *testing.T) {
	f := newCredsFixture(t, false)
	for _, args := range [][]string{
		{"list", "--group", "zz"},
		{"replace", "app.token"},
		{"replace", "app.token", "--json"},
		{"replace", "app.token", "--yes", "--pr-only"},
		{"list", "--repo", t.TempDir()},
	} {
		if _, _, err := f.run(t, "", args...); ExitCode(err) != exitUsage {
			t.Errorf("%v: exit = %d, want %d (%v)", args, ExitCode(err), exitUsage, err)
		}
	}
	if len(f.replaced) != 0 {
		t.Error("a usage error still replaced something")
	}
}

func TestCredsReplace_AsksOnATerminal(t *testing.T) {
	f := newCredsFixture(t, true)
	out, _, err := f.run(t, "", "replace", "app.token")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 1 || !strings.Contains(f.asked[0], "Replace app.token and take it live?") {
		t.Errorf("asked %q", f.asked)
	}
	for _, want := range []string{"app.token is replaced and live.", "The new value works.", "The old one is refused.", "Next: Run the backup."} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestCredsReplace_No(t *testing.T) {
	f := newCredsFixture(t, true)
	f.rt.confirm = func(theme.Theme, string) (bool, error) { return false, nil }
	t.Cleanup(func() { userCancelled.Store(false) })
	out, _, err := f.run(t, "", "replace", "app.token")
	if err != nil || out != "cancelled\n" || !userCancelled.Load() {
		t.Errorf("err = %v, out = %q; a No must end as a cancel", err, out)
	}
}

func TestCredsReplace_PipedValueStaysOut(t *testing.T) {
	f := newCredsFixture(t, false)
	stubTerminal(t, false)
	const value = "made-up-provider-key"
	out, errOut, err := f.run(t, value+"\n", "replace", "app.provider", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.values) != 1 || strings.TrimSpace(f.values[0]) != value || len(f.asked) != 0 {
		t.Errorf("values = %d, asked = %q", len(f.values), f.asked)
	}
	if strings.Contains(out+errOut, value) {
		t.Error("the value was printed")
	}
}

func stubTerminal(t *testing.T, tty bool) {
	t.Helper()
	old := isTerminal
	isTerminal = func() bool { return tty }
	t.Cleanup(func() { isTerminal = old })
}

// --yes and --json say not to ask, so a hidden prompt would just hang.
func TestCredsReplace_NoHiddenPrompt(t *testing.T) {
	for _, tt := range []struct {
		tty  bool
		args []string
	}{
		{true, []string{"--yes"}},
		{true, []string{"--pr-only", "--json"}},
		{false, []string{"--pr-only"}},
	} {
		f := newCredsFixture(t, tt.tty)
		stubTerminal(t, true)
		_, errOut, err := f.run(t, "", append([]string{"replace", "app.provider"}, tt.args...)...)
		if err == nil || ExitCode(err) != exitUsage || !strings.Contains(err.Error(), "--clipboard") {
			t.Errorf("%v: err = %v", tt.args, err)
		}
		if len(f.replaced) != 0 || strings.Contains(errOut, "Value:") {
			t.Errorf("%v: it went on: %q", tt.args, errOut)
		}
	}
}

func TestCredsReplace_Refuses(t *testing.T) {
	f := newCredsFixture(t, true)
	if _, _, err := f.run(t, "", "replace", "app.master"); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Errorf("err = %v", err)
	}
	if len(f.replaced) != 0 {
		t.Error("a locked credential was replaced")
	}
}

func TestCredsReplace_DryRun(t *testing.T) {
	f := newCredsFixture(t, false)
	out, _, err := f.run(t, "", "replace", "app.provider", "--dry-run")
	if err != nil || !strings.Contains(out, "Nothing has changed.") || len(f.replaced) != 0 {
		t.Errorf("err = %v, replaced = %d, out = %q", err, len(f.replaced), out)
	}
}

func TestCredsReplace_JSON(t *testing.T) {
	f := newCredsFixture(t, false)
	f.res.Stage, f.res.New = credspkg.StagePutBack, credspkg.Refused
	f.err = &credspkg.Error{Result: f.res, Err: credspkg.ErrNewRefused}
	out, _, err := f.run(t, "", "replace", "app.token", "--yes", "--json")
	if err == nil || ExitCode(err) != 1 {
		t.Errorf("exit = %d (%v)", ExitCode(err), err)
	}
	var got credReplaceJSON
	if jerr := json.Unmarshal([]byte(out), &got); jerr != nil {
		t.Fatalf("%v: %s", jerr, out)
	}
	if got.Stage != "put_back" || got.NewValue != "refused" || got.Next != "" || !strings.Contains(got.Error, "The old value is live again.") {
		t.Errorf("got %+v", got)
	}
}

func TestCreds_ScreenRunsTheChosenOne(t *testing.T) {
	f := newCredsFixture(t, true)
	t.Setenv("TERM", "xterm-256color")
	f.rt.screen = func(_ context.Context, entries []credspkg.Entry, _ theme.Theme) (string, error) {
		if len(entries) != 3 {
			t.Errorf("the screen got %d entries", len(entries))
		}
		return "app.token", nil
	}
	if _, _, err := f.run(t, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.replaced) != 1 || f.replaced[0].Name != "app.token" {
		t.Errorf("replaced %+v", f.replaced)
	}
}

func TestCredsFailure(t *testing.T) {
	if got := credsFailure(&exec.CommandError{ExitCode: 3, Output: "x"}); got.ExitCode != 3 || got.Output != "x" {
		t.Errorf("got %+v", got)
	}
	if got := credsFailure(errors.New("no")); got.ExitCode != -1 {
		t.Errorf("got %+v", got)
	}
}

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package creds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	oldCipher  = "ENC[AES256_GCM,data:YWFh,iv:YmJi,tag:Y2Nj,type:str]"
	madeUpNew  = "made-up-new-value"
	failedText = "a fake command failed"
)

type fakeFailure struct {
	code   int
	output string
}

func (e *fakeFailure) Error() string { return failedText }

// estate is a repository on a pretend GitHub: git is real, and gh, the verify
// script and the deploy script are stand-ins that keep their own state.
type estate struct {
	t            *testing.T
	root, origin string
	calls        [][]string
	said         []string

	checks     []prCheck
	mergeState string
	pr         *prView
	prBranch   string
	closed     int
	created    int
	// closeFails is "open" when the close does nothing, and "closed" when only
	// the branch stays behind.
	closeFails string
	deployed   string
	deployFail bool
	// verdict answers the verify script: the file's ciphertext is all it sees.
	verdict func(e *estate, file string) int
	// onView runs before each look at the pull request.
	onView func(e *estate)
	clock  time.Time
}

func newEstate(t *testing.T) *estate {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_SYSTEM": os.DevNull,
		"GIT_AUTHOR_NAME": "T", "GIT_AUTHOR_EMAIL": "t@example.invalid",
		"GIT_COMMITTER_NAME": "T", "GIT_COMMITTER_EMAIL": "t@example.invalid",
	} {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	e := &estate{
		t: t, root: filepath.Join(dir, "checkout"), origin: filepath.Join(dir, "github.com", "example", "estate.git"),
		checks: []prCheck{{Name: "scan", Bucket: "pass"}, {Name: "long suite", Bucket: "skipping"}}, mergeState: "CLEAN",
		verdict: func(*estate, string) int { return 4 }, clock: time.Unix(1_800_000_000, 0),
	}
	e.git("", "init", "--quiet", "--bare", "--initial-branch=main", e.origin)
	e.git("", "clone", "--quiet", e.origin, e.root)
	write(t, e.root, CatalogFile, testCatalog)
	write(t, e.root, "secrets.sops.yaml", testStore)
	e.git(e.root, "add", "-A")
	e.git(e.root, "commit", "--quiet", "-m", "start")
	e.git(e.root, "push", "--quiet", "origin", "HEAD:main")
	e.git(e.root, "fetch", "--quiet", "origin")
	return e
}

func (e *estate) git(dir string, args ...string) string {
	e.t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.CommandContext(context.Background(), "git", args...).CombinedOutput() //nolint:gosec // G204: the test's own arguments
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// gitCall is the Git seam. It checks that a call marked local names no remote.
func (e *estate) gitCall(ctx context.Context, remote bool, args ...string) (string, error) {
	e.calls = append(e.calls, append([]string{"git"}, args...))
	if verb := args[2]; !remote && (verb == "fetch" || verb == "push") {
		e.t.Errorf("git %s was not marked as reaching a remote", verb)
	}
	out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput() //nolint:gosec // G204: the package's own arguments
	if err != nil {
		return "", fmt.Errorf("git %v: %w: %s", args, err, out)
	}
	return string(out), nil
}

func (e *estate) Run(_ context.Context, name string, args ...string) (string, error) {
	e.calls = append(e.calls, append([]string{name}, args...))
	switch name {
	case "gh":
		return e.gh(args)
	case "bash":
		if strings.HasSuffix(args[0], DeployScript) {
			if e.deployFail {
				return "", &fakeFailure{code: 1}
			}
			e.deployed = args[1]
			return "", nil
		}
		if code := e.verdict(e, args[2]); code != 0 {
			return "", &fakeFailure{code: code}
		}
		return "", nil
	}
	e.t.Fatalf("unexpected command %s", name)
	return "", nil
}

func (e *estate) gh(args []string) (string, error) {
	flag := func(name string) string {
		for i, a := range args {
			if a == name {
				return args[i+1]
			}
		}
		return ""
	}
	if flag("--repo") != "example/estate" {
		e.t.Errorf("gh was not told which repository: %v", args)
	}
	const url = "https://github.com/example/estate/pull/7"
	switch args[1] {
	case "create":
		e.created++
		if e.created > 1 {
			e.prBranch = flag("--head")
			e.pr = &prView{State: "OPEN", Head: e.git(e.origin, "rev-parse", "refs/heads/"+e.prBranch)}
			return fmt.Sprintf("https://github.com/example/estate/pull/%d\n", 6+e.created), nil
		}
		e.prBranch = flag("--head")
		e.pr = &prView{State: "OPEN", Head: e.git(e.origin, "rev-parse", "refs/heads/"+e.prBranch)}
		return url + "\n", nil
	case "view":
		if e.onView != nil {
			e.onView(e)
		}
		view := *e.pr
		view.MergeState = e.mergeState
		out, err := json.Marshal(view)
		return string(out), err
	case "checks":
		out, err := json.Marshal(e.checks)
		if err != nil {
			return "", err
		}
		for _, c := range e.checks {
			if c.Bucket == "pending" || c.Bucket == "fail" {
				return "", &fakeFailure{code: 8, output: string(out)}
			}
		}
		return string(out), nil
	case "close":
		if e.closeFails == "open" {
			return "", &fakeFailure{code: 1}
		}
		e.closed++
		e.pr.State = "CLOSED"
		if e.closeFails != "" {
			return "", &fakeFailure{code: 1}
		}
		return "", nil
	case "merge":
		if flag("--match-head-commit") != e.pr.Head {
			e.t.Error("merged without pinning the commit")
		}
		scratch := filepath.Join(e.t.TempDir(), "merge")
		e.git("", "clone", "--quiet", e.origin, scratch)
		e.git(scratch, "merge", "--quiet", "--no-ff", "-m", "merge", "origin/"+e.prBranch)
		e.git(scratch, "push", "--quiet", "origin", "HEAD:main")
		e.pr.State = "MERGED"
		e.pr.MergeCommit.Oid = e.git(scratch, "rev-parse", "HEAD")
		return "", nil
	}
	e.t.Fatalf("unexpected gh %v", args)
	return "", nil
}

// otherChange has someone else change another slot on main.
func (e *estate) otherChange() {
	scratch := filepath.Join(e.t.TempDir(), "other")
	e.git("", "clone", "--quiet", e.origin, scratch)
	path := filepath.Join(scratch, "secrets.sops.yaml")
	data, err := os.ReadFile(path) //nolint:gosec // G304: the test's own file
	if err != nil {
		e.t.Fatal(err)
	}
	write(e.t, scratch, "secrets.sops.yaml", strings.Replace(string(data), "data:Z2dn", "data:b3Ro", 1))
	e.git(scratch, "commit", "--quiet", "-am", "another credential")
	e.git(scratch, "push", "--quiet", "origin", "HEAD:main")
}

func (e *estate) onMain() string { return e.git(e.origin, "show", "main:secrets.sops.yaml") }

// fakeWrite stands in for the SOPS writer. The "ciphertext" is the value's
// length, so the value itself is nowhere in the file.
func fakeWrite(_ context.Context, root, store, name, value string) error {
	path := filepath.Join(root, store)
	data, err := os.ReadFile(path) //nolint:gosec // G304: the test's own file
	if err != nil {
		return err
	}
	leaf := name[strings.LastIndex(name, ".")+1:]
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		switch {
		case strings.HasPrefix(strings.TrimSpace(line), leaf+":"):
			lines[i] = line[:strings.Index(line, ":")] + fmt.Sprintf(": ENC[AES256_GCM,data:bmV3%04d,iv:YmJi,tag:Y2Nj,type:str]", len(value))
		case strings.HasPrefix(line, "    mac:"):
			lines[i] = "    mac: ENC[AES256_GCM,data:bWFjMg==,iv:YmJi,tag:Y2Nj,type:str]"
		}
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600) //nolint:gosec // G703: a path in the test's own temp dir
}

func (e *estate) replacer() *Replacer {
	return &Replacer{
		Run: e, Git: e.gitCall, Write: fakeWrite, TempDir: e.t.TempDir(),
		Failure: func(err error) Failure {
			var f *fakeFailure
			if errors.As(err, &f) {
				return Failure{ExitCode: f.code, Output: f.output}
			}
			return Failure{ExitCode: -1}
		},
		Say:     func(s string) { e.said = append(e.said, s) },
		Confirm: func(Plan) (bool, error) { return true, nil },
		now:     func() time.Time { return e.clock },
		sleep: func(_ context.Context, d time.Duration) error {
			e.clock = e.clock.Add(d)
			return nil
		},
	}
}

func pasted() (string, error) { return madeUpNew, nil }

// isNew says whether the verify script was handed a file with a new slot.
func isNew(t *testing.T, file string) bool {
	t.Helper()
	data, err := os.ReadFile(file) //nolint:gosec // G304: the test's own file
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(data), "data:bmV3")
}

// liveRefusesOld is a service that knows only the value on main.
func liveRefusesOld(e *estate, file string) int {
	if isNew(e.t, file) == (e.deployed != "") {
		return 0
	}
	return 3
}

func (e *estate) checkClean(t *testing.T) {
	t.Helper()
	if out := e.git(e.root, "worktree", "list"); strings.Count(out, "\n") != 0 {
		t.Errorf("scratch worktrees left behind:\n%s", out)
	}
	if out := e.git(e.root, "branch", "--list", "creds/*"); out != "" {
		t.Errorf("local branches left behind: %s", out)
	}
	if out := e.git(e.root, "status", "--porcelain"); out != "" {
		t.Errorf("the operator's checkout was touched: %s", out)
	}
	for _, call := range e.calls {
		if strings.Contains(strings.Join(call, " "), madeUpNew) {
			t.Errorf("the value is in a command line: %v", call)
		}
	}
	if strings.Contains(strings.Join(e.said, "\n"), madeUpNew) {
		t.Error("the value was printed")
	}
}

func TestReplace_Made(t *testing.T) {
	e := newEstate(t)
	e.verdict = liveRefusesOld
	res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stage != StageLive || res.New != Accepted || res.Old != Refused {
		t.Errorf("result = %+v", res)
	}
	if !strings.Contains(e.onMain(), "token: ENC[AES256_GCM,data:bmV30064,") {
		t.Errorf("main does not hold a 64-character value:\n%s", e.onMain())
	}
	if e.deployed != e.git(e.origin, "rev-parse", "main") {
		t.Error("deployed another commit than the merge")
	}
	if !strings.HasPrefix(e.prBranch, "creds/replace-app-token-") {
		t.Errorf("branch = %q, so the quick lane would not see it", e.prBranch)
	}
	e.checkClean(t)
}

func TestReplace_Pasted(t *testing.T) {
	e := newEstate(t)
	e.verdict = func(e *estate, _ string) int { return 0 } // the provider takes both
	var plan Plan
	r := e.replacer()
	r.Confirm = func(p Plan) (bool, error) { plan = p; return true, nil }
	res, err := r.Replace(t.Context(), e.root, Options{Name: "app.pasted", Value: pasted})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Tested != Accepted {
		t.Errorf("asked before the provider had tested the value: %v", plan.Tested)
	}
	if res.New != Accepted || res.Old != Accepted {
		t.Errorf("result = %+v; an old value that still works must be said", res)
	}
	e.checkClean(t)
}

// Each of these must stop before anything leaves the machine.
func TestReplace_StopsBeforeGitHub(t *testing.T) {
	for _, tt := range []struct {
		name, entry, want string
		value             func() (string, error)
		setup             func(*estate, *Replacer)
	}{
		{name: "the provider refuses the new value", entry: "app.pasted", value: pasted, want: "refuses the new value",
			setup: func(e *estate, _ *Replacer) { e.verdict = func(*estate, string) int { return 3 } }},
		{name: "the provider gives no clear answer", entry: "app.pasted", value: pasted, want: "no clear answer",
			setup: func(e *estate, _ *Replacer) { e.verdict = func(*estate, string) int { return 5 } }},
		{name: "the operator says no", entry: "app.token", want: "stopped at your word",
			setup: func(_ *estate, r *Replacer) { r.Confirm = func(Plan) (bool, error) { return false, nil } }},
		{name: "a locked name", entry: "app.inner.master", value: pasted, want: "locked"},
		{name: "a name that needs two changes", entry: "app.inner.both", want: "more than one place"},
		{name: "an unknown name", entry: "app.nope", want: "no credential has"},
		{name: "an empty value", entry: "app.pasted", value: func() (string, error) { return " \n", nil }, want: "empty"},
		{name: "no value to paste", entry: "app.pasted", want: "needs a value from you"},
		{name: "the writer refuses", entry: "app.token", want: "sops refused",
			setup: func(_ *estate, r *Replacer) {
				r.Write = func(context.Context, string, string, string, string) error {
					return errors.New("sops refused the edit")
				}
			}},
		{name: "the writer changes nothing", entry: "app.token", want: "already holds",
			setup: func(_ *estate, r *Replacer) {
				r.Write = func(context.Context, string, string, string, string) error { return nil }
			}},
		{name: "the writer stores plain text", entry: "app.token", want: "not an encrypted value",
			setup: func(_ *estate, r *Replacer) {
				r.Write = func(_ context.Context, root, store, _, value string) error {
					return os.WriteFile(filepath.Join(root, store), []byte(strings.Replace(testStore, oldCipher, value, 1)), 0o600)
				}
			}},
		{name: "the writer changes another slot too", entry: "app.token", want: "also changed line 7",
			setup: func(_ *estate, r *Replacer) {
				r.Write = func(ctx context.Context, root, store, name, value string) error {
					if err := fakeWrite(ctx, root, store, name, value); err != nil {
						return err
					}
					return fakeWrite(ctx, root, store, "stray", value)
				}
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEstate(t)
			r := e.replacer()
			if tt.setup != nil {
				tt.setup(e, r)
			}
			before := e.git(e.origin, "for-each-ref")
			res, err := r.Replace(t.Context(), e.root, Options{Name: tt.entry, Value: tt.value})
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "Nothing has changed.") {
				t.Fatalf("err = %v, want %q and that nothing changed", err, tt.want)
			}
			if res.Stage != StageNothing || e.pr != nil || e.git(e.origin, "for-each-ref") != before {
				t.Errorf("something reached GitHub: %+v", res)
			}
			e.checkClean(t)
		})
	}
}

func TestReplace_PROnly(t *testing.T) {
	e := newEstate(t)
	res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token", PROnly: true})
	if err != nil || res.Stage != StageOpen || res.PullRequest == "" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if e.onMain() != strings.TrimSpace(testStore) || e.deployed != "" {
		t.Error("it went further than the pull request")
	}
	e.checkClean(t)
}

func TestReplace_WaitsForChecks(t *testing.T) {
	e := newEstate(t)
	looks := 0
	e.checks = nil
	e.onView = func(e *estate) {
		looks++
		switch looks {
		case 2:
			e.checks = []prCheck{{Name: "scan", Bucket: "pending"}}
		case 3:
			e.checks[0].Bucket = "pass"
			e.mergeState = "BLOCKED"
		case 4:
			e.mergeState = "CLEAN"
		}
	}
	if _, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"}); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(e.said, "\n")
	for _, want := range []string{"the checks to start", "Waiting for scan", "GitHub to allow the merge"} {
		if !strings.Contains(said, want) {
			t.Errorf("never said %q:\n%s", want, said)
		}
	}
}

func TestReplace_LeavesThePullRequest(t *testing.T) {
	for name, tt := range map[string]struct {
		setup func(*estate)
		want  string
	}{
		"a required check fails": {func(e *estate) { e.checks = []prCheck{{Name: "scan", Bucket: "fail"}, {Name: "b", Bucket: "pending"}} }, "a required check failed: scan"},
		"the checks never end":   {func(e *estate) { e.checks = []prCheck{{Name: "scan", Bucket: "pending"}} }, "still waiting for scan"},
		"someone pushed to it":   {func(e *estate) { e.onView = func(e *estate) { e.pr.Head = strings.Repeat("a", 40) } }, "did not make"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEstate(t)
			tt.setup(e)
			res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "is open and not merged") {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if res.Stage != StageOpen || e.onMain() != strings.TrimSpace(testStore) {
				t.Errorf("it merged: %+v", res)
			}
			e.checkClean(t)
		})
	}
}

// main moving is what broke the run this command was asked for.
func TestReplace_MainMoves(t *testing.T) {
	e := newEstate(t)
	moved, asked := false, 0
	e.onView = func(e *estate) {
		if !moved {
			moved = true
			e.otherChange()
			e.mergeState = "DIRTY"
			return
		}
		e.mergeState = "CLEAN"
	}
	r := e.replacer()
	r.Confirm = func(Plan) (bool, error) { asked++; return true, nil }
	// A made value must stay the same one across the second try.
	var values []string
	r.Write = func(ctx context.Context, root, store, name, value string) error {
		values = append(values, value)
		return fakeWrite(ctx, root, store, name, value)
	}
	if _, err := r.Replace(t.Context(), e.root, Options{Name: "app.token"}); err != nil {
		t.Fatal(err)
	}
	main := e.onMain()
	if !strings.Contains(main, "data:b3Ro") || !strings.Contains(main, "data:bmV3") {
		t.Errorf("one of the two changes was lost:\n%s", main)
	}
	if asked != 1 || e.closed != 1 || len(values) != 2 || values[0] != values[1] {
		t.Errorf("asked %d times, closed %d, wrote %d values", asked, e.closed, len(values))
	}
	e.checkClean(t)
}

func TestReplace_PutsTheOldOneBack(t *testing.T) {
	e := newEstate(t)
	e.verdict = func(e *estate, file string) int {
		if isNew(e.t, file) {
			return 3
		}
		return 0
	}
	res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
	if !errors.Is(err, ErrNewRefused) || res.Stage != StagePutBack || !strings.Contains(err.Error(), "The old value is live again.") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if e.onMain() != strings.TrimSpace(testStore) {
		t.Errorf("main does not hold the old file:\n%s", e.onMain())
	}
	if e.deployed != e.git(e.origin, "rev-parse", "main") {
		t.Error("the old value was not deployed")
	}
	e.checkClean(t)
}

// The refused value is what is live until the old one is deployed, whatever the
// second pull request is doing.
func TestReplace_PutBackFails(t *testing.T) {
	for name, tt := range map[string]struct {
		breakIt func(*estate)
		want    string
	}{
		"a check fails":  {func(e *estate) { e.checks = []prCheck{{Name: "scan", Bucket: "fail"}} }, "a required check failed: scan"},
		"the deploy too": {func(e *estate) { e.deployFail = true }, "the deploy did not finish"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEstate(t)
			e.verdict = func(e *estate, _ string) int {
				tt.breakIt(e)
				return 3
			}
			res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
			if !errors.Is(err, ErrNewRefused) {
				t.Fatalf("err = %v", err)
			}
			for _, want := range []string{tt.want, "pull/8 holds the old one", "Treat the refused value as live"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("no %q in %v", want, err)
				}
			}
			if strings.Contains(err.Error(), "Nothing is live") {
				t.Errorf("it says nothing is live: %v", err)
			}
			if res.Stage != StageLive || res.New != Refused || !strings.HasSuffix(res.PullRequest, "/pull/7") {
				t.Errorf("res = %+v", res)
			}
			e.checkClean(t)
		})
	}
}

// Someone else can push to the branch and merge it between two looks.
func TestReplace_MergedWithAnotherCommit(t *testing.T) {
	e := newEstate(t)
	e.onView = func(e *estate) {
		e.pr.State, e.pr.Head = "MERGED", strings.Repeat("a", 40)
		e.pr.MergeCommit.Oid = strings.Repeat("b", 40)
	}
	res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
	if err == nil || !strings.Contains(err.Error(), "did not make") || res.Stage != StageMerged || e.deployed != "" {
		t.Fatalf("res = %+v, deployed %q, err = %v", res, e.deployed, err)
	}
}

func TestReplace_CloseFails(t *testing.T) {
	for state, opened := range map[string]int{"open": 1, "closed": 2} {
		t.Run(state, func(t *testing.T) {
			e := newEstate(t)
			e.closeFails = state
			e.onView = func(e *estate) {
				e.mergeState = "CLEAN"
				if e.created == 1 {
					e.mergeState = "DIRTY"
				}
			}
			res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
			if e.created != opened {
				t.Errorf("%d pull requests opened, want %d", e.created, opened)
			}
			if stopped := err != nil && res.Stage == StageOpen && strings.Contains(err.Error(), "did not close"); stopped != (state == "open") {
				t.Errorf("res = %+v, err = %v", res, err)
			}
		})
	}
}

// A clone of one other branch keeps no origin/main of its own.
func TestReplace_FromASingleBranchClone(t *testing.T) {
	e := newEstate(t)
	e.git(e.root, "config", "remote.origin.fetch", "+refs/heads/develop:refs/remotes/origin/develop")
	e.git(e.root, "update-ref", "-d", "refs/remotes/origin/main")
	if _, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"}); err != nil {
		t.Fatal(err)
	}
}

// Putting the whole old file back would undo someone else's change.
func TestReplace_WillNotUndoAnotherChange(t *testing.T) {
	e := newEstate(t)
	done := false
	e.verdict = func(e *estate, _ string) int {
		if !done {
			done = true
			e.otherChange()
		}
		return 3
	}
	res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
	if err == nil || !strings.Contains(err.Error(), "could not be put back") || res.Stage != StageLive {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if !strings.Contains(e.onMain(), "data:b3Ro") {
		t.Error("the other change is gone")
	}
}

func TestReplace_DeployFails(t *testing.T) {
	e := newEstate(t)
	e.deployFail = true
	res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
	if err == nil || res.Stage != StageMerged || !strings.Contains(err.Error(), "may not be live yet") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestReplace_ARestartingServiceGetsTime(t *testing.T) {
	e := newEstate(t)
	looks := 0
	e.verdict = func(e *estate, file string) int {
		if !isNew(e.t, file) {
			return 3
		}
		if looks++; looks < 4 {
			return 5
		}
		return 0
	}
	res, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"})
	if err != nil || res.New != Accepted || res.Old != Refused {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestReplace_Cancelled(t *testing.T) {
	e := newEstate(t)
	ctx, cancel := context.WithCancel(t.Context())
	e.checks = []prCheck{{Name: "scan", Bucket: "pending"}}
	r := e.replacer()
	r.sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	res, err := r.Replace(ctx, e.root, Options{Name: "app.token"})
	if !errors.Is(err, context.Canceled) || res.Stage != StageOpen || !strings.Contains(err.Error(), "is open and not merged") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	e.checkClean(t)
}

func TestReplace_NotOnGitHub(t *testing.T) {
	e := newEstate(t)
	e.git(e.root, "remote", "set-url", "origin", "https://git.example.invalid/a/b.git")
	if _, err := e.replacer().Replace(t.Context(), e.root, Options{Name: "app.token"}); err == nil || !strings.Contains(err.Error(), "not on GitHub") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewValue(t *testing.T) {
	a, err := NewValue(MakeHex32)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewValue(MakeHex32)
	if len(a) != 64 || !isHex(a) || a == b {
		t.Error("not 32 fresh random bytes as hex")
	}
	if _, err := NewValue("rsa"); err == nil {
		t.Error("an unknown kind made a value")
	}
}

func TestAddHistory(t *testing.T) {
	e := newEstate(t)
	t.Setenv("GIT_COMMITTER_DATE", "2030-02-03T12:00:00Z")
	if err := fakeWrite(t.Context(), e.root, "secrets.sops.yaml", "app.token", madeUpNew); err != nil {
		t.Fatal(err)
	}
	e.git(e.root, "commit", "--quiet", "-am", "replace app.token")
	c := load(t, e.root)
	if err := c.AddHistory(t.Context(), e.gitCall); err != nil {
		t.Fatal(err)
	}
	token, stray := find(t, c, "app.token").Changed, find(t, c, "stray").Changed
	if token.At.UTC().Format("2006-01-02") != "2030-02-03" || token.OrEarlier {
		t.Errorf("app.token changed %v", token)
	}
	if !stray.OrEarlier || stray.At.Equal(token.At) {
		t.Errorf("stray changed %v; the first commit is as far as Git sees", stray)
	}
}

// One commit that rewrote a dozen slots re-encrypted them; it replaced none.
func TestAddHistory_MassChange(t *testing.T) {
	e := newEstate(t)
	text := "group:\n"
	for i := range massChange {
		text += fmt.Sprintf("    k%d: %s\n", i, oldCipher)
	}
	write(t, e.root, "secrets.sops.yaml", text+"sops:\n    mac: x\n")
	e.git(e.root, "commit", "--quiet", "-am", "new key")
	c := load(t, e.root)
	if err := c.AddHistory(t.Context(), e.gitCall); err != nil {
		t.Fatal(err)
	}
	if d := find(t, c, "group.k3").Changed; !d.OrEarlier || d.At.IsZero() {
		t.Errorf("changed %v, want a date marked as or earlier", d)
	}
}

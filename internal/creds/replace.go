// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package creds

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

// MakeHex32 is the one kind of value this version makes: 32 random bytes as hex.
const MakeHex32 = "hex32"

// The repository's own scripts. They hold what only it knows: how to reach a
// service, and how a deploy is started and seen to finish.
const (
	VerifyScript = "scripts/creds/verify.sh"
	DeployScript = "scripts/creds/deploy.sh"
	branchPrefix = "creds/"
)

// Verdict is what the verify script says about one value.
type Verdict int

const (
	// Unclear means no answer to rely on, so it reads as neither.
	Unclear Verdict = iota
	// Accepted means the service takes the value.
	Accepted
	// Refused means the service turns it away.
	Refused
	// NoTest means the repository has no test for this name.
	NoTest
)

func (v Verdict) String() string {
	return [...]string{"unclear", "accepted", "refused", "no test"}[v]
}

// JSON is the verdict's spelling in --json output.
func (v Verdict) JSON() string {
	return [...]string{"unclear", "accepted", "refused", "no_test"}[v]
}

// Stage is how far a replacement got. It decides what an error tells the
// operator to do next.
type Stage string

const (
	// StageNothing means nothing outside this machine has changed.
	StageNothing Stage = "nothing_changed"
	// StageOpen means the pull request is open and not merged.
	StageOpen Stage = "pull_request_open"
	// StageMerged means the new value is on main and may not be live.
	StageMerged Stage = "merged"
	// StageLive means the deploy finished.
	StageLive Stage = "live"
	// StagePutBack means the old value is live again.
	StagePutBack Stage = "put_back"
)

// Result is what a replacement did. It never holds a value.
type Result struct {
	Name        string
	Stage       Stage
	PullRequest string
	New         Verdict
	Old         Verdict
}

// Error is a replacement that stopped, and where.
type Error struct {
	Result Result
	Err    error
}

func (e *Error) Error() string {
	where := ""
	switch e.Result.Stage {
	case StageNothing:
		where = "Nothing has changed."
	case StageOpen:
		where = e.Result.PullRequest + " is open and not merged. Merge it to go on, or close it to stop. Nothing is live."
	case StageMerged:
		where = e.Result.PullRequest + " is merged, but the new value may not be live yet."
	case StageLive:
		where = "The new value is live."
		if e.Result.New == Refused {
			where = "Treat the refused value as live, and check the service now."
		}
	case StagePutBack:
		where = "The old value is live again."
	}
	return strings.TrimRight(e.Err.Error(), ". \n") + ". " + where
}

func (e *Error) Unwrap() error { return e.Err }

// Sentinels a caller tells apart.
var (
	// ErrDeclined means the operator said no at the question.
	ErrDeclined = errors.New("stopped at your word")
	// ErrNewRefused means the service turns the new value away.
	ErrNewRefused = errors.New("the service refuses the new value")
	errStoreMoved = errors.New("the encrypted file changed on main meanwhile")
)

// Replacer replaces one credential. Every step that reaches outside the machine
// goes through Run or Git, and no value ever goes into one of its arguments.
type Replacer struct {
	// Run is the command seam for gh and the repository's own scripts.
	Run Runner
	// Git runs git.
	Git Git
	// Write puts value into the named slot of an encrypted file. Its error must
	// never quote the value.
	Write func(ctx context.Context, root, store, name, value string) error
	// Failure reads a failed command's exit code and output from Run's error.
	Failure func(error) Failure
	// Say reports progress, one plain line at a time.
	Say func(string)
	// Confirm asks before anything leaves this machine.
	Confirm func(Plan) (bool, error)

	// Poll, ChecksWait and SettleWait default to 10 s, 40 min and 2 min.
	Poll, ChecksWait, SettleWait time.Duration
	// TempDir is where the scratch checkout goes; empty is the system's own.
	TempDir string

	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// Failure is what is known about a command that failed.
type Failure struct {
	ExitCode int
	Output   string
}

// Plan is what the operator says yes to.
type Plan struct {
	Entry  Entry
	Tested Verdict
	PROnly bool
}

// Options are one run's choices.
type Options struct {
	Name string
	// Value returns the new value for an entry that has no Make.
	Value func() (string, error)
	// PROnly stops once the pull request is open.
	PROnly bool
}

// NewValue makes a value of the entry's kind.
func NewValue(kind string) (string, error) {
	if kind != MakeHex32 {
		return "", errors.New("this version can't make that kind of value")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a value: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func (r *Replacer) defaults() {
	if r.Poll == 0 {
		r.Poll = 10 * time.Second
	}
	if r.ChecksWait == 0 {
		r.ChecksWait = 40 * time.Minute
	}
	if r.SettleWait == 0 {
		r.SettleWait = 2 * time.Minute
	}
	if r.Say == nil {
		r.Say = func(string) {}
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.sleep == nil {
		r.sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
}

// job is one run's scratch state.
type job struct {
	*Replacer
	root, dir string
	repo      string // owner/name on GitHub
	res       Result
	before    []byte // the store as it was, ciphertext
	after     []byte // the store as merged, ciphertext
	store     string
	trees     int
}

// Replace runs the whole change. root is the operator's checkout, which it only
// fetches in: the edit happens in a scratch worktree of origin/main.
func (r *Replacer) Replace(ctx context.Context, root string, opt Options) (Result, error) {
	r.defaults()
	j := &job{Replacer: r, root: root, res: Result{Name: opt.Name, Stage: StageNothing, New: NoTest, Old: NoTest}}
	dir, err := os.MkdirTemp(r.TempDir, "forgectl-creds-")
	if err != nil {
		return j.stop(err)
	}
	j.dir = dir
	defer j.cleanup()

	if j.repo, err = j.gitHubRepo(ctx); err != nil {
		return j.stop(err)
	}

	value, asked := "", false
	for attempt := 1; ; attempt++ {
		tree, err := j.freshTree(ctx)
		if err != nil {
			return j.stop(err)
		}
		// main's catalogue decides, not the operator's checkout, which may be old.
		cat, err := Load(tree)
		if err != nil {
			return j.stop(err)
		}
		entry, err := cat.Find(opt.Name)
		if err != nil {
			return j.stop(err)
		}
		if err := entry.CanReplace(); err != nil {
			return j.stop(err)
		}
		if value == "" {
			if value, err = j.value(entry, opt); err != nil {
				return j.stop(err)
			}
		}
		if err := j.edit(ctx, tree, entry, value); err != nil {
			return j.stop(err)
		}
		if !asked {
			tested := NoTest
			// A value made here is unknown to the service until the deploy.
			if entry.Make == "" {
				tested = j.verify(ctx, tree, entry, filepath.Join(tree, entry.Store))
				switch tested {
				case Refused:
					return j.stop(ErrNewRefused)
				case Unclear:
					return j.stop(errors.New("the service gave no clear answer about the new value"))
				case Accepted:
					r.Say("The service accepts the new value.")
				}
			}
			ok, err := r.Confirm(Plan{Entry: entry, Tested: tested, PROnly: opt.PROnly})
			if err != nil {
				return j.stop(err)
			}
			if !ok {
				return j.stop(ErrDeclined)
			}
			asked = true
		}

		merged, err := j.ship(ctx, tree, "replace "+entry.Name, opt.PROnly)
		if errors.Is(err, errStoreMoved) && attempt < 3 {
			r.Say("Another credential changed on main meanwhile. Writing this one again on top of it.")
			j.res.Stage, j.res.PullRequest = StageNothing, ""
			continue
		}
		if err != nil || opt.PROnly {
			return j.stop(err)
		}
		return j.finish(ctx, tree, entry, merged)
	}
}

// finish deploys, tests the new value and the old one, and puts the old one
// back when the service refuses the new.
func (j *job) finish(ctx context.Context, tree string, entry Entry, merged string) (Result, error) {
	j.Say("Deploying.")
	if err := j.deploy(ctx, tree, merged); err != nil {
		return j.stop(err)
	}
	j.res.Stage = StageLive

	newFile := filepath.Join(tree, entry.Store)
	oldFile, err := j.keep("old", entry.Store, j.before)
	if err != nil {
		return j.stop(err)
	}
	// A service that has just restarted may refuse for a moment.
	until := j.now().Add(j.SettleWait)
	for {
		j.res.New = j.verify(ctx, tree, entry, newFile)
		if j.res.New == Accepted || j.res.New == NoTest || !j.now().Before(until) {
			break
		}
		if err := j.sleep(ctx, j.Poll); err != nil {
			return j.stop(err)
		}
	}
	if j.res.New == Refused {
		j.Say("The service refuses the new value. Putting the old one back.")
		if err := j.putBack(ctx, entry); err != nil {
			return j.stop(fmt.Errorf("%w, and the old one could not be put back: %w", ErrNewRefused, err))
		}
		j.res.Stage = StagePutBack
		return j.stop(ErrNewRefused)
	}
	if j.res.New == Unclear {
		return j.stop(errors.New("the service gave no clear answer about the new value"))
	}
	j.res.Old = j.verify(ctx, tree, entry, oldFile)
	return j.res, nil
}

// putBack restores the store's old bytes through the same checks. Those bytes
// are right only while nobody has changed the file since.
func (j *job) putBack(ctx context.Context, entry Entry) error {
	tree, err := j.freshTree(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(tree, entry.Store)
	now, err := os.ReadFile(path) //nolint:gosec // G304: a file in this run's own scratch checkout
	if err != nil {
		return err
	}
	if !bytes.Equal(now, j.after) {
		return errStoreMoved
	}
	if err := os.WriteFile(path, j.before, 0o600); err != nil {
		return err
	}
	// ship reports on its own pull request through j.res. Until the old value is
	// deployed, what the operator needs to hear is that the refused one is live.
	live := j.res
	merged, err := j.ship(ctx, tree, "put back "+entry.Name, false)
	back := j.res.PullRequest
	j.res = live
	if err == nil {
		err = j.deploy(ctx, tree, merged)
	}
	if err != nil && back != live.PullRequest {
		return fmt.Errorf("%w (%s holds the old one)", err, back)
	}
	return err
}

func (j *job) stop(err error) (Result, error) {
	if err == nil {
		return j.res, nil
	}
	return j.res, &Error{Result: j.res, Err: err}
}

func (j *job) value(entry Entry, opt Options) (string, error) {
	if entry.Make != "" {
		return NewValue(entry.Make)
	}
	if opt.Value == nil {
		return "", errors.New("this one needs a value from you")
	}
	v, err := opt.Value()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(v) == "" {
		return "", errors.New("the value is empty")
	}
	return v, nil
}

// edit writes the slot and proves that nothing else in the file moved.
func (j *job) edit(ctx context.Context, tree string, entry Entry, value string) error {
	path := filepath.Join(tree, entry.Store)
	var err error
	if j.before, err = os.ReadFile(path); err != nil { //nolint:gosec // G304: a file in this run's own scratch checkout
		return err
	}
	if err := j.Write(ctx, tree, entry.Store, entry.Name, value); err != nil {
		return err
	}
	if j.after, err = os.ReadFile(path); err != nil { //nolint:gosec // G304: as above
		return err
	}
	j.store = entry.Store
	return onlySlotChanged(j.before, j.after, entry)
}

var (
	cipherRE = lazyregexp.New(`^\s+[A-Za-z0-9_-]+: ENC\[AES256_GCM,data:[A-Za-z0-9+/=]+,iv:[A-Za-z0-9+/=]+,tag:[A-Za-z0-9+/=]+,type:str\]\s*$`)
	bookRE   = lazyregexp.New(`^\s+(?:mac|lastmodified): `)
)

// onlySlotChanged compares ciphertext, line by line. The errors say which line,
// never what is on it.
func onlySlotChanged(before, after []byte, entry Entry) error {
	if bytes.Equal(before, after) {
		return errors.New("the slot already holds that value")
	}
	a, b := strings.Split(string(before), "\n"), strings.Split(string(after), "\n")
	if len(a) != len(b) {
		return errors.New("the edit changed how many lines the encrypted file has")
	}
	inBook, slot := false, false
	for i := range a {
		if strings.HasPrefix(a[i], "sops:") {
			inBook = true
		}
		if a[i] == b[i] {
			continue
		}
		switch {
		case i+1 == entry.Line && !inBook:
			if !cipherRE.MatchString(b[i]) {
				return fmt.Errorf("line %d of %s is not an encrypted value after the edit", i+1, entry.Store)
			}
			slot = true
		case inBook && bookRE.MatchString(a[i]) && bookRE.MatchString(b[i]):
		default:
			return fmt.Errorf("the edit also changed line %d of %s", i+1, entry.Store)
		}
	}
	if !slot {
		return errors.New("the edit did not change the slot")
	}
	return nil
}

// git runs a call that stays on this machine.
func (j *job) git(ctx context.Context, dir string, args ...string) (string, error) {
	return j.Git(ctx, false, append([]string{"-C", dir}, args...)...)
}

// remote runs a call that reaches GitHub, or may.
func (j *job) remote(ctx context.Context, dir string, args ...string) (string, error) {
	return j.Git(ctx, true, append([]string{"-C", dir}, args...)...)
}

var remoteRE = lazyregexp.New(`github\.com[:/]([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

func (j *job) gitHubRepo(ctx context.Context) (string, error) {
	url, err := j.git(ctx, j.root, "remote", "get-url", "origin")
	if err != nil {
		return "", errors.New("the repository has no `origin` remote")
	}
	m := remoteRE.FindStringSubmatch(strings.TrimSpace(url))
	if m == nil {
		return "", errors.New("the `origin` remote is not on GitHub")
	}
	return m[1], nil
}

// fetchMain updates origin/main. It names the destination, because a clone of
// one other branch maps no fetch of main to it.
func (j *job) fetchMain(ctx context.Context) error {
	_, err := j.remote(ctx, j.root, "fetch", "--quiet", "origin", "+refs/heads/main:refs/remotes/origin/main")
	return err
}

// freshTree checks out origin/main in a scratch worktree.
func (j *job) freshTree(ctx context.Context) (string, error) {
	if err := j.fetchMain(ctx); err != nil {
		return "", fmt.Errorf("fetch main: %w", err)
	}
	j.trees++
	tree := filepath.Join(j.dir, fmt.Sprintf("tree-%d", j.trees))
	if _, err := j.remote(ctx, j.root, "worktree", "add", "--quiet", "--detach", tree, "origin/main"); err != nil {
		return "", fmt.Errorf("check out main: %w", err)
	}
	return tree, nil
}

// cleanup removes the scratch worktrees and their branches. It runs after a
// cancel too, so it does not use the run's context.
func (j *job) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for i := 1; i <= j.trees; i++ {
		_, _ = j.git(ctx, j.root, "worktree", "remove", "--force", filepath.Join(j.dir, fmt.Sprintf("tree-%d", i)))
	}
	_ = os.RemoveAll(j.dir)
	_, _ = j.git(ctx, j.root, "worktree", "prune")
}

func (j *job) keep(dir, store string, data []byte) (string, error) {
	path := filepath.Join(j.dir, dir, filepath.Base(store))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, data, 0o600)
}

func (j *job) verify(ctx context.Context, tree string, entry Entry, file string) Verdict {
	_, err := j.Run.Run(ctx, "bash", filepath.Join(tree, VerifyScript), entry.Name, file)
	if err == nil {
		return Accepted
	}
	switch j.Failure(err).ExitCode {
	case 3:
		return Refused
	case 4:
		return NoTest
	default:
		return Unclear
	}
}

func (j *job) deploy(ctx context.Context, tree, commit string) error {
	if _, err := j.Run.Run(ctx, "bash", filepath.Join(tree, DeployScript), commit); err != nil {
		return errors.New("the deploy did not finish in time")
	}
	return nil
}

var slugRE = lazyregexp.New(`[^a-z0-9]+`)

// ship commits the store in tree, opens a pull request on a quick-lane branch,
// and merges it once the required checks pass. It returns the commit on main.
func (j *job) ship(ctx context.Context, tree, what string, prOnly bool) (string, error) {
	branch := branchPrefix + strings.Trim(slugRE.ReplaceAllString(strings.ToLower(what), "-"), "-") + "-" + j.now().UTC().Format("20060102-150405")
	if j.trees > 1 {
		branch += fmt.Sprintf("-%d", j.trees)
	}
	for _, args := range [][]string{
		{"switch", "--quiet", "--create", branch},
		{"add", "--", j.store},
		{"commit", "--quiet", "-m", "chore(creds): " + what},
	} {
		if _, err := j.git(ctx, tree, args...); err != nil {
			return "", fmt.Errorf("git %s: %w", args[0], err)
		}
	}
	defer func() {
		_, _ = j.git(context.WithoutCancel(ctx), tree, "switch", "--quiet", "--detach")
		_, _ = j.git(context.WithoutCancel(ctx), j.root, "branch", "--quiet", "-D", branch)
	}()
	head, err := j.git(ctx, tree, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	head = strings.TrimSpace(head)
	if _, err := j.remote(ctx, tree, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return "", fmt.Errorf("push: %w", err)
	}
	url, err := j.gh(ctx, "pr", "create", "--base", "main", "--head", branch,
		"--title", "chore(creds): "+what,
		"--body", "Opened by `forgectl creds`. It changes one encrypted value and nothing else.")
	if err != nil {
		return "", fmt.Errorf("the branch %s is on GitHub, but the pull request did not open: %w", branch, err)
	}
	url = strings.TrimSpace(url)
	j.res.Stage, j.res.PullRequest = StageOpen, url
	j.Say("Opened " + url)
	if prOnly {
		return "", nil
	}
	return j.merge(ctx, url, head)
}

func (j *job) gh(ctx context.Context, args ...string) (string, error) {
	args = append(args[:2:2], append([]string{"--repo", j.repo}, args[2:]...)...)
	return j.Run.Run(ctx, "gh", args...)
}

type prView struct {
	State       string `json:"state"`
	MergeState  string `json:"mergeStateStatus"`
	Head        string `json:"headRefOid"`
	MergeCommit struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
}

type prCheck struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
}

func (j *job) merge(ctx context.Context, url, head string) (string, error) {
	until, last := j.now().Add(j.ChecksWait), ""
	for {
		view, checks, err := j.pullRequest(ctx, url)
		wait := ""
		switch {
		case ctx.Err() != nil:
			return "", ctx.Err()
		case err != nil:
			wait = "GitHub to answer"
		case view.State == "MERGED":
			return j.merged(ctx, view, url, head)
		case view.State != "OPEN":
			j.res.Stage = StageNothing
			return "", errors.New("the pull request was closed")
		case view.Head != head:
			return "", errors.New("the pull request has a commit this run did not make")
		case view.MergeState == "DIRTY" || view.MergeState == "BEHIND":
			// Merging main in can't be right: SOPS rewrites the same lines on every
			// edit. The slot is written again on top of the new main.
			if _, err := j.gh(ctx, "pr", "close", url, "--delete-branch"); err != nil {
				// Deleting the branch can fail after the close. Without a closed pull
				// request a second try would leave two open, so it stops here.
				if view, _, again := j.pullRequest(ctx, url); again != nil || view.State != "CLOSED" {
					return "", fmt.Errorf("the encrypted file changed on main meanwhile, and the pull request did not close: %w", err)
				}
			}
			return "", errStoreMoved
		default:
			var failed []string
			failed, wait = standing(view, checks)
			if len(failed) > 0 {
				return "", fmt.Errorf("a required check failed: %s", strings.Join(failed, ", "))
			}
		}
		if wait == "" {
			if _, err := j.gh(ctx, "pr", "merge", url, "--merge", "--match-head-commit", head, "--delete-branch"); err != nil {
				// It may have merged all the same; only GitHub knows.
				if view, _, again := j.pullRequest(ctx, url); again == nil && view.State == "MERGED" {
					return j.merged(ctx, view, url, head)
				}
				return "", fmt.Errorf("GitHub did not merge it: %w", err)
			}
			view, _, err := j.pullRequest(ctx, url)
			if err != nil {
				j.res.Stage = StageMerged
				return "", fmt.Errorf("read the merge: %w", err)
			}
			return j.merged(ctx, view, url, head)
		}
		if wait != last {
			j.Say("Waiting for " + wait + ".")
			last = wait
		}
		if !j.now().Before(until) {
			return "", fmt.Errorf("still waiting for %s", wait)
		}
		if err := j.sleep(ctx, j.Poll); err != nil {
			return "", err
		}
	}
}

// merged returns the commit a merged pull request made on main. Someone else may
// have merged it, so it checks that this run's own commit is what went in.
func (j *job) merged(ctx context.Context, view prView, url, head string) (string, error) {
	j.res.Stage = StageMerged
	if view.Head != head {
		return "", errors.New("the pull request was merged with a commit this run did not make")
	}
	if len(view.MergeCommit.Oid) != 40 || !isHex(view.MergeCommit.Oid) {
		return "", errors.New("GitHub did not say which commit the merge made")
	}
	// The deploy script asks whether the live commit contains this one.
	_ = j.fetchMain(ctx)
	j.Say("Merged " + url)
	return view.MergeCommit.Oid, nil
}

func (j *job) pullRequest(ctx context.Context, url string) (prView, []prCheck, error) {
	var view prView
	out, err := j.gh(ctx, "pr", "view", url, "--json", "state,mergeStateStatus,headRefOid,mergeCommit")
	if err != nil {
		return view, nil, err
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		return view, nil, err
	}
	// gh exits non-zero while a check is pending or failed, and when there are none
	// yet. GitHub's own merge state still holds a merge back in each case.
	var checks []prCheck
	out, err = j.gh(ctx, "pr", "checks", url, "--required", "--json", "name,bucket")
	if err != nil {
		out = j.Failure(err).Output
	}
	if strings.TrimSpace(out) != "" {
		if err := json.Unmarshal([]byte(out), &checks); err != nil {
			return view, nil, err
		}
	}
	return view, checks, nil
}

// standing says which required checks failed, and what the merge waits for.
func standing(view prView, checks []prCheck) (failed []string, wait string) {
	var pending []string
	for _, c := range checks {
		switch c.Bucket {
		case "fail", "cancel":
			failed = append(failed, c.Name)
		case "pending":
			pending = append(pending, c.Name)
		}
	}
	switch {
	case len(checks) == 0:
		return failed, "the checks to start"
	case len(pending) > 0:
		return failed, strings.Join(pending, ", ")
	case view.MergeState == "CLEAN" || view.MergeState == "UNSTABLE" || view.MergeState == "HAS_HOOKS":
		return failed, ""
	default:
		return failed, "GitHub to allow the merge"
	}
}

package pr

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// fakeHost is an in-memory ReviewHost. It can hold a finished
// review and can say it cannot tell. It counts what each method was asked.
type fakeHost struct {
	rows     []HostedReview
	started  []ReviewSpec
	shells   []string
	focused  []string
	ended    []string
	asked    []ReviewKey // every key Find or List was given
	startErr error
	listErr  error
	findErr  error
	endErr   error
	hang     bool // Find waits for ctx to end
	// targets counts Target calls, whose error targetErr is.
	targets   int
	onStart   func()
	puts      int
	targetErr error
	// onCheck answers Check.
	onCheck func() error
	// unseen names reviews recorded from a host process this one cannot see.
	// List says it cannot tell about one only when it is given the name with
	// the identity its record holds (ReviewHost.List).
	unseen []string
}

func (h *fakeHost) Check(context.Context) error {
	if h.onCheck != nil {
		return h.onCheck()
	}
	return nil
}

func (h *fakeHost) Target(context.Context) (string, error) {
	if h.targetErr != nil {
		return "", h.targetErr
	}
	h.targets++
	return testHcID(h.targets, true), nil
}

func (h *fakeHost) Start(_ context.Context, spec ReviewSpec) (HostedReview, error) {
	h.started = append(h.started, spec)
	if h.onStart != nil {
		h.onStart()
	}
	if h.startErr != nil {
		return HostedReview{}, h.startErr
	}
	row := h.put(spec.Name, StateLive)
	if target, err := ParseHcReviewID(spec.Target); err == nil {
		row.ID = startedHcID(target, row.Label)
		h.rows[len(h.rows)-1] = row
	}
	return row, nil
}

func (h *fakeHost) OpenShell(_ context.Context, name, dir string) error {
	h.shells = append(h.shells, name+" in "+dir)
	return nil
}

func (h *fakeHost) List(_ context.Context, known []ReviewKey) ([]HostedReview, error) {
	h.asked = append(h.asked, known...)
	rows := slices.Clone(h.rows)
	for _, key := range known {
		if key.ID != "" && slices.Contains(h.unseen, key.Name) {
			rows = append(rows, HostedReview{ID: key.ID, Name: key.Name, State: StateUnknown})
		}
	}
	return rows, h.listErr
}

func (h *fakeHost) Find(ctx context.Context, key ReviewKey) (HostedReview, error) {
	h.asked = append(h.asked, key)
	if h.hang {
		<-ctx.Done()
		return HostedReview{}, ctx.Err()
	}
	if h.findErr != nil {
		return HostedReview{}, h.findErr
	}
	if key.ID != "" && slices.Contains(h.unseen, key.Name) {
		return HostedReview{}, errReviewStateUnknown
	}
	for _, r := range h.rows {
		if r.Name == key.Name && (key.ID == "" || sameHcReview(r.ID, key.ID)) {
			return r, nil
		}
	}
	return HostedReview{}, ErrReviewGone
}

func (h *fakeHost) Focus(_ context.Context, r HostedReview) error {
	h.focused = append(h.focused, r.Name)
	return nil
}

func (h *fakeHost) End(_ context.Context, r HostedReview) error {
	if h.endErr != nil {
		return h.endErr
	}
	h.ended = append(h.ended, r.Name)
	h.rows = slices.DeleteFunc(h.rows, func(o HostedReview) bool { return o.ID == r.ID })
	return nil
}

func (h *fakeHost) put(name string, state ReviewState) HostedReview {
	h.puts++
	label := fmt.Sprintf("t%d", h.puts)
	r := HostedReview{ID: testHcID(1000+h.puts, false), Name: name, State: state, Label: label}
	h.rows = append(h.rows, r)
	return r
}

// testHcID is a herdr-core identity numbered n, pending or started.
func testHcID(n int, pending bool) string {
	id := "hc:hc-default-session:" + strings.Repeat("c", 64) + ":" + fmt.Sprintf("%032x", n)
	if pending {
		return id
	}
	return id + fmt.Sprintf(":t%d:%d", n, 1700000000000+n)
}

var hcIDs atomic.Int64

// nextHcID is a herdr-core identity no other call returned.
func nextHcID(pending bool) string { return testHcID(int(100000+hcIDs.Add(1)), pending) }

// startedHcID is the started form of a pending identity, at address.
func startedHcID(pending HcReviewID, address string) string {
	return pending.String() + ":" + address + ":1700000000000"
}

// sameHcReview reports whether a recorded identity, pending or not, names the
// started review id does.
func sameHcReview(id, recorded string) bool {
	a, aerr := ParseHcReviewID(id)
	b, berr := ParseHcReviewID(recorded)
	return aerr == nil && berr == nil && a.Ref.Tag() == b.Ref.Tag()
}

// hostProgram is the name runnerHost's calls carry on the runner.
const hostProgram = "review-host"

// runnerHost is a fakeHost that first runs every call as a command on the
// client's runner. A test can then fail, delay or hang one by its verb, and see
// the order of host calls among the git and gh ones.
type runnerHost struct {
	*fakeHost
	run exec.Runner
}

// withRunnerHost gives a client a runnerHost over its own runner.
func withRunnerHost() Option {
	return func(c *Client) { c.host = &runnerHost{fakeHost: &fakeHost{}, run: c.run} }
}

// hostOf is the runnerHost of a client built with withRunnerHost.
func hostOf(c *Client) *runnerHost { return c.host.(*runnerHost) }

func (h *runnerHost) call(ctx context.Context, args ...string) error {
	_, err := h.run.Run(ctx, hostProgram, args...)
	return err
}

func (h *runnerHost) Check(ctx context.Context) error {
	if err := h.call(ctx, "check"); err != nil {
		return err
	}
	return h.fakeHost.Check(ctx)
}

// Start spells the spec as "start --name N --cwd D -e KEY=VALUE... -u NAME...
// -- command", the options before the terminator.
func (h *runnerHost) Start(ctx context.Context, spec ReviewSpec) (HostedReview, error) {
	args := []string{"start", "--name", spec.Name, "--cwd", spec.Dir}
	for _, e := range spec.Env {
		args = append(args, "-e", e)
	}
	for _, name := range spec.Unset {
		args = append(args, "-u", name)
	}
	if err := h.call(ctx, append(append(args, "--"), spec.Command...)...); err != nil {
		return HostedReview{}, err
	}
	return h.fakeHost.Start(ctx, spec)
}

func (h *runnerHost) OpenShell(ctx context.Context, name, dir string) error {
	if err := h.call(ctx, "shell", "--name", name, "--cwd", dir); err != nil {
		return err
	}
	return h.fakeHost.OpenShell(ctx, name, dir)
}

func (h *runnerHost) List(ctx context.Context, known []ReviewKey) ([]HostedReview, error) {
	if err := h.call(ctx, "list"); err != nil {
		return nil, err
	}
	return h.fakeHost.List(ctx, known)
}

func (h *runnerHost) Find(ctx context.Context, key ReviewKey) (HostedReview, error) {
	if err := h.call(ctx, "find", key.Name); err != nil {
		return HostedReview{}, err
	}
	return h.fakeHost.Find(ctx, key)
}

func (h *runnerHost) Focus(ctx context.Context, r HostedReview) error {
	if err := h.call(ctx, "focus", r.Label); err != nil {
		return err
	}
	return h.fakeHost.Focus(ctx, r)
}

func (h *runnerHost) End(ctx context.Context, r HostedReview) error {
	if err := h.call(ctx, "end", r.Label); err != nil {
		return err
	}
	return h.fakeHost.End(ctx, r)
}

// runReview puts the review the record at path describes on c's host, running.
func runReview(t *testing.T, c *Client, path string) HostedReview {
	t.Helper()
	bc := readRecord(t, path)
	ref, err := refFromRecord(bc)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := ParseHcReviewID(bc.WindowID)
	if err != nil {
		t.Fatalf("the %s record holds no identity to run: %v", bc.Phase, err)
	}
	h := hostOf(c)
	row := h.put(mustWindowName(t, ref), StateLive)
	row.ID = bc.WindowID
	if recorded.Pending {
		row.ID = startedHcID(recorded, row.Label)
	}
	h.rows[len(h.rows)-1] = row
	return row
}

// callsTo counts the calls to c's host with verb.
func callsTo(calls []exec.Call, verb string) int {
	n := 0
	for _, c := range calls {
		if c.Name == hostProgram && c.Args[0] == verb {
			n++
		}
	}
	return n
}

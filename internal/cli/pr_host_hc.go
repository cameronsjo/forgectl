package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/herdrapp"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/surface"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// newPrClient is the one place a command builds a pr client, so every one of
// them starts and finds reviews on herdr-core. pr.New without a host refuses
// every review.
func newPrClient(run exec.Runner, opts ...pr.Option) *pr.Client {
	return pr.New(run, append([]pr.Option{pr.WithReviewHost(newHcReviewHost(run))}, opts...)...)
}

// hcReviewHost runs `forgectl pr` reviews in herdr-core terminals. It is the
// launch path `surface launch` uses (surface.Service and the trampoline), so
// the reviewer's argv and environment reach it over a private socket and hc
// sees neither. A review is not a worker: it gets no ledger row, no pane
// identity and no parent terminal.
//
// The rule for every read is the adapter's: only hc's own answer about the
// recorded terminal, on the recorded core, proves a review gone.
type hcReviewHost struct {
	adapter func() (*hcadapter.Adapter, error)
	// answers reports whether a core is running, without starting one.
	answers func(context.Context) bool
	environ func() []string
	// space is the herdr-app space to show a new review in, or "".
	space func(context.Context) string
	// spaces holds what space answered for each Target not yet started.
	spaces sync.Map
	// hc runs the two calls the adapter's bounded runner cannot: attaching this
	// terminal, and reading a whole review.
	hc interface {
		hcadapter.InteractiveRunner
		hcadapter.EventStreamer
	}
	// out is where a finished review's text goes.
	out   io.Writer
	isTTY func() bool
	// self is the forgectl hc re-enters, "" for this executable.
	self string
}

func newHcReviewHost(run exec.Runner) *hcReviewHost {
	return &hcReviewHost{
		adapter: newHcClient,
		answers: func(ctx context.Context) bool { return hcadapter.CoreAnswers(ctx, os.Getenv) },
		environ: os.Environ,
		space:   func(ctx context.Context) string { return currentHerdrSpace(ctx, run, os.Getenv) },
		hc:      exec.OSRunner{},
		out:     os.Stdout,
		isTTY:   launch.IsInteractiveTTY,
	}
}

var errHcNeededForReviews = errors.New("reviews run in herdr-core terminals, and its hc command was not found on PATH; " +
	"install herdr-core, make sure `hc server status` works in this shell, then retry")

// killRetry is how often End asks again while a killed review is still exiting.
const killRetry = 100 * time.Millisecond

func (h *hcReviewHost) open() (*hcadapter.Adapter, error) {
	a, err := h.adapter()
	if errors.Is(err, errHcNotOnPath) {
		return nil, errHcNeededForReviews
	}
	return a, err
}

// Check refuses when hc is missing or its core does not answer. It starts a
// core when none runs, which the review would do anyway.
func (h *hcReviewHost) Check(ctx context.Context) error {
	a, err := h.open()
	if err != nil {
		return err
	}
	if _, err := a.Origin(ctx); err != nil {
		return fmt.Errorf("herdr-core did not answer, so no review can start: %w", err)
	}
	return nil
}

// Target names the core a review will start on and the tag its terminal will
// carry. It also looks up the space to show it in: the caller records the
// review as launching right before Start, and a teardown between that and
// `hc run` finds no terminal, so the slow lookup is not left for Start.
func (h *hcReviewHost) Target(ctx context.Context) (string, error) {
	a, err := h.open()
	if err != nil {
		return "", err
	}
	origin, err := a.Origin(ctx)
	if err != nil {
		return "", err
	}
	id, err := pr.PendingHcReviewID(origin.Source, origin.Server, origin.Tag)
	if err != nil {
		return "", err
	}
	h.spaces.Store(origin.Tag.String(), h.space(ctx))
	return id.String(), nil
}

// Start runs the review on the core Target named, or not at all.
func (h *hcReviewHost) Start(ctx context.Context, spec pr.ReviewSpec) (pr.HostedReview, error) {
	target, err := pr.ParseHcReviewID(spec.Target)
	if err != nil {
		return pr.HostedReview{}, notStarted(err)
	}
	return h.start(ctx, spec, target.Ref, false)
}

// OpenShell starts a shell in dir on hc and attaches this terminal to it. The
// shell stays in hc if this terminal goes away.
func (h *hcReviewHost) OpenShell(ctx context.Context, name, dir string) error {
	if !h.isTTY() {
		return fmt.Errorf("opening a shell needs a terminal; the clean room is %s", termsafe.QuotePath(dir))
	}
	target, err := h.Target(ctx)
	if err != nil {
		return err
	}
	id, err := pr.ParseHcReviewID(target)
	if err != nil {
		return err
	}
	shell := "/bin/sh"
	for _, entry := range h.environ() {
		if v, ok := strings.CutPrefix(entry, "SHELL="); ok && filepath.IsAbs(v) {
			shell = v
		}
	}
	started, err := h.start(ctx, pr.ReviewSpec{Name: name, Dir: dir, Command: []string{shell}}, id.Ref, true)
	if err != nil {
		return err
	}
	a, err := h.open()
	if err != nil {
		return err
	}
	return a.Attach(ctx, h.hc, started.Label)
}

func (h *hcReviewHost) start(ctx context.Context, spec pr.ReviewSpec, target backend.Ref, shell bool) (pr.HostedReview, error) {
	a, err := h.open()
	if err != nil {
		return pr.HostedReview{}, notStarted(err)
	}
	if err := a.LabelReview(reviewDigest(spec.Name), shell); err != nil {
		return pr.HostedReview{}, notStarted(err)
	}
	a.RequireCore(target.Server())
	space, _ := h.spaces.LoadAndDelete(target.Tag().String())
	if id, _ := space.(string); id != "" {
		if err := a.ShowInSpace(id); err != nil {
			slog.Warn("Starting the review outside the herdr-app window: its space id is not usable.", "error", err)
		}
	}
	req := surface.NewLaunchRequest(reviewDisplayName(spec.Name, target.Tag().String()), launch.Invocation{
		// PATH is an accepted source, as it always was for a review. The
		// policy's other checks on the binary still run.
		Binary: launch.ResolvedBinary{Path: spec.Command[0], Source: launch.BinaryPATH},
		Args:   spec.Command[1:],
		Env:    reviewEnvironment(h.environ(), spec),
		CWD:    spec.Dir,
	})
	req.Tag, req.Self = target.Tag(), h.self
	result, err := surface.NewService(a, surface.Policy{AllowPATHBinary: true}, "").Launch(ctx, req)
	if err != nil {
		var failed *surface.LaunchError
		if errors.As(err, &failed) && (failed.Outcome == backend.NotMutated || failed.Cleanup.Satisfied()) {
			return pr.HostedReview{}, notStarted(err)
		}
		return pr.HostedReview{}, err
	}
	return hostedReview(spec.Name, hcadapter.ReviewTerminal{Ref: result.Ref()})
}

// notStarted marks an error that proves nothing is running.
func notStarted(err error) error { return fmt.Errorf("%w: %w", pr.ErrReviewNotStarted, err) }

// reviewDropPrefixes cover every variable of a program that says where the
// launching session runs, its server and core included. A review drives none of
// them, so it needs no exceptions the way a surface launch does. forgectl's own
// hc calls still see HC_SESSION and HC_SOCKET.
var reviewDropPrefixes = []string{"HC_", "OSC7577_", "HERDR_", "CMUX_", "TMUX", "FORGECTL_"}

// reviewDrops reports whether key describes the launching session: an agent
// session, a terminal or its server, a worker, or a desk item.
// FORGECTL_DRAIN_WORKER stays, because it is a restriction and not an identity.
func reviewDrops(key string) bool {
	if key == mail.EnvDrainWorker {
		return false
	}
	return deskRunRefusedKey(key) || exec.IsRexBlockKey(key) ||
		slices.ContainsFunc(reviewDropPrefixes, func(p string) bool { return strings.HasPrefix(key, p) })
}

// reviewGitDrops are git variables gitenv.Local leaves alone, because none names
// a repository: they choose the programs git runs, the attributes and refs it
// reads, and how it takes a path or prints a diff. A git alias exports
// GIT_EXEC_PATH, and the others when git was given the matching option.
var reviewGitDrops = []string{
	"GIT_EXTERNAL_DIFF", "GIT_EXEC_PATH", "GIT_ATTR_SOURCE", "GIT_NAMESPACE", "GIT_DIFF_OPTS",
	"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS",
}

// reviewEnvironment is the reviewer's whole environment: the calling shell's
// without what describes the session it runs in, then the spec's Env, then its
// Unset. hc hands a program nothing, so what is missing here is missing for the
// reviewer.
//
// The variables that point git at a repository or configure it go as well. A
// git alias or hook exports them for its own repository, and with GIT_DIR set
// the reviewer's git would read that one instead of the workspace.
// gitenv's list covers those, and reviewGitDrops the rest that change what git
// reads. GIT_CONFIG_GLOBAL stays: it names the operator's own configuration.
func reviewEnvironment(environ []string, spec pr.ReviewSpec) []string {
	env := slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return reviewDrops(key) && !slices.Contains(spec.Keep, key)
	})
	env = launch.StripEnv(env, slices.Concat(gitenv.Unset(gitenv.Local, env), reviewGitDrops))
	set := map[string]string{"PWD": spec.Dir}
	for _, entry := range spec.Env {
		k, v, _ := strings.Cut(entry, "=")
		set[k] = v
	}
	return launch.StripEnv(launch.MergeEnv(env, set), spec.Unset)
}

// List reads every review on the core, and each recorded one the listing does
// not settle. It never starts a core: with none running, a recorded review is
// one it cannot tell about.
func (h *hcReviewHost) List(ctx context.Context, known []pr.ReviewKey) ([]pr.HostedReview, error) {
	var rows []pr.HostedReview
	a, err := h.open()
	if err != nil || !h.answers(ctx) {
		for _, key := range known {
			if key.ID != "" {
				rows = append(rows, unknownReview(key))
			}
		}
		if errors.Is(err, errHcNeededForReviews) {
			err = nil
		}
		return rows, err
	}
	server, terminals, err := a.Reviews(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(known))
	listed := make(map[string]bool, len(terminals))
	for _, key := range known {
		names[reviewDigest(key.Name)] = key.Name
	}
	for _, t := range terminals {
		name, ok := names[t.Key]
		if !ok {
			name = "pr-" + t.Key // no record: only the count needs it
		}
		if t.Unreadable {
			rows = append(rows, pr.HostedReview{Name: name, State: pr.StateUnknown, Label: t.Address})
			continue
		}
		row, err := hostedReview(name, t)
		if err != nil {
			return nil, err
		}
		listed[row.ID] = true
		rows = append(rows, row)
	}
	for _, key := range known {
		if key.ID == "" || listed[key.ID] {
			continue
		}
		row, err := settle(ctx, a, server, terminals, key)
		switch {
		case errors.Is(err, pr.ErrReviewGone):
		case err != nil:
			rows = append(rows, unknownReview(key))
		case !listed[row.ID]:
			listed[row.ID] = true
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// Find returns the one review key names. Unlike List it may start a core: after
// a reboot that is what lets hc say a recorded terminal is gone.
func (h *hcReviewHost) Find(ctx context.Context, key pr.ReviewKey) (pr.HostedReview, error) {
	a, err := h.open()
	if err != nil {
		return pr.HostedReview{}, err
	}
	if key.ID != "" {
		if id, perr := pr.ParseHcReviewID(key.ID); perr == nil && !id.Pending {
			server, cerr := a.Core(ctx)
			if cerr != nil {
				return pr.HostedReview{}, cerr
			}
			return settle(ctx, a, server, nil, key)
		}
	}
	server, terminals, err := a.Reviews(ctx)
	if err != nil {
		return pr.HostedReview{}, err
	}
	return settle(ctx, a, server, terminals, key)
}

// settle decides one review from a listing of the core server.
//
// With a recorded terminal, its address decides, whatever its labels say. With
// only the tag recorded before the launch, the tag does: hc stamps it as it
// creates the terminal, so one that carries another tag is another launch's.
// With nothing recorded, the review's own label does, and two refuse.
func settle(ctx context.Context, a *hcadapter.Adapter, server backend.ServerID, terminals []hcadapter.ReviewTerminal, key pr.ReviewKey) (pr.HostedReview, error) {
	var id pr.HcReviewID
	if key.ID != "" {
		var err error
		if id, err = pr.ParseHcReviewID(key.ID); err != nil {
			return pr.HostedReview{}, err
		}
		if !id.Ref.Server().Matches(server) {
			return pr.HostedReview{}, coreChanged(id)
		}
		if !id.Pending {
			t, err := a.LocateReview(ctx, id.Ref, server)
			if errors.Is(err, hcadapter.ErrWorkerGone) {
				return pr.HostedReview{}, fmt.Errorf("%w: hc has no terminal at its recorded address", pr.ErrReviewGone)
			}
			if err != nil {
				return pr.HostedReview{}, err
			}
			return hostedReview(key.Name, t)
		}
	}
	digest := reviewDigest(key.Name)
	var matches []hcadapter.ReviewTerminal
	for _, t := range terminals {
		if t.Unreadable && (t.Key == "" || t.Key == digest) {
			return pr.HostedReview{}, fmt.Errorf("%w: terminal %s may be this review and could not be read", hcadapter.ErrUnreadable, t.Address)
		}
		if t.Key == digest && (key.ID == "" || t.Ref.Tag() == id.Ref.Tag()) {
			matches = append(matches, t)
		}
	}
	switch len(matches) {
	case 0:
		return pr.HostedReview{}, fmt.Errorf("%w: hc lists no terminal for it", pr.ErrReviewGone)
	case 1:
		return hostedReview(key.Name, matches[0])
	}
	return pr.HostedReview{}, fmt.Errorf("%w: hc terminals %s and %s", pr.ErrReviewAmbiguous, matches[0].Address, matches[1].Address)
}

// coreChanged says what to do about a review whose core is not the one that
// answers. That is never proof that the review is gone.
func coreChanged(id pr.HcReviewID) error {
	where := "`hc ls --all` shows whether it is still running"
	if term, err := id.Ref.HcIdentity(); err == nil && !id.Pending {
		where = fmt.Sprintf("`hc get %s` shows whether it is still running", term.Terminal())
	}
	return fmt.Errorf("%w; check HC_SESSION, then %s", hcadapter.ErrCoreChanged, where)
}

// Focus attaches this terminal to a running review. hc attaches only to a live
// terminal, so a finished review's text is printed instead, which needs no
// terminal here.
func (h *hcReviewHost) Focus(ctx context.Context, review pr.HostedReview) error {
	finished := review.State == pr.StateFinished
	if !finished && !h.isTTY() {
		return fmt.Errorf("attaching needs a terminal; run `hc attach %s` in one, or read the review with `%s`",
			review.Label, readReviewCommand(review.Label))
	}
	a, err := h.open()
	if err != nil {
		return err
	}
	if !finished {
		return a.Attach(ctx, h.hc, review.Label)
	}
	var text bytes.Buffer
	if err := a.ReadHistory(ctx, h.hc, &text, review.Label); err != nil {
		return fmt.Errorf("the review has finished, but its text could not be read; try `%s`: %w", readReviewCommand(review.Label), err)
	}
	// The reviewer read someone else's code, so its text is not trusted with
	// this terminal.
	for line := range strings.SplitSeq(strings.TrimRight(text.String(), "\r\n"), "\n") {
		if _, err := fmt.Fprintln(h.out, termsafe.SafeLine(strings.TrimSuffix(line, "\r"))); err != nil {
			return err
		}
	}
	return nil
}

// readReviewCommand is how to read a whole review by hand.
func readReviewCommand(address string) string {
	return "hc read --lines " + hcadapter.HistoryLines + " " + address
}

// End ends the review's program if it still runs and removes its terminal.
func (h *hcReviewHost) End(ctx context.Context, review pr.HostedReview) error {
	ref, ok := review.Handle.(backend.Ref)
	if !ok {
		return fmt.Errorf("review %q carries no hc terminal", review.Name)
	}
	a, err := h.open()
	if err != nil {
		return err
	}
	for {
		res := a.Close(ctx, ref)
		switch res.State() {
		case backend.CloseClosed:
			return nil
		case backend.CloseAlreadyGone:
			return pr.ErrReviewGone
		}
		cause, _ := res.Cause()
		if cause.Class() != backend.FailureTargetBusy {
			return fmt.Errorf("hc terminal %s was not removed (%s): %w", review.Label, res.State(), cause)
		}
		// Killed, but still exiting. Close is safe to repeat.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(killRetry):
		}
	}
}

func hostedReview(name string, t hcadapter.ReviewTerminal) (pr.HostedReview, error) {
	term, err := t.Ref.HcIdentity()
	if err != nil {
		return pr.HostedReview{}, err
	}
	state := pr.StateLive
	if t.Finished {
		state = pr.StateFinished
	}
	return pr.HostedReview{
		ID: pr.HcReviewID{Ref: t.Ref}.String(), Name: name, State: state, Label: term.Terminal(), Handle: t.Ref,
	}, nil
}

func unknownReview(key pr.ReviewKey) pr.HostedReview {
	return pr.HostedReview{ID: key.ID, Name: key.Name, State: pr.StateUnknown}
}

// reviewDigest is the digest a review's name ends in, which is what identifies
// it (internal/pr/sessionname.go).
func reviewDigest(name string) string { return name[strings.LastIndexByte(name, '-')+1:] }

// reviewDisplayName is what hc and herdr-app show: "pr-", as much of the
// repository and number as fits in hc's 32 characters, and six characters of
// the launch's tag, because hc refuses a name another live terminal holds and
// two reviews of one PR can run at once.
func reviewDisplayName(name, tag string) string {
	const prefix, limit = "pr-", 32
	label := strings.TrimSuffix(name, "-"+reviewDigest(name))
	if parts := strings.SplitN(label, "-", 4); len(parts) == 4 { // pr-v2-r-<label>
		label = parts[3]
	}
	suffix := "-" + tag[:6]
	if room := limit - len(prefix) - len(suffix); len(label) > room {
		label = label[len(label)-room:]
	}
	return prefix + strings.Trim(label, "-") + suffix
}

// herdrSpaceTimeout bounds the question of where to show a review.
const herdrSpaceTimeout = 2 * time.Second

// currentHerdrSpace is the herdr-app space a new review shows in: the one that
// holds the caller's own terminal, else the active one. herdr-app draws a
// terminal only when it is labeled for a space. Showing it is a convenience, so
// any failure means "" and the review runs unseen.
func currentHerdrSpace(ctx context.Context, run exec.Runner, getenv func(string) string) string {
	if _, err := osexec.LookPath(herdrapp.AppBinary); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, herdrSpaceTimeout)
	defer cancel()
	app := herdrapp.NewApp(run)
	if own := getenv("HC_TERMINAL_ID"); hcadapter.ValidAddress(own) {
		if space, _, err := app.LocateTerminal(ctx, own); err == nil {
			return space
		}
	}
	spaces, err := app.Workspaces(ctx)
	if err != nil {
		slog.Debug("The review will not show in herdr-app: its spaces could not be read.", "error", err)
		return ""
	}
	for _, s := range spaces {
		if s.Focused {
			return s.WorkspaceID
		}
	}
	return ""
}

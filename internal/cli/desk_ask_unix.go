//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// deskAskStdin is where `desk ask --steps-file -` reads; tests swap it.
var deskAskStdin io.Reader = os.Stdin

// maxStepsRead caps a steps file read, one byte past the limit so an
// oversized file is refused rather than cut.
const maxStepsRead = ask.MaxSteps + 1

func runDeskAsk(cmd *cobra.Command, _ module.Deps, dirFlag string, o deskAskOpts) error {
	if strings.TrimSpace(o.title) == "" {
		return deskUsage("desk ask: --title is required")
	}
	bucket, err := ask.ParseBucket(o.bucket)
	if err != nil {
		return deskUsage("desk ask: --bucket: %w", err)
	}
	allow, err := ask.ParseKinds(o.allow)
	if err != nil {
		return deskUsage("desk ask: --allow: %w", err)
	}
	links, err := parseAskLinks(o.links)
	if err != nil {
		return deskUsage("desk ask: %w", err)
	}
	steps, err := readSteps(o.stepsFile)
	if err != nil {
		return deskUsage("desk ask: --steps-file: %w", err)
	}
	from := o.from
	if from == "" {
		from = defaultAskFrom(deskGetenv)
	}
	asker, err := deskAskerToken(deskGetenv)
	if err != nil {
		return err
	}
	remote, err := deskAsksRemoteTarget(dirFlag, deskGetenv)
	if err != nil {
		return err
	}
	if remote != nil {
		if o.notify != "" {
			return deskUsage("desk ask: --notify is refused while asks go to %s ($%s): the hc terminal is on this machine; leave --notify off and use desk watch --responses", remote.Host, deskAsksHostEnv)
		}
		var stdin io.Reader
		if o.stepsFile != "" {
			stdin = strings.NewReader(steps)
		}
		return runDeskAsksRemoteAs(cmd, remote, "desk ask", asker, askRemoteWords(o, from, o.stepsFile != ""), stdin,
			"the ask was NOT recorded, unless the connection dropped after it was sent: check forgectl desk asks before asking again")
	}
	notify, err := resolveAskNotify(o.notify, deskGetenv)
	if err != nil {
		return err
	}
	// The watch= line names the same desk; a --dir that cannot be written as
	// one shell word is refused before the ask is recorded.
	dirWords, err := deskWatchDirWords(dirFlag)
	if err != nil {
		return deskUsage("desk ask: --dir %w, so the watch= line could not name it", err)
	}
	s, _, err := openAskStore(dirFlag)
	if err != nil {
		return err
	}
	a, err := s.Add(ask.Ask{Title: o.title, Steps: steps, Bucket: bucket, Links: links, From: from, Asker: asker, UntilMerged: o.untilMerged, Notify: notify, Allow: allow})
	if errors.Is(err, ask.ErrInvalid) {
		return deskUsage("desk ask: %w", err)
	}
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if o.asJSON {
		a.Asker = shownToken(a.Asker)
		if o.watch {
			return termsafe.JSONEncoder(out).Encode(deskAskJSON{Ask: a, Watch: askWatchCommand(a.ID, 0, dirWords)})
		}
		return termsafe.JSONEncoder(out).Encode(a)
	}
	deadline := deskWatchDefaultDeadline
	if o.watch {
		deadline = 0
	}
	w := &stickyWriter{w: out}
	w.printf("id=%s\nbucket=%s\nwatch=%s\n", a.ID, a.Bucket, askWatchCommand(a.ID, deadline, dirWords))
	return w.err
}

// deskAskJSON is desk ask --json --watch: the ask's fields and the watch
// command.
type deskAskJSON struct {
	ask.Ask
	Watch string `json:"watch"`
}

// askWatchCommand is the watch= line's command for ask id.
func askWatchCommand(id string, deadline int, dirWords string) string {
	return "forgectl desk watch --responses " + id + " --deadline " + strconv.Itoa(deadline) + dirWords
}

// resolveAskNotify turns --notify into the address to record: the asker's
// own terminal, as $HC_TERMINAL_ID names it. This guards against a mistaken
// or prompt-led address, not a hostile caller: the variable is the caller's
// own environment, and a caller that sets it can also run hc send itself.
func resolveAskNotify(flag string, getenv func(string) string) (string, error) {
	if flag == "" {
		return "", nil
	}
	self := getenv("HC_TERMINAL_ID")
	if self == "" {
		return "", deskUsage("desk ask: --notify needs $HC_TERMINAL_ID, which hc sets in its terminals; outside hc, leave --notify off and use desk watch --responses")
	}
	if flag != "self" && flag != self {
		return "", deskUsage("desk ask: --notify may name only this terminal (%s); pass --notify self", self)
	}
	return self, nil
}

// defaultAskFrom names the asker from the environment: a launched worker's
// name, else the Claude session.
func defaultAskFrom(getenv func(string) string) string {
	if w := getenv("FORGECTL_WORKER"); w != "" {
		return w
	}
	if sid := getenv("CLAUDE_CODE_SESSION_ID"); len(sid) >= 8 {
		return "session " + sid[:8]
	}
	return ""
}

// parseAskLinks reads --link values: URL, or LABEL=URL split at the "=" that
// starts an http(s) URL.
func parseAskLinks(raw []string) ([]ask.Link, error) {
	links := make([]ask.Link, 0, len(raw))
	for _, v := range raw {
		l := ask.Link{URL: strings.TrimSpace(v)}
		for _, scheme := range []string{"=https://", "=http://"} {
			if i := strings.Index(v, scheme); i >= 0 {
				l = ask.Link{Label: strings.TrimSpace(v[:i]), URL: strings.TrimSpace(v[i+1:])}
				break
			}
		}
		if !ask.SafeURL(l.URL) {
			return nil, fmt.Errorf("--link %q is not an http or https URL (URL or LABEL=URL)", termsafe.SafeLineMax(v, deskQuoteMax))
		}
		links = append(links, l)
	}
	return links, nil
}

// readSteps reads the steps file, or stdin for "-".
func readSteps(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	var r io.Reader
	if path == "-" {
		r = deskAskStdin
	} else {
		f, err := os.Open(path) //nolint:gosec // G304: the caller names its own steps file
		if err != nil {
			return "", termsafe.Error(err)
		}
		defer f.Close() //nolint:errcheck // read-only
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxStepsRead))
	if err != nil {
		return "", err
	}
	if len(data) > ask.MaxSteps {
		return "", fmt.Errorf("the steps are longer than %d bytes", ask.MaxSteps)
	}
	return string(data), nil
}

func runDeskAsks(cmd *cobra.Command, _ module.Deps, dirFlag, id string, all, asJSON bool) error {
	remote, err := deskAsksRemoteTarget(dirFlag, deskGetenv)
	if err != nil {
		return err
	}
	if remote != nil {
		if id != "" && !ask.ValidID(id) {
			return deskUsage("desk asks: %q is not an ask id (ask-xxxxxxxx)", termsafe.SafeLineMax(id, deskQuoteMax))
		}
		return runDeskAsksRemote(cmd, remote, "desk asks", asksRemoteWords(id, all, asJSON), nil, "no asks were read")
	}
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return err
	}
	s, err := ask.OpenReadOnly(dir, ask.WithClock(deskNow))
	if err != nil {
		return err
	}
	items, err := s.Items()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if id != "" {
		it, ok := ask.Find(items, id)
		if !ok {
			return fmt.Errorf("desk asks: no ask %s", termsafe.SafeLineMax(id, deskQuoteMax))
		}
		if asJSON {
			return termsafe.JSONEncoder(out).Encode(shownItem(it))
		}
		return writeAskDetail(out, it)
	}
	if !all {
		kept := items[:0]
		for _, it := range items {
			if !it.State.Terminal() {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	if asJSON {
		shown := make([]ask.Item, len(items))
		for i, it := range items {
			shown[i] = shownItem(it)
		}
		return termsafe.JSONEncoder(out).Encode(shown)
	}
	return writeAskList(out, items, deskNow())
}

// writeAskList prints asks grouped by bucket, then snoozed, then answered,
// then withdrawn.
func writeAskList(out io.Writer, items []ask.Item, now time.Time) error {
	w := &stickyWriter{w: out}
	open, snoozed, closed := ask.Grouped(items)
	var answered, withdrawn []ask.Item
	for _, it := range closed {
		if it.State == ask.StateWithdrawn {
			withdrawn = append(withdrawn, it)
		} else {
			answered = append(answered, it)
		}
	}
	shown := false
	for _, b := range ask.Buckets {
		if len(open[b]) == 0 {
			continue
		}
		shown = true
		w.printf("%s\n", b.Label())
		for _, it := range open[b] {
			w.printf("  %s  %s%s\n", it.Ask.ID, safeText(it.Ask.Title), askFromSuffix(it.Ask, now))
		}
	}
	if len(snoozed) > 0 {
		shown = true
		w.printf("Snoozed\n")
		for _, it := range snoozed {
			w.printf("  %s  %s  (until %s)\n", it.Ask.ID, safeText(it.Ask.Title), it.SnoozedUntil.Local().Format("Mon Jan 2 15:04"))
		}
	}
	if len(answered) > 0 {
		shown = true
		w.printf("Answered\n")
		for _, it := range answered {
			w.printf("  %s  %s  (%s)\n", it.Ask.ID, safeText(it.Ask.Title), safeText(string(it.Answer.Kind)))
		}
	}
	if len(withdrawn) > 0 {
		shown = true
		w.printf("Withdrawn by the asker (not answered)\n")
		for _, it := range withdrawn {
			w.printf("  %s  %s  (withdrawn:%s)\n", it.Ask.ID, safeText(it.Ask.Title), responseValue(*it.Withdrawal))
		}
	}
	if !shown {
		w.printf("no open asks\n")
	}
	return w.err
}

func askFromSuffix(a ask.Ask, now time.Time) string {
	age := now.Sub(a.At).Round(time.Minute)
	if a.From == "" {
		return fmt.Sprintf("  (%s ago)", age)
	}
	return fmt.Sprintf("  (%s, %s ago)", safeText(a.From), age)
}

// writeAskDetail prints one ask in full.
func writeAskDetail(out io.Writer, it ask.Item) error {
	w := &stickyWriter{w: out}
	a := it.Ask
	w.printf("id=%s\nstate=%s\nbucket=%s\ntitle=%s\n", safeText(a.ID), it.State, safeText(string(a.Bucket)), safeText(a.Title))
	if a.From != "" {
		w.printf("from=%s\n", safeText(a.From))
	}
	if a.Notify != "" {
		w.printf("notify=%s\n", safeText(a.Notify))
	}
	kinds := make([]string, len(a.Allow))
	for i, k := range a.Allow {
		kinds[i] = string(k)
	}
	w.printf("allow=%s\n", safeText(strings.Join(kinds, ",")))
	for _, l := range a.Links {
		w.printf("link=%s %s\n", safeText(l.URL), safeText(l.Label))
	}
	if len(a.UntilMerged) > 0 {
		w.printf("until_merged=%s\n", safeText(strings.Join(a.UntilMerged, ",")))
	}
	if a.Steps != "" {
		w.printf("steps:\n")
		for _, line := range strings.Split(a.Steps, "\n") {
			w.printf("  %s\n", safeText(line))
		}
	}
	for _, r := range it.Responses {
		w.printf("response=%s %s %s%s\n", safeText(r.ID), r.At.UTC().Format(time.RFC3339), safeText(string(r.Kind)), responseDetail(r))
	}
	for _, n := range it.Notified {
		status := "ok"
		if !n.OK {
			status = "failed: " + safeText(n.Error)
		}
		w.printf("notified=%s %s %s\n", safeText(n.Response), safeText(n.Address), status)
	}
	return w.err
}

func responseDetail(r ask.Response) string {
	origin := ""
	if r.Origin != "" {
		origin = " (" + safeText(r.Origin) + ")"
	}
	return responseValue(r) + origin
}

func responseValue(r ask.Response) string {
	switch r.Kind {
	case ask.KindReply:
		return " " + safeText(strings.Join(strings.Fields(r.Text), " "))
	case ask.KindLink:
		return " " + safeText(r.URL)
	case ask.KindSnooze:
		if r.Until != nil {
			return " until " + r.Until.UTC().Format(time.RFC3339)
		}
	case ask.KindWithdrawn:
		s := " " + safeText(strings.Join(strings.Fields(r.Text), " "))
		if r.FromOther {
			s += " [by --from-other: from another session, or an ask with no asker token]"
		}
		return s
	}
	return ""
}

// shownToken cuts an asker token to its first 12 hex digits for output. The
// full token is what desk withdraw checks, so printing it would hand any
// reader a value to paste into $FORGECTL_DESK_ASKER; the prefix still tells
// askers apart and is refused as a token.
func shownToken(tok string) string {
	if len(tok) > 12 {
		return tok[:12] + "…"
	}
	return tok
}

// shownItem is it with every asker token cut for output.
func shownItem(it ask.Item) ask.Item {
	it.Ask.Asker = shownToken(it.Ask.Asker)
	it.Responses = slices.Clone(it.Responses)
	for i := range it.Responses {
		it.Responses[i].Asker = shownToken(it.Responses[i].Asker)
	}
	if it.Answer != nil {
		a := *it.Answer
		a.Asker = shownToken(a.Asker)
		it.Answer = &a
	}
	if it.Withdrawal != nil {
		w := *it.Withdrawal
		w.Asker = shownToken(w.Asker)
		it.Withdrawal = &w
	}
	return it
}

func runDeskWithdraw(cmd *cobra.Command, _ module.Deps, dirFlag, id string, o deskWithdrawOpts) error {
	if !ask.ValidID(id) {
		return deskUsage("desk withdraw: %q is not an ask id (ask-xxxxxxxx)", termsafe.SafeLineMax(id, deskQuoteMax))
	}
	if _, err := ask.NormalizeReason(o.reason); err != nil {
		return deskUsage("desk withdraw: %w", err)
	}
	token, err := deskAskerToken(deskGetenv)
	if err != nil {
		return err
	}
	remote, err := deskAsksRemoteTarget(dirFlag, deskGetenv)
	if err != nil {
		return err
	}
	if remote != nil {
		return runDeskAsksRemoteAs(cmd, remote, "desk withdraw", token, withdrawRemoteWords(id, o), nil,
			"the ask was NOT withdrawn, unless the connection dropped after it was sent: check forgectl desk asks "+id)
	}
	s, _, err := openAskStore(dirFlag)
	if err != nil {
		return err
	}
	it, saved, err := s.Withdraw(ask.WithdrawRequest{Ask: id, Reason: o.reason, Token: token, FromOther: o.fromOther})
	switch {
	case errors.Is(err, ask.ErrInvalid):
		return deskUsage("desk withdraw: %w", err)
	case errors.Is(err, ask.ErrNotAsker):
		return WithExitCode(fmt.Errorf("desk withdraw: %w", err), exitRefused)
	case err != nil:
		return fmt.Errorf("desk withdraw: %w", err)
	}
	if o.asJSON {
		v := struct {
			Response ask.Response `json:"response"`
			Item     ask.Item     `json:"item"`
		}{Response: saved, Item: shownItem(it)}
		v.Response.Asker = shownToken(v.Response.Asker)
		return termsafe.JSONEncoder(cmd.OutOrStdout()).Encode(v)
	}
	w := &stickyWriter{w: cmd.OutOrStdout()}
	w.printf("response=%s\nstate=%s\nfrom_other=%t\n", saved.ID, it.State, saved.FromOther)
	return w.err
}

func runDeskRespond(cmd *cobra.Command, _ module.Deps, dirFlag string, args []string, o deskRespondOpts) error {
	via := "cli"
	switch o.via {
	case "":
	case ask.ViaApp:
		// First, and before a remote call: the host would see only ssh's
		// environment, never this one.
		if err := deskRespondAppRefusal(cmd, o.asJSON); err != nil {
			return err
		}
		via = ask.ViaApp
	default:
		return deskUsage("desk respond: --via takes only app, got %q", termsafe.SafeLineMax(o.via, deskQuoteMax))
	}
	id, kind := args[0], ask.Kind(strings.ToLower(args[1]))
	r := ask.Response{Ask: id, Kind: kind, Via: via}
	value := ""
	if len(args) == 3 {
		value = args[2]
	}
	if kind != ask.KindDone && value == "" && slices.Contains(ask.Kinds, kind) {
		return deskUsage("desk respond: %s needs a value", kind)
	}
	switch kind {
	case ask.KindDone:
		if value != "" {
			return deskUsage("desk respond: done takes no value")
		}
	case ask.KindReply:
		r.Text = value
	case ask.KindLink:
		r.URL = value
	case ask.KindSnooze:
		d, err := parseSnooze(value)
		if err != nil {
			return deskUsage("desk respond: %w", err)
		}
		until := deskNow().Add(d)
		r.Until = &until
	default:
		return deskUsage("desk respond: %q is not done, reply, link or snooze", termsafe.SafeLineMax(args[1], deskQuoteMax))
	}
	remote, err := deskAsksRemoteTarget(dirFlag, deskGetenv)
	if err != nil {
		return err
	}
	if remote != nil {
		if !ask.ValidID(id) {
			return deskUsage("desk respond: %q is not an ask id (ask-xxxxxxxx)", termsafe.SafeLineMax(id, deskQuoteMax))
		}
		return runDeskAsksRemote(cmd, remote, "desk respond", respondRemoteWords(args, o), nil,
			"the response was NOT recorded, unless the connection dropped after it was sent: check forgectl desk asks "+id)
	}
	s, _, err := openAskStore(dirFlag)
	if err != nil {
		return err
	}
	it, saved, notifyErr, err := s.Respond(cmd.Context(), r)
	switch {
	case errors.Is(err, ask.ErrInvalid), errors.Is(err, ask.ErrNotAllowed):
		return deskUsage("desk respond: %w", err)
	case err != nil:
		return fmt.Errorf("desk respond: %w", err)
	}
	if o.asJSON {
		v := struct {
			Response    ask.Response `json:"response"`
			Item        ask.Item     `json:"item"`
			NotifyError string       `json:"notify_error,omitempty"`
		}{Response: saved, Item: shownItem(it)}
		if notifyErr != nil {
			v.NotifyError = notifyErr.Error()
		}
		return termsafe.JSONEncoder(cmd.OutOrStdout()).Encode(v)
	}
	w := &stickyWriter{w: cmd.OutOrStdout()}
	w.printf("response=%s\nstate=%s\norigin=%s\n", saved.ID, it.State, saved.Origin)
	if it.Ask.Notify != "" {
		if notifyErr != nil {
			w.printf("notified=failed %s\n", safeText(notifyErr.Error()))
		} else {
			w.printf("notified=%s\n", safeText(it.Ask.Notify))
		}
	}
	return w.err
}

// parseSnooze reads a Go duration or Nd days.
func parseSnooze(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("snooze %q is not a duration (90m, 4h, 2d)", termsafe.SafeLineMax(s, deskQuoteMax))
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("snooze %q is not a duration (90m, 4h, 2d)", termsafe.SafeLineMax(s, deskQuoteMax))
	}
	return d, nil
}

// askWatchLine is one JSON line a --responses watch prints.
type askWatchLine struct {
	Ask      string       `json:"ask"`
	Title    string       `json:"title"`
	Response ask.Response `json:"response"`
	// Offset is the log offset just past this response: --since resumes
	// after it.
	Offset int64     `json:"offset"`
	State  ask.State `json:"state"`
}

func runDeskWatchResponses(cmd *cobra.Command, _ module.Deps, dirFlag, id string, deadline int, since int64) error {
	if id != "" && !ask.ValidID(id) {
		return deskUsage("desk watch: %q is not an ask id (ask-xxxxxxxx)", termsafe.SafeLineMax(id, deskQuoteMax))
	}
	remote, err := deskAsksRemoteTarget(dirFlag, deskGetenv)
	if err != nil {
		return err
	}
	if remote != nil {
		if deadline == deskWatchDeadlineUnset {
			deadline = 0
			if !deskStdinIsTerminal() {
				deadline = deskWatchDefaultDeadline
			}
		}
		return runDeskAsksRemote(cmd, remote, "desk watch", watchResponsesRemoteWords(id, deadline, since), nil,
			"the watch stopped; run it again, with --since from the last line's offset")
	}
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return err
	}
	if dirFlag != "" {
		if _, err := shellQuote(dir); err != nil {
			return deskUsage("desk watch: --dir %w, so a resume= line could not name it", err)
		}
	}
	s, err := ask.OpenReadOnly(dir, ask.WithClock(deskNow))
	if err != nil {
		return err
	}
	keepZero := deadline == 0
	if deadline == deskWatchDeadlineUnset {
		deadline = 0
		if !deskStdinIsTerminal() {
			deadline = deskWatchDefaultDeadline
		}
	}
	signal.Ignore(syscall.SIGPIPE)
	defer signal.Reset(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	watchCtx := ctx
	if deadline > 0 {
		var cancel context.CancelFunc
		watchCtx, cancel = context.WithTimeout(ctx, time.Duration(deadline)*time.Second)
		defer cancel()
	}
	w := &stickyWriter{w: cmd.OutOrStdout()}

	// Every watch folds the whole log, so each line carries its ask's title
	// and state; only responses past the start point are printed. An ask
	// watch with no --since starts at 0 (an answer given before the watch
	// started still ends it); an unscoped one starts at the log's end, so it
	// prints responses as they arrive rather than replaying history.
	var off int64
	first := true
	asks := map[string]ask.Ask{}
	var recs []ask.Record
	var items []ask.Item
	for {
		batch, next, _, err := s.ReadFrom(off)
		if err != nil {
			return err
		}
		recs = append(recs, batch...)
		for _, rec := range batch {
			if rec.Ask != nil {
				asks[rec.Ask.ID] = *rec.Ask
			}
		}
		wasFirst := first
		if first {
			first = false
			if since < 0 {
				since = 0
				if id == "" {
					since = next
				}
			}
			if _, ok := asks[id]; id != "" && !ok {
				// The first read covers the whole log; the ask must be in it.
				return fmt.Errorf("desk watch: no ask %s", id)
			}
		}
		if wasFirst || len(batch) > 0 {
			items = ask.Fold(recs, deskNow())
		}
		for _, rec := range batch {
			r := rec.Response
			if r == nil || (id != "" && r.Ask != id) || rec.Offset <= since {
				continue
			}
			line := askWatchLine{Ask: r.Ask, Title: asks[r.Ask].Title, Response: *r, Offset: rec.Offset}
			line.Response.Asker = shownToken(line.Response.Asker)
			if it, ok := ask.Find(items, r.Ask); ok {
				line.State = it.State
			}
			var buf bytes.Buffer
			if err := termsafe.JSONEncoder(&buf).Encode(line); err != nil {
				return err
			}
			w.printf("%s", buf.String())
			if w.err != nil {
				return WithExitCode(fmt.Errorf("desk watch: stdout closed; resume with %s", responsesResume(id, rec.Offset, deadline, keepZero, dirFlag)), deskExitBrokenPipe)
			}
		}
		off = next
		if id != "" {
			if it, ok := ask.Find(items, id); ok && it.State.Terminal() {
				if it.State == ask.StateWithdrawn {
					// Fail closed: a withdrawal closes the ask but is not an
					// answer, so a caller waiting on approval must not go on.
					return WithExitCode(fmt.Errorf("desk watch: %s was withdrawn by its asker, not answered: this is not an answer or an approval (exit %d)", id, deskExitWithdrawn), deskExitWithdrawn)
				}
				return nil
			}
		}
		select {
		case <-watchCtx.Done():
			w.printf("resume=%s\n", responsesResume(id, off, deadline, keepZero, dirFlag))
			if ctx.Err() != nil {
				return WithExitCode(errors.New("desk watch: interrupted"), deskExitInterrupted)
			}
			what := "a response"
			if id != "" {
				what = id + " to be answered"
			}
			return WithExitCode(fmt.Errorf("desk watch: waited %ds for %s", deadline, what), deskExitTempFail)
		case <-time.After(deskWatchInterval):
		}
	}
}

// responsesResume is the command that continues a --responses watch.
// keepZero: the watch was given --deadline 0, and the resumed one keeps it.
func responsesResume(id string, off int64, deadline int, keepZero bool, dirFlag string) string {
	s := "forgectl desk watch --responses"
	if id != "" {
		s += " " + id
	}
	s += " --since " + strconv.FormatInt(off, 10)
	s += resumeDeadlineWords(deadline, keepZero)
	if dirFlag != "" {
		if dir, err := resolveDeskDir(dirFlag); err == nil {
			if q, err := shellQuote(dir); err == nil {
				s += " --dir " + q
			}
		}
	}
	return s
}

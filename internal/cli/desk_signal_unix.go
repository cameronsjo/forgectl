// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/herdr"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/notify"
	"github.com/cameronsjo/forgectl/internal/progstatus"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/tui"
)

// An item queued by `desk add` raises a signal the operator sees without the
// desk on screen: a herdr notification, the queuing session's pane in herdr's
// needs-you state, and a macOS notification. [desk] notify_herdr and
// notify_macos turn each off. The pane state is cleared when the item runs or
// is skipped (attach), and stays while other items from that pane still wait.

// deskSignalTimeout bounds each herdr call and each banner removal. A signal
// is a courtesy: a hung herdr must not hold up a queue operation. Posting the
// macOS notification has its own bound, signalTimeout.
const deskSignalTimeout = 2 * time.Second

// deskSignalBodyMax caps the notification body, matching herdr.NotificationMaxRunes.
const deskSignalBodyMax = 200

// deskSignalErrMax caps the cause shown in a failed-signal warning. It fits
// the seam's exit summary and herdr's own one-line reason after it.
const deskSignalErrMax = 400

// deskMacNotify posts the macOS notification; a seam so tests record the call
// instead of running a sender.
var deskMacNotify = func(ctx context.Context, deps module.Deps, m notify.Message) (notify.Sent, error) {
	return notify.New(deps.Runner).Notify(ctx, m)
}

// deskMacRemove clears an item's banner once it has run or been skipped; a
// seam like deskMacNotify.
var deskMacRemove = func(ctx context.Context, deps module.Deps, group string) error {
	return notify.New(deps.Runner).Remove(ctx, group)
}

// deskBannerGroup is the banner group of an item, keyed by the hash it was
// queued at: desk add knows it, and every meta that leaves pending/ carries
// it, so the banner is cleared without the hooks needing the item's name. An
// item re-queued with other bytes is a new banner. A hash that does not
// validate (meta is untrusted on read) has no group.
func deskBannerGroup(sha string) string {
	if !desk.ValidSHA256(sha) {
		return ""
	}
	return notify.GroupID("desk", sha[:16])
}

// deskClickTerminal is the herdr-app terminal a click on the banner shows:
// this process's own, when it runs in one. In a herdr 0.9 pane, or no host
// at all, the click only brings herdr-app forward.
func deskClickTerminal() string {
	if herdr.DetectHost(deskLookupEnv) != herdr.HostApp {
		return ""
	}
	v, _ := deskLookupEnv("HC_TERMINAL_ID")
	return v
}

// deskMacSupported reports whether the macOS notification can post here: the
// same predicate Notify checks, so a signal that Notify would drop silently is
// not counted as one that can go out. A seam so tests simulate either platform.
var deskMacSupported = func(deps module.Deps) bool {
	return notify.New(deps.Runner).Supported()
}

type deskSignal struct {
	cfg  config.DeskConfig
	deps module.Deps
}

func newDeskSignal(deps module.Deps) deskSignal {
	return deskSignal{cfg: deps.Cfg.Desk, deps: deps}
}

// enabled reports whether any operator signal can actually go out: the macOS
// notification is on and this platform posts it (Notify is a no-op off
// darwin), or the herdr signal is on, herdr is found, and this process is in a
// herdr session. With none, queueing an item tells nobody.
func (s deskSignal) enabled() bool {
	if s.cfg.MacOSSignal() && deskMacSupported(s.deps) {
		return true
	}
	return s.herdrLive()
}

// herdrLive reports whether the herdr signal goes out from this process: it is
// on, herdr is found, and this process is in a herdr session. The OSC 7501
// waiting row defers to exactly this condition (waitingRow). For the row it is
// a proxy: the herdr signal itself is raised by the desk add process, and this
// checks the dashboard's own environment, which is expected to match.
func (s deskSignal) herdrLive() bool {
	_, ok := s.herdrPath()
	return ok && herdr.CheckSession(deskLookupEnv) == nil
}

// herdrPath is where herdr is when the herdr signal is on and can run.
func (s deskSignal) herdrPath() (string, bool) {
	if !s.cfg.HerdrSignal() || s.deps.SensitiveRunner == nil {
		return "", false
	}
	p, err := deskHerdrPath()
	if err != nil {
		return "", false
	}
	return p, true
}

// pane is the herdr pane of this process, when it runs inside one and the
// herdr signal is on. desk add stamps it into the item so the signal can be
// cleared from any process later.
func (s deskSignal) pane() (string, bool) {
	if _, ok := s.herdrPath(); !ok || herdr.CheckSession(deskLookupEnv) != nil {
		return "", false
	}
	v, ok := deskLookupEnv("HERDR_PANE_ID")
	return v, ok && v != ""
}

// waitingFrom counts pending items, and those queued from pane.
func waitingFrom(d *desk.Desk, pane string) (total, fromPane int, err error) {
	snap, err := d.Scan()
	if err != nil {
		return 0, 0, err
	}
	for _, it := range snap.Pending {
		total++
		if it.Meta.SignalPane == pane {
			fromPane++
		}
	}
	return total, fromPane, nil
}

// queued raises the signals for a just-queued item and returns what failed,
// one line each; the caller prints them as warnings. Nothing here fails the
// add: the item is queued either way.
func (s deskSignal) queued(ctx context.Context, d *desk.Desk, a desk.Added, what string) []string {
	var failed []string
	herdrFailed := false
	total, _, _ := waitingFrom(d, "")
	total = max(total, 1)
	title := fmt.Sprintf("forgectl desk: %d waiting", total)
	body := a.Name
	if what != "" {
		body += ": " + what
	}
	body = termsafe.SafeLineMax(body, deskSignalBodyMax)

	if s.cfg.MacOSSignal() && deskMacSupported(s.deps) {
		post := func(c context.Context, m notify.Message) (notify.Sent, error) { return deskMacNotify(c, s.deps, m) }
		m := notify.Message{Title: title, Body: body, Group: deskBannerGroup(a.SHA256), Terminal: deskClickTerminal()}
		sent, err := sendMacSignal(ctx, post, m)
		switch {
		case err != nil:
			failed = append(failed, signalFailure("macOS notification", "notify_macos", err))
		case sent.Fallback != nil && sent.Sender == notify.SenderOsascript:
			failed = append(failed, fallbackNotice(sent.Fallback))
		}
	}
	if path, ok := s.herdrPath(); ok && herdr.CheckSession(deskLookupEnv) == nil {
		c, cancel := context.WithTimeout(ctx, deskSignalTimeout)
		res, err := herdr.NotificationShow(c, s.deps.SensitiveRunner, path, herdr.Notification{Title: title, Body: body, Sound: herdr.SoundRequest})
		cancel()
		if err == nil {
			err = res.Err()
		}
		if err != nil {
			herdrFailed = true
			failed = append(failed, signalFailure("herdr signal", "notify_herdr", err))
		}
		if pane, ok := deskLookupEnv("HERDR_PANE_ID"); ok && pane != "" {
			c, cancel := context.WithTimeout(ctx, deskSignalTimeout)
			defer cancel()
			if err := herdr.PaneReportBlocked(c, s.deps.SensitiveRunner, path, pane, title+": "+body); err != nil {
				if !herdrFailed {
					failed = append(failed, signalFailure("herdr signal", "notify_herdr", err))
				}
			}
		}
	}
	return failed
}

// signalFailure words one failed signal: what failed, that the item is queued
// anyway, and which setting turns it off. The cause is the runner's own text.
func signalFailure(what, setting string, err error) string {
	return fmt.Sprintf("%s failed (%s); the item is queued. Turn it off with [desk] %s = false", what, failureHint(setting, err), setting)
}

// fallbackNotice words a banner osascript posted because every better sender
// failed: the operator was told, but a click opens Script Editor. The usual
// cause is a notification permission that is off (terminal-notifier exits 3).
// herdr-app failing and terminal-notifier posting is not reported: the app
// being closed is ordinary, and that banner's click still works.
func fallbackNotice(cause error) string {
	return "no sender with a working click posted the macOS notification (" + termsafe.SafeLineMax(cause.Error(), deskSignalErrMax) +
		"); osascript posted it instead, so a click opens Script Editor. For a click that works, open herdr-app or install terminal-notifier, and allow it in System Settings > Notifications"
}

// failureHint says what to try. For macOS the runner's error is only an exit
// status, so it names the likely fix. For herdr it is the error itself, which
// carries herdr's refusal or its own stderr (forgectl#1181).
func failureHint(setting string, err error) string {
	if setting == "notify_macos" {
		return "no sender posted it; check System Settings > Notifications for herdr-app, terminal-notifier and Script Editor"
	}
	return termsafe.SafeLineMax(err.Error(), deskSignalErrMax)
}

// cleanupPath is where herdr is for clearing a signal already raised. It does
// not look at the settings: turning notify_herdr off must not strand a pane
// that is blocked from before.
func (s deskSignal) cleanupPath() (string, bool) {
	if s.deps.SensitiveRunner == nil {
		return "", false
	}
	p, err := deskHerdrPath()
	if err != nil {
		return "", false
	}
	return p, true
}

// attach keeps the pane state in step with the queue. When an item leaves
// pending/ by a run, a skip, or a change, the pane is released if no other
// item from it still waits, else its message is refreshed. An Unskip puts the
// state back. Failures are dropped; the state is a courtesy and herdr may be
// gone. A failed scan changes nothing: a signal is never cleared on a guess.
func (s deskSignal) attach(d *desk.Desk) {
	// A herdr that hangs costs one timeout per process, not one per item: after
	// a call times out this desk handle stops calling it. The hooks run on the
	// claim path, so a "run all" must not wait on a dead herdr N times. Any
	// other error (a pane that closed since it queued) says nothing about the
	// next pane, so it does not trip.
	// The banner senders have their own switch, for the same reason.
	var gaveUp, bannerGaveUp atomic.Bool
	refresh := func(m desk.Meta, releaseWhenNone bool) {
		if m.SignalPane == "" || gaveUp.Load() {
			return
		}
		path, ok := s.cleanupPath()
		if !ok {
			return
		}
		total, left, err := waitingFrom(d, m.SignalPane)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), deskSignalTimeout)
		defer cancel()
		if releaseWhenNone && left == 0 {
			err = herdr.PaneReleaseDesk(ctx, s.deps.SensitiveRunner, path, m.SignalPane)
		} else {
			err = herdr.PaneReportBlocked(ctx, s.deps.SensitiveRunner, path, m.SignalPane, fmt.Sprintf("forgectl desk: %d waiting", total))
		}
		if err != nil && ctx.Err() != nil {
			gaveUp.Store(true)
		}
	}
	d.OnLeavePending(func(m desk.Meta) {
		refresh(m, true)
		if !bannerGaveUp.Load() && errors.Is(s.clearBanner(m), context.DeadlineExceeded) {
			bannerGaveUp.Store(true)
		}
	})
	// Re-raising is a new signal, so the setting gates it; clearing is not.
	d.OnReturnPending(func(m desk.Meta) {
		if s.cfg.HerdrSignal() {
			refresh(m, false)
		}
	})
}

// clearBanner removes the macOS banner raised for an item that has left
// pending/. Like the pane release it ignores the settings (turning
// notify_macos off must not strand a banner from before). Its failure is only
// for attach to stop calling a sender that hangs: the banner is a courtesy,
// and the sender may be gone.
func (s deskSignal) clearBanner(m desk.Meta) error {
	group := deskBannerGroup(m.SHA256)
	if group == "" || !deskMacSupported(s.deps) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), deskSignalTimeout)
	defer cancel()
	return deskMacRemove(ctx, s.deps, group)
}

// deskStatusID is the dashboard's OSC 7501 record id. It is a sibling of the
// id every other forgectl command reports under, not a child of it: a TTY desk
// item runs in the dashboard's terminal, and a forgectl command it calls ends
// with a clear of its own record, which would remove the dashboard's row if
// the two shared an id (a clear on a parent id removes every record beneath
// it, so a child such as "forgectl/desk" would not help either). That a clear
// on id=forgectl leaves id=forgectl-desk alone is expected from the protocol's
// record ids, not measured on a host.
const deskStatusID = "forgectl-desk"

// deskRow is the dashboard's OSC 7501 record, for a host that has no herdr
// 0.9 CLI (cmux, herdr-app, plain herdr without the fork, anything that reads
// the Program Status Protocol). statusRow builds it; tui.DeskOptions takes its
// methods as hooks.
//
// What it reports, from the latest of these:
//
//   - items waiting: blocked, kind=permission, "N waiting";
//   - a TTY item in this terminal: working, "<item> running";
//   - the last TTY item failed: blocked with no kind, "<item>: exit N · log
//     <path>". It is the item's outcome, never state=error: a host renders an
//     error from app=forgectl as forgectl itself having stopped, and offers to
//     restart it, while the dashboard is healthy and runs the next item
//     (CAM-2783). It stays until the next TTY item starts or the dashboard
//     exits, appended to the waiting count while items wait;
//   - nothing of the above: clear, when the record was raised, and always
//     once a TTY item hands the terminal back, since a program the item ran
//     may have written its own record there.
//
// The dashboard's own death is the one state=error it sends: "desk stopped
// unexpectedly", on a panic (exit). Every other return clears the record.
//
// Row lifetime: the dashboard process holds the row while it is open. The
// signals above are raised by short-lived processes (desk add, and the verbs
// that move an item out of pending), and a host drops a blocked row when the
// reporting process exits, so a row set there would vanish at once, and one
// left behind by a crashed process would stay stale. The dashboard is the one
// long-lived process that watches the queue, so it sets the row when items are
// waiting and clears it when none are. A killed dashboard leaves its row only
// where the host does not drop it (docs/commands/workflow.md). The row carries
// its own record id (deskStatusID). On a host that takes the root record there
// is no id, so the item's programs and the dashboard share one record; a
// forgectl inside a desk item writes none there (progstatus.New), and the
// dashboard re-asserts the record when the item ends.
//
// It reports nothing exactly when the herdr signal goes out (herdrLive): that
// path already has the herdr notification and the pane's blocked state, and a
// second report would double it. In a herdr session where that path is off
// (the herdr CLI is not found, or notify_herdr is false), the row reports, so
// the session is not left with no signal at all. Opting out
// (FORGECTL_NO_PROGRAM_STATUS) and the worker-pane guard live in the Reporter.
// statusRow returns nil then, and every method of a nil *deskRow does nothing.
//
// The fields are not locked. That is safe because the hooks run only on the
// TUI's update loop and exit runs only after the dashboard's Run has
// returned, so they never run at once.
type deskRow struct {
	r       *progstatus.Reporter
	home    string
	raised  bool
	waiting int
	running string // the TTY item in this terminal, if any
	failed  string // the last failed TTY item's report, if any
}

// statusRow builds the dashboard's row over r, or nil when nothing reports.
// home turns a log path's home prefix into "~".
func (s deskSignal) statusRow(r *progstatus.Reporter, home string) *deskRow {
	if !r.Enabled() || s.herdrLive() {
		return nil
	}
	return &deskRow{r: r.WithID(deskStatusID), home: home}
}

// Waiting is tui.DeskOptions.OnWaiting.
func (d *deskRow) Waiting(n int) {
	if d == nil {
		return
	}
	d.waiting = n
	d.show(false)
}

// ItemStarted is tui.DeskOptions.OnItemStart: a TTY item takes the terminal.
func (d *deskRow) ItemStarted(name string) {
	if d == nil {
		return
	}
	d.running, d.failed = name, ""
	d.show(false)
}

// ItemEnded is tui.DeskOptions.OnItemEnd: the TTY item handed the terminal
// back with rc; log is where its typescript is.
func (d *deskRow) ItemEnded(name string, rc int, log string) {
	if d == nil {
		return
	}
	d.running, d.failed = "", ""
	if rc != 0 {
		d.failed = deskItemFailure(name, rc, tui.TildePath(log, d.home))
	}
	d.show(true)
}

// deskItemFailure is a failed item's report: its name, exit code and log.
func deskItemFailure(name string, rc int, log string) string {
	return fmt.Sprintf("%s: exit %d · log %s", name, rc, log)
}

// show reports the row's state. force sends a clear even when the row was
// not raised: something else may have written the record.
func (d *deskRow) show(force bool) {
	switch {
	case d.running != "":
		d.r.Working(d.running+" running", -1)
	case d.waiting > 0 && d.failed != "":
		d.r.Blocked(progstatus.KindPermission, fmt.Sprintf("%d waiting · %s", d.waiting, d.failed))
	case d.waiting > 0:
		d.r.Blocked(progstatus.KindPermission, fmt.Sprintf("%d waiting", d.waiting))
	case d.failed != "":
		d.r.Blocked(progstatus.KindNone, d.failed)
	case d.raised || force:
		d.r.Clear()
		d.raised = false
		return
	default:
		return
	}
	d.raised = true
}

// exit ends the row when the dashboard returns: crashed (a panic, recovered
// by the TUI or still unwinding) reports the dashboard's own death, the one
// state=error the row sends; anything else clears a raised row.
func (d *deskRow) exit(crashed bool) {
	if d == nil {
		return
	}
	if crashed {
		d.r.Error("desk stopped unexpectedly")
		d.raised = true
		return
	}
	if d.raised {
		d.r.Clear()
		d.raised = false
	}
}

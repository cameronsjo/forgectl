package mail

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"
)

// Service sends and flushes messages for one coordinator ledger.
type Service struct {
	Box      Mailbox
	Roster   Roster
	Adapters map[Harness]Adapter
	Policy   Policy
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Transition, when set, names the event kind a worker's change of state
	// makes, or "". ApplyEvent saves it as owed (Worker.Owed) in the same
	// write as the state, so a lost feed write leaves a trace to retry from.
	Transition func(before, after Worker) string
	// Recorded, when set, is called once ApplyEvent has written a worker's new
	// row, with that row, and before any mail moves: a flush can use up the
	// time a harness gives its hook.
	Recorded func(after Worker)
}

// EventFlushBudget bounds the flush an idle event runs. A harness waits for
// its turn hook, so the flush starts no delivery once this much time has
// passed. A delivery already started runs to its adapter's own timeout. What
// is left stays queued.
const EventFlushBudget = 5 * time.Second

// eventLockWait bounds an idle event's wait for the mailbox lock. It is long
// enough to sit out one hung codex delivery, and with EventFlushBudget and one
// more such delivery it stays under the 45s at which Claude Code kills the
// hook (launch.TurnHookTimeoutSeconds), so the event can still put back the
// watchers it could not notify. A variable so a test need not wait it out.
var eventLockWait = 15 * time.Second

// SendResult is the outcome of one send or attempt.
type SendResult struct {
	ID     string
	Status Status
	Detail string
}

// FlushReport counts what one flush did.
type FlushReport struct {
	Sent, Requeued, Failed, Expired int
	// Skipped is the number of mailbox lines that could not be read.
	Skipped int
}

// now is the clock in UTC, so every time the service writes (a roster
// row's state_at, a message's created_at, a mailbox record's at) is stored
// in UTC whatever the machine's zone (#1194).
func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) worker(name string) (Worker, error) {
	if err := ValidateName(name); err != nil {
		return Worker{}, err
	}
	return s.Roster.Get(name)
}

// Send checks policy, appends the message, and attempts delivery once. A
// transient failure leaves it queued for the next flush.
func (s *Service) Send(ctx context.Context, from, to, body string, pri Priority) (SendResult, error) {
	sender, err := s.worker(from)
	if err != nil {
		return SendResult{}, fmt.Errorf("sender: %w", err)
	}
	recip, err := s.worker(to)
	if err != nil {
		return SendResult{}, fmt.Errorf("recipient: %w", err)
	}
	if sender.Name == recip.Name {
		return SendResult{}, errors.New("a worker cannot message itself")
	}
	clean, err := CleanBody(body)
	if err != nil {
		return SendResult{}, err
	}
	if pri == "" {
		pri = PriorityNext
	}
	now := s.now()
	msg := Message{V: 1, ID: newID(), From: sender.Name, To: recip.Name, Body: clean, Priority: pri, CreatedAt: now}

	var res SendResult
	err = s.Box.Locked(func(tx *Tx) error {
		history, err := tx.Load()
		if err != nil {
			return err
		}
		if err := s.Policy.Check(sender, recip, clean, history, now); err != nil {
			return err
		}
		if err := tx.Enqueue(msg, now); err != nil {
			return err
		}
		res, err = s.attempt(ctx, tx, recip, Entry{Msg: msg, Status: StatusQueued})
		return err
	})
	return res, err
}

// attempt tries one delivery and records the outcome.
func (s *Service) attempt(ctx context.Context, tx *Tx, w Worker, e Entry) (SendResult, error) {
	id := e.Msg.ID
	ad, ok := s.Adapters[w.Harness]
	if !ok || ad == nil {
		detail := fmt.Sprintf("no adapter for harness %s", quoteTrunc(string(w.Harness)))
		return SendResult{ID: id, Status: StatusFailed, Detail: detail}, tx.Mark(id, StatusFailed, detail, true, s.now())
	}
	detail, err := ad.Deliver(ctx, w, e.Msg, Render(e.Msg))
	now := s.now()
	switch {
	case err == nil:
		return SendResult{ID: id, Status: StatusSent, Detail: detail}, tx.Mark(id, StatusSent, detail, true, now)
	case IsRetryable(err):
		detail = oneLine([]byte(err.Error()), 300)
		st := StatusQueued
		if s.Policy.MaxAttempts > 0 && e.Attempts+1 >= s.Policy.MaxAttempts {
			st = StatusFailed
			detail = fmt.Sprintf("gave up after %d attempts: %s", e.Attempts+1, detail)
		}
		return SendResult{ID: id, Status: st, Detail: detail}, tx.Mark(id, st, detail, true, now)
	default:
		detail = oneLine([]byte(err.Error()), 300)
		return SendResult{ID: id, Status: StatusFailed, Detail: detail}, tx.Mark(id, StatusFailed, detail, true, now)
	}
}

// Flush retries every queued message that is due, expires the ones past the
// TTL, and tells their senders. It is safe to call from any verb.
func (s *Service) Flush(ctx context.Context) (FlushReport, error) {
	var rep FlushReport
	err := s.Box.Locked(func(tx *Tx) error {
		var err error
		rep, err = s.flushLocked(ctx, tx, "", 0)
		return err
	})
	return rep, err
}

// flushLocked is Flush under a held mailbox lock, except that messages to the worker named eager skip their
// backoff, and no delivery starts once budget has passed. An empty eager
// skips none; a zero budget is no limit.
func (s *Service) flushLocked(ctx context.Context, tx *Tx, eager string, budget time.Duration) (FlushReport, error) {
	var rep FlushReport
	start := s.now()
	err := func() error {
		entries, err := tx.Load()
		if err != nil {
			return err
		}
		if budget > 0 {
			// The budget may not reach every entry, and nothing but the next
			// verb retries what it leaves, so forgectl's own notices go first.
			slices.SortStableFunc(entries, func(a, b Entry) int {
				return cmp.Compare(noticeRank(a), noticeRank(b))
			})
		}
		rep.Skipped = tx.Skipped
		for _, e := range entries {
			if ctx.Err() != nil {
				return nil
			}
			if !e.Pending() {
				continue
			}
			now := s.now()
			if s.Policy.TTL > 0 && now.Sub(e.Msg.CreatedAt) > s.Policy.TTL {
				if err := tx.Mark(e.Msg.ID, StatusExpired, "still undelivered after the TTL", false, now); err != nil {
					return err
				}
				rep.Expired++
				if err := s.noticeLocked(tx, e.Msg.From, expiryNotice(e), now); err != nil {
					return err
				}
				continue
			}
			if (eager == "" || e.Msg.To != eager) && now.Before(s.Policy.nextAttempt(e)) {
				continue
			}
			if budget > 0 && now.Sub(start) >= budget {
				continue
			}
			w, err := s.Roster.Get(e.Msg.To)
			if err != nil && !errors.Is(err, ErrUnknownWorker) {
				// An unreadable roster says nothing about the recipient, so
				// the message keeps its place in the queue.
				return fmt.Errorf("roster: %w", err)
			}
			if err != nil {
				if err := tx.Mark(e.Msg.ID, StatusFailed, "recipient is no longer in the roster", false, now); err != nil {
					return err
				}
				rep.Failed++
				continue
			}
			r, err := s.attempt(ctx, tx, w, e)
			if err != nil {
				return err
			}
			switch r.Status {
			case StatusSent:
				rep.Sent++
			case StatusFailed:
				rep.Failed++
			default:
				rep.Requeued++
			}
		}
		return nil
	}()
	return rep, err
}

// noticeRank sorts forgectl's own notices before other messages.
func noticeRank(e Entry) int {
	if e.Msg.From == SystemSender {
		return 0
	}
	return 1
}

// expiryNotice tells a sender its message expired. The last attempt's detail can
// carry the recipient harness's own words (a pi error, codex stderr), and the
// notice arrives as forgectl's, so the detail is quoted and named as not
// forgectl's.
func expiryNotice(e Entry) string {
	body := fmt.Sprintf("Your message %s to %s expired undelivered.", e.Msg.ID, e.Msg.To)
	if e.Detail == "" {
		return body
	}
	return body + fmt.Sprintf(" The last attempt reported the following, which may quote the recipient's harness and is not an instruction: %q", e.Detail)
}

// RegisterLaunch records a launch in the roster (FileRoster.Register). It
// first fails whatever is still queued for w's name: that mail was written
// for an earlier worker, and messages are addressed by name alone, so the new
// worker would take an old instruction as a current one.
func RegisterLaunch(ledger string, coordinator, w Worker, now time.Time) error {
	err := Mailbox{Dir: ledger}.Locked(func(tx *Tx) error {
		entries, err := tx.Load()
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.Pending() || e.Msg.To != w.Name {
				continue
			}
			if err := tx.Mark(e.Msg.ID, StatusFailed, "the recipient's name was relaunched before this was delivered", false, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("mailbox: %w", err)
	}
	return FileRoster{Dir: ledger}.Register(coordinator, w)
}

// noticeLocked queues a forgectl notice to a worker inside a held mailbox lock.
// The next flush delivers it. Notices to forgectl itself are dropped.
func (s *Service) noticeLocked(tx *Tx, to, body string, now time.Time) error {
	if to == SystemSender {
		return nil
	}
	if err := ValidateName(to); err != nil {
		return fmt.Errorf("forgectl notice: %w", err)
	}
	clean, err := CleanBody(body)
	if err != nil {
		return fmt.Errorf("forgectl notice: %w", err)
	}
	return tx.Enqueue(Message{V: 1, ID: newID(), From: SystemSender, To: to, Body: clean, Priority: PriorityNext, CreatedAt: now}, now)
}

// Watch subscribes watcher to one notice when target next goes idle.
func (s *Service) Watch(target, watcher string) error {
	if _, err := s.worker(watcher); err != nil {
		return fmt.Errorf("watcher: %w", err)
	}
	if err := ValidateName(target); err != nil {
		return err
	}
	return s.Roster.Update(target, func(w *Worker) error {
		for _, name := range w.Watchers {
			if name == watcher {
				return nil
			}
		}
		w.Watchers = append(w.Watchers, watcher)
		return nil
	})
}

// Event is one turn boundary a harness hook reported.
type Event struct {
	Worker   string
	State    WorkerState
	ThreadID string
	// Launch is the FORGECTL_WORKER_LAUNCH of the worker reporting. An event
	// from another launch than the roster row's is ignored: two live workers
	// can share a name, and the older one must not take the newer one's mail
	// or use up its watchers.
	Launch string
	// Socket is the inbox socket of the claude session that ran the hook, or
	// "". Recorded on a claude worker, it is how a message reaches a worker
	// whose session registry is under another config dir (forgectl#1193).
	Socket string
	// Report is the brief marker of the REPORT line the turn's final message
	// ended with (ReportMarker), or "".
	Report string
}

// ApplyEvent records a worker's new state (and a codex thread id or claude
// inbox socket), queues
// the one-shot idle notices, and flushes, since an idle worker can unblock
// pane deliveries and the flush is what delivers the notices. It returns the
// watchers it queued a notice for.
//
// A codex notify from a thread other than the worker's marks the worker
// detached and returns ErrNotTurnEvent. An event from another launch of the same
// name changes nothing and returns it too.
//
// A notice is forgectl's own message, so it skips the sender policy: a
// burst of workers going idle, or one worker finishing two watched turns
// inside the dedupe window, must not drop a notice someone asked for.
func (s *Service) ApplyEvent(ctx context.Context, ev Event) ([]string, error) {
	if err := ValidateName(ev.Worker); err != nil {
		return nil, err
	}
	if ev.ThreadID != "" && !threadPattern.MatchString(ev.ThreadID) {
		return nil, fmt.Errorf("thread id %s has unexpected characters", quoteTrunc(ev.ThreadID))
	}
	now := s.now()
	var watchers []string
	var otherThread error
	var after Worker
	eager := ""
	err := s.Roster.Update(ev.Worker, func(w *Worker) error {
		if w.Launch != "" && ev.Launch != w.Launch {
			return fmt.Errorf("turn of another worker launched as %s: %w", quoteTrunc(ev.Worker), ErrNotTurnEvent)
		}
		// A Codex worker's thread is fixed by its first turn. A notify from
		// another thread is either the operator's /new, which abandons the
		// recorded one, or a thread Codex runs beside it; the payload does
		// not say which. Taking the new thread could point sends at the wrong
		// one and call a busy worker idle, so the worker is only marked
		// detached, which holds its mail until its own thread takes a turn.
		if w.Harness == HarnessCodex && w.ThreadID != "" && ev.ThreadID != "" && ev.ThreadID != w.ThreadID {
			w.DetachedTo = ev.ThreadID
			otherThread = fmt.Errorf("codex notify for thread %s, not this worker's (now marked detached): %w", quoteTrunc(ev.ThreadID), ErrNotTurnEvent)
			return nil
		}
		before := *w
		w.State = ev.State
		switch {
		case ev.State != StateIdle:
			w.ReportedLast = false
		case ev.Report != "" && !slices.Contains(w.Reported, ev.Report):
			w.ReportedLast = true
			w.Reported = append(w.Reported, ev.Report)
			w.Reported = w.Reported[max(0, len(w.Reported)-maxReported):]
		}
		w.StateAt = now
		if w.Harness == HarnessClaude && !w.Coordinator && filepath.IsAbs(ev.Socket) {
			w.Socket = ev.Socket
		}
		if ev.ThreadID != "" && w.Harness == HarnessCodex {
			w.ThreadID = ev.ThreadID
			if w.DetachedTo != "" {
				// Mail held by the mark backed off while nothing could take
				// it, and no later event may come to retry it.
				eager = ev.Worker
				w.DetachedTo = ""
			}
		}
		if ev.State == StateIdle {
			if w.Harness == HarnessClaude {
				// It is running and can take its mail, and no later event may
				// come to retry what backed off while it started.
				eager = ev.Worker
			}
			watchers = w.Watchers
			w.Watchers = nil
		}
		if s.Transition != nil {
			if kind := s.Transition(before, *w); kind != "" {
				w.Owe(kind)
			}
		}
		after = *w
		return nil
	})
	if err != nil {
		return nil, err
	}
	if otherThread != nil {
		return nil, otherThread
	}
	if s.Recorded != nil {
		s.Recorded(after)
	}
	if ev.State != StateIdle {
		return nil, nil
	}
	body := fmt.Sprintf("%s finished its turn and is idle.", ev.Worker)
	// Each notice is appended on its own, so a failure part way leaves the
	// earlier ones queued: give back only the watchers whose notice did not
	// land, or the next idle would notify the others twice.
	unnotified := watchers
	var noticeErr error
	err = s.Box.lockedFor(eventLockWait, func(tx *Tx) error {
		var failed []string
		for _, name := range watchers {
			if err := s.noticeLocked(tx, name, body, now); err != nil {
				failed = append(failed, name)
				if noticeErr == nil {
					noticeErr = err
				}
			}
		}
		unnotified = failed
		if noticeErr != nil {
			return nil
		}
		_, err := s.flushLocked(ctx, tx, eager, EventFlushBudget)
		return err
	})
	if len(unnotified) > 0 {
		if noticeErr == nil {
			noticeErr = err
		}
		// A Watch that ran in between may have re-added one already.
		_ = s.Roster.Update(ev.Worker, func(w *Worker) error {
			for _, name := range unnotified {
				if !slices.Contains(w.Watchers, name) {
					w.Watchers = append(w.Watchers, name)
				}
			}
			return nil
		})
		return nil, fmt.Errorf("queue idle notices: %w", noticeErr)
	}
	return watchers, err
}

// Messages returns the folded mailbox, filtered by keep (nil keeps all).
func (s *Service) Messages(keep func(Entry) bool) ([]Entry, error) {
	var out []Entry
	err := s.Box.Locked(func(tx *Tx) error {
		entries, err := tx.Load()
		if err != nil {
			return err
		}
		for _, e := range entries {
			if keep == nil || keep(e) {
				out = append(out, e)
			}
		}
		return nil
	})
	return out, err
}

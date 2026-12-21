//go:build unix

package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/herdr"
	"github.com/cameronsjo/forgectl/internal/keymap"
	"github.com/cameronsjo/forgectl/internal/runview"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// ErrDeskNeedsTerminal is RunDesk's refusal without a terminal on stdin and
// stdout (ADR-0008 rule 1): the dashboard asks for keypresses, so it never
// opens off a TTY.
var ErrDeskNeedsTerminal = errors.New("desk: the dashboard needs a terminal on stdin and stdout; use --frame for one frame, or desk status")

// DeskOptions configures RunDesk.
type DeskOptions struct {
	// Version is forgectl's version, for the header.
	Version string
	// Host is the machine name for the header; "" means os.Hostname().
	Host string
	// Home turns the desk directory's home prefix into "~"; "" shows the
	// directory as it is.
	Home  string
	Theme theme.Theme
	// Notify shows a desktop notification when an item arrives. nil means
	// herdr's, when the desk runs inside a herdr pane, and none otherwise.
	// title and body are already inert, capped lines.
	Notify func(ctx context.Context, title, body string) error
	// OnWaiting is called with the number of waiting items (held and refused
	// ones are not counted) after the first scan, after each scan that
	// changes it, and after the first scan once a TTY item ends (the item ran
	// in this terminal and may have cleared what the hook last reported), from
	// the dashboard's event loop. It must return quickly. nil reports nothing.
	// A failed scan does not call it, so while scans keep failing the last
	// report stands, its count possibly stale.
	OnWaiting func(waiting int)
	// OnItemStart is called with a TTY item's name when it takes this
	// terminal, and OnItemEnd with its name, exit code and log path when it
	// hands the terminal back, both from the dashboard's event loop and both
	// before the next OnWaiting. They must return quickly. nil reports
	// nothing.
	OnItemStart func(name string)
	OnItemEnd   func(name string, rc int, log string)
	// Poll is how often the desk re-reads the queue; 0 means deskPollEvery.
	Poll time.Duration
	// Runs is where the run view (r) reads runs from; RunDesk sets the
	// desk itself. nil leaves the run view off.
	Runs runview.Source
	// ASCII draws the dashboard's marks, borders and bars in ASCII
	// (--no-icons). The script viewer (v) is never changed.
	ASCII bool
	// NewerInstalled reports the version of a forgectl installed that is
	// newer than this one, or "", for the line under the header (#1180). It
	// runs every deskNewerEvery, off the frame. RunDesk sets the PATH check;
	// nil checks nothing.
	NewerInstalled func(ctx context.Context) string
}

const (
	// deskPollEvery is the queue re-read period. The scan is a directory
	// listing plus small reads, so a second is cheap and feels live.
	deskPollEvery = time.Second
	// deskRingEvery re-rings the bell while anything waits.
	deskRingEvery = 5 * time.Minute
	// deskLogTail is how much of a log the l pager reads.
	deskLogTail = 256 << 10
	// deskNotifyTimeout bounds one notification call.
	deskNotifyTimeout = 5 * time.Second
	// deskScanTimeout bounds one queue scan.
	deskScanTimeout = 10 * time.Second
	// deskMessageMax caps a result line, which can quote an error.
	deskMessageMax = 400
	// deskNotifyMaxRunes caps a notification body: herdr's own cap
	// (herdr.NotificationMaxRunes), applied here too so the text is bounded
	// before it leaves the desk.
	deskNotifyMaxRunes = 200
	// deskLandGuard is how soon after the cursor lands on the next item, on
	// the operator's own s or y, a y on it refuses (each refusal restarts it).
	deskLandGuard = time.Second
	// deskUndoMax is how many skips u can return, last first.
	deskUndoMax = 20
)

// deskBackend is the part of *desk.Desk the model uses; tests replace Launch
// so no supervisor process is started.
type deskBackend interface {
	Path() string
	Scan() (*desk.Snapshot, error)
	Claim(name, wantSHA string) (*desk.Claimed, error)
	Launch(c *desk.Claimed) (int, error)
	BeginRun(name string, pid int, fields ...string) (*desk.Run, error)
	Skip(name, reason string) error
	Unskip(name string) error
	Release(name, reason string) error
	CreateLog(name string) (*os.File, error)
	BatchStatus(name string) ([]desk.StepStatus, error)
	Record(name string) ([]byte, desk.Kind, error)
	LogTail(name string, maxBytes int64) ([]byte, bool, error)
}

// RunDesk drives the desk dashboard until the operator quits. It refuses
// with ErrDeskNeedsTerminal unless stdin and stdout are terminals.
func RunDesk(ctx context.Context, d *desk.Desk, opts DeskOptions) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return ErrDeskNeedsTerminal
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if opts.Runs == nil {
		opts.Runs = runview.NewDeskSource(d)
	}
	if opts.NewerInstalled == nil {
		opts.NewerInstalled = installedNewer(opts.Version)
	}
	_, err := tea.NewProgram(newDeskModel(ctx, d, opts), keymap.ProgramOptions(ctx)...).Run()
	return err
}

// DeskCrashed reports whether err from RunDesk is the dashboard crashing: a
// panic the TUI recovered.
func DeskCrashed(err error) bool { return errors.Is(err, tea.ErrProgramPanic) }

// target is an item as it was on screen: its name and the hash shown. lost
// marks a lost run: skipping it is final, so u never re-arms it.
type target struct {
	name, sha string
	lost      bool
	tty       bool // runs in this pane (y only; a never includes one)
}

// confirmKind is what a pending y/n prompt will do.
type confirmKind int

const (
	confirmNone confirmKind = iota
	confirmSkip             // clear a lost run; a plain skip does not ask
	confirmAll
)

// deskPager is the v / l viewer: inert lines and a scroll offset.
type deskPager struct {
	title  string
	lines  []string
	offset int
	// keys marks a key list (?): v and l, which close the script and log
	// pagers, leave it open, since in the run view l and h step the replay.
	keys bool
	// indent is where a key list's help text starts, so a wrapped line
	// continues under it.
	indent int
}

type deskModel struct {
	ctx     context.Context
	d       deskBackend
	opts    DeskOptions
	theme   theme.Theme
	frame   DeskFrameOptions
	now     func() time.Time
	started time.Time
	poll    time.Duration
	// scanTimeout bounds one scan (deskScanTimeout; tests shorten it).
	scanTimeout time.Duration

	width, height int

	snap     *desk.Snapshot
	rows     []queueRow
	cursor   int
	scanning bool

	message string // the last result, already inert and styled

	confirm confirmKind
	targets []target // what a confirmed skip or run-all acts on
	// page is the a prompt's page; shown marks each target whose full hash
	// has been on screen. y runs the set only once every one has (#1098).
	page    int
	shown   []bool
	refused bool // the last y in the a prompt did not run: not every page seen
	anchor  int  // the target the a prompt's page starts at, kept on a resize
	// runStarted is the item the last "started X" line names, and startedLine
	// that line, so it can turn into the outcome once the run ends (#1107).
	runStarted, startedLine string
	// watch is the waiting item last under the cursor, kept across an empty
	// queue. moved names it once a rescan finds it gone and the cursor on
	// another; the next y refuses once (#1098); see watchSelection.
	watch watched
	moved watched
	// skips is what u returns to pending/, the last skip on top. It keeps
	// the last deskUndoMax, so s s then u u restores both.
	skips []string
	// landed is the waiting item the cursor landed on after the operator's
	// own skip or y, and landedAt when. A y on it within deskLandGuard
	// refuses and restarts the window: a fast second key (y y, or s y from before s acted at
	// once) would otherwise act on an item whose hash was never on screen.
	// landFrom is the item the cursor is leaving; the next scan that no
	// longer has the cursor on it records where it landed.
	landed, landFrom string
	landedAt         time.Time
	// advance is the item the operator just started with y, and advanceAt
	// the row it sat on. Once a scan shows it no longer waiting, the cursor
	// moves to the next waiting item, as it does after a skip (#1480).
	advance   string
	advanceAt int
	busy      bool // an action is in flight

	pager *deskPager
	// tl is the open timeline (t). tlSeen is when the operator last closed
	// it: entries after it read as new, on the timeline and in the footer.
	tl *deskTimelineView
	// history swaps the dashboard's timeline panel for the finished runs (h).
	history bool
	tlSeen  time.Time
	// rv is the open run view (r), reading runs from runs.
	rv   *deskRunView
	runs runview.Source
	// runGen numbers each run view and run switch, so a load or tick for a
	// view that was closed or switched never lands in the next one.
	runGen int

	// seen is the waiting set at the last scan, for arrival bells.
	seen    map[string]bool
	scanned bool
	// reported is the waiting count last handed to OnWaiting; haveReported is
	// false until the first call, and again after a TTY item ends, so the next
	// scan re-sends the count.
	reported     int
	haveReported bool
	lastRing     time.Time

	notify func(ctx context.Context, title, body string) error
	// ttyArgv builds the foreground command for a TTY item; tests replace it.
	ttyArgv func(rcPath string) []string
}

func newDeskModel(ctx context.Context, d deskBackend, opts DeskOptions) deskModel {
	host := opts.Host
	if host == "" {
		// An unknown name leaves the header without one; it is display only.
		if h, err := os.Hostname(); err == nil {
			host = h
		}
	}
	notify := opts.Notify
	if notify == nil {
		notify = herdrNotify
	}
	poll := opts.Poll
	if poll <= 0 {
		poll = deskPollEvery
	}
	th := opts.Theme
	m := deskModel{
		ctx:         ctx,
		d:           d,
		opts:        opts,
		theme:       th,
		now:         time.Now,
		poll:        poll,
		scanTimeout: deskScanTimeout,
		notify:      notify,
		runs:        opts.Runs,
		ttyArgv:     ttyArgv,
		seen:        map[string]bool{},
	}
	m.started = m.now()
	m.tlSeen = m.started
	m.frame = DeskFrameOptions{
		Host:    host,
		Version: opts.Version,
		Dir:     TildePath(d.Path(), opts.Home),
		Started: m.started,
		ASCII:   opts.ASCII,
	}
	return m
}

// Messages.
type (
	deskTickMsg struct{}
	deskScanMsg struct {
		snap    *desk.Snapshot
		steps   map[string][]desk.StepStatus
		records map[string][]byte
		tails   map[string][]string
		err     error
	}
	// deskResultMsg is an action's outcome; it always triggers a rescan.
	deskResultMsg struct {
		text      string
		err       error
		skipped   string // set when a skip succeeded, for u
		unskipped string // the item u returned to pending/
		// resolved names the items this action ran or skipped, which ends
		// the operator's reading of them (see resolve).
		resolved []watched
	}
	// deskTTYReadyMsg is a claimed TTY item with its run begun, ready to hand
	// the terminal to.
	deskTTYReadyMsg struct {
		run  *ttyRun
		err  error
		name string
		sha  string
	}
	deskTTYDoneMsg struct {
		run *ttyRun
		err error
	}
	deskPagerMsg struct {
		pager *deskPager
		err   error
	}
)

func (m deskModel) Init() tea.Cmd {
	cmds := []tea.Cmd{m.scanCmd(), m.tick()}
	if c := m.newerCmd(0); c != nil {
		cmds = append(cmds, c)
	}
	env := theme.Env{
		StdinTTY:  term.IsTerminal(int(os.Stdin.Fd())),
		StdoutTTY: term.IsTerminal(int(os.Stdout.Fd())),
		Term:      os.Getenv("TERM"),
		NoColor:   os.Getenv("NO_COLOR") != "",
	}
	if theme.ShouldProbe(m.theme.Mode(), env) {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

func (m deskModel) tick() tea.Cmd {
	return tea.Tick(m.poll, func(time.Time) tea.Msg { return deskTickMsg{} })
}

// scanCmd reads the queue, plus the step states and records of running items.
// A scan that has not answered within deskScanTimeout is reported as an
// error so the next tick scans again: a hung read must not freeze the queue
// behind a clock that still ticks. (The readers refuse FIFOs, so a hang is
// not expected; this is the backstop.)
func (m deskModel) scanCmd() tea.Cmd {
	scan, limit := m.scanOnce(), m.scanTimeout
	return func() tea.Msg {
		got := make(chan tea.Msg, 1)
		go func() { got <- scan() }()
		select {
		case msg := <-got:
			return msg
		case <-time.After(limit):
			return deskScanMsg{err: fmt.Errorf("desk: the scan did not finish in %s; retrying", limit)}
		}
	}
}

func (m deskModel) scanOnce() func() tea.Msg {
	// The clock is read here, on the update loop, not in the goroutine that
	// runs the scan: a test clock is not safe to read from both.
	d, now := m.d, m.now()
	return func() tea.Msg {
		snap, err := d.Scan()
		if err != nil {
			return deskScanMsg{err: err}
		}
		steps := map[string][]desk.StepStatus{}
		records := map[string][]byte{}
		for _, it := range snap.Running {
			if data, _, err := d.Record(it.Name); err == nil {
				records[it.Name] = data
			}
			if it.Kind == desk.KindBatch {
				if s, err := d.BatchStatus(it.Name); err == nil {
					steps[it.Name] = s
				}
			}
		}
		tails, failSteps := LoadDeskFailures(d, snap, now)
		maps.Copy(steps, failSteps)
		return deskScanMsg{snap: snap, steps: steps, records: records, tails: tails}
	}
}

func (m deskModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch t := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = t.Width, t.Height
		m.markShown()
		m.syncTimeline()
		return m, nil
	case tea.BackgroundColorMsg:
		if m.theme.Mode() == theme.ModeAuto {
			m.theme = m.theme.WithDark(t.IsDark())
		}
		return m, nil
	case deskTickMsg:
		cmds := []tea.Cmd{m.tick()}
		if c := m.pollRun(); c != nil {
			cmds = append(cmds, c)
		}
		if !m.scanning {
			m.scanning = true
			cmds = append(cmds, m.scanCmd())
		}
		return m, tea.Batch(cmds...)
	case deskNewerMsg:
		m.frame.Newer = t.version
		return m, m.newerCmd(deskNewerEvery)
	case deskScanMsg:
		m.scanning = false
		if t.err != nil {
			m.message = m.styles().Danger.Render(safeMessage("scan: " + t.err.Error()))
			return m, nil
		}
		return m.applyScan(t)
	case deskResultMsg:
		m.busy = false
		m.resolve(t.resolved...)
		if t.err != nil {
			m.advance = "" // nothing started: the cursor stays where it is
		}
		if t.skipped != "" {
			m.skips = append(m.skips, t.skipped)
			if n := len(m.skips); n > deskUndoMax {
				m.skips = m.skips[n-deskUndoMax:]
			}
			if t.err == nil {
				m.landFrom = t.skipped
			}
		}
		if t.unskipped != "" && t.err == nil {
			// An undone skip is back in pending/ but is not an arrival.
			m.seen[t.unskipped] = true
		}
		m.message = m.resultLine(t.text, t.err)
		m.runStarted, m.startedLine = "", ""
		if t.err == nil && len(t.resolved) == 1 && strings.HasPrefix(t.text, "started ") {
			m.runStarted, m.startedLine = t.resolved[0].name, m.message
		}
		return m, m.rescan()
	case deskTTYReadyMsg:
		if t.err != nil {
			m.busy = false
			m.advance = ""
			m.message = m.resultLine("", t.err)
			return m, m.rescan()
		}
		m.resolve(watched{t.name, t.sha}) // claimed and begun: the item is handled
		run := t.run
		if m.opts.OnItemStart != nil {
			m.opts.OnItemStart(run.claimed.Name)
		}
		return m, tea.Exec(run, func(err error) tea.Msg { return deskTTYDoneMsg{run: run, err: err} })
	case deskTTYDoneMsg:
		m.busy = false
		m.haveReported = false // the item shared this terminal: re-send the count
		rc, err := t.run.finish(t.err)
		if m.opts.OnItemEnd != nil {
			m.opts.OnItemEnd(t.run.claimed.Name, rc, t.run.logPath)
		}
		text := fmt.Sprintf("%s ended: exit %d", itemLabel(t.run.claimed.Name), rc)
		if rc == 0 {
			text = itemLabel(t.run.claimed.Name) + " ended: ok"
		}
		m.message = m.resultLine(text, err)
		m.refreshLanding() // the TTY run had the screen
		return m, m.rescan()
	case deskPagerMsg:
		if t.err != nil {
			m.message = m.resultLine("", t.err)
			return m, nil
		}
		m.pager = t.pager
		return m, nil
	case deskRunLoadMsg:
		return m.applyRunLoad(t)
	case deskRunPlayMsg:
		return m.playStep(t)
	case tea.KeyPressMsg:
		return m.updateKey(t)
	}
	return m, nil
}

// rescan reads the queue now, unless a scan is already on its way.
func (m *deskModel) rescan() tea.Cmd {
	if m.scanning {
		return nil
	}
	m.scanning = true
	return m.scanCmd()
}

// watched is a waiting item as the operator was shown it: its name and the
// sha256 the focus panel showed. The zero value is none.
type watched struct{ name, sha string }

func watchOf(r queueRow) watched { return watched{r.item.Name, r.item.Meta.SHA256} }

// watchSelection keeps watch, the waiting item the operator was last shown
// under the cursor. When a scan, not a key, puts a different waiting item
// under the cursor, or the same name with other bytes, the operator never
// matched its hash, so moved arms the next y to refuse once (#1098). watch
// survives rows of any other kind and an empty queue; only a successful y,
// s or a on that item clears it (resolve), and j/k set it to the row chosen.
func (m *deskModel) watchSelection() {
	r, ok := m.selected()
	if !ok || r.kind != rowWaiting {
		return
	}
	if cur := watchOf(r); m.watch != (watched{}) && m.watch != cur {
		m.moved = m.watch
	}
	m.watch = watchOf(r)
}

// advanceCursor moves the cursor off the item the operator just started
// once a scan shows it no longer waiting: to the first waiting item at or
// below the row it was started from, else the first waiting item above.
// The operator caused this move with y, so it is recorded as their choice
// and the next y is not refused as a selection that moved under them.
func (m *deskModel) advanceCursor() {
	if m.advance == "" {
		return
	}
	r, ok := m.selected()
	if ok && r.item.Name == m.advance && r.kind == rowWaiting {
		return // not claimed yet as far as this scan knows; wait for the next
	}
	from, from0 := m.advanceAt, m.advance
	m.advance = ""
	next := -1
	for i := min(from, len(m.rows)); i < len(m.rows); i++ {
		if m.rows[i].kind == rowWaiting {
			next = i
			break
		}
	}
	if next < 0 {
		for i := min(from, len(m.rows)) - 1; i >= 0; i-- {
			if m.rows[i].kind == rowWaiting {
				next = i
				break
			}
		}
	}
	if next < 0 {
		return
	}
	m.cursor = next
	m.chooseSelection()
	m.landFrom = from0
}

// recordLanding notes where the cursor landed once a scan has it off the
// item the operator just skipped or started (landFrom), so run can refuse
// a y that follows too fast to have read the new item's hash.
func (m *deskModel) recordLanding(now time.Time) {
	if m.landFrom == "" {
		return
	}
	r, ok := m.selected()
	if ok && r.item.Name == m.landFrom {
		return // this scan still has the cursor on it; wait for the next
	}
	m.landFrom = ""
	if ok && r.kind == rowWaiting {
		m.landed, m.landedAt = r.item.Name, now
	}
}

// refreshLanding restarts the landing window when the dashboard comes back
// from a pager, the timeline, the run view or a TTY run: the item the cursor
// landed on was not on screen while they covered it.
func (m *deskModel) refreshLanding() {
	if m.landed != "" {
		m.landedAt = m.now()
	}
}

// chooseSelection records a selection the operator made with a key. A
// pending advance after y is dropped: the operator has chosen a row.
func (m *deskModel) chooseSelection() {
	m.moved, m.watch, m.advance = watched{}, watched{}, ""
	m.landed, m.landFrom = "", ""
	if r, ok := m.selected(); ok && r.kind == rowWaiting {
		m.watch = watchOf(r)
	}
}

// resolve ends the operator's reading of the named items once an action on
// them succeeded: where the cursor lands next is not a move under them, and
// a refusal armed for an older move is spent.
func (m *deskModel) resolve(items ...watched) {
	for _, w := range items {
		if w != (watched{}) && m.watch == w {
			m.watch, m.moved = watched{}, watched{}
		}
	}
}

// applyScan takes a new snapshot: keeps the cursor on the same item when it
// is still listed, and rings for arrivals.
func (m deskModel) applyScan(t deskScanMsg) (tea.Model, tea.Cmd) {
	selected := ""
	if m.cursor < len(m.rows) {
		selected = m.rows[m.cursor].item.Name
	}
	now := m.now()
	m.snap, m.frame.Steps, m.frame.Records, m.frame.FailTails = t.snap, t.steps, t.records, t.tails
	m.rows = deskRows(t.snap, now)
	m.cursor = min(m.cursor, max(len(m.rows)-1, 0))
	for i, r := range m.rows {
		if r.item.Name == selected {
			m.cursor = i
			break
		}
	}
	m.advanceCursor()
	m.watchSelection()
	m.recordLanding(now)
	m.reportEnded()
	m.syncTimeline()

	waiting := map[string]bool{}
	var arrived []desk.Item
	for _, it := range t.snap.Pending {
		if it.State != desk.StateWaiting {
			continue
		}
		waiting[it.Name] = true
		if m.scanned && !m.seen[it.Name] {
			arrived = append(arrived, it)
		}
	}
	first := !m.scanned
	m.seen, m.scanned = waiting, true
	if n := len(waiting); m.opts.OnWaiting != nil && (!m.haveReported || n != m.reported) {
		m.opts.OnWaiting(n)
		m.reported, m.haveReported = n, true
	}
	switch {
	case first:
		m.lastRing = now
	case len(arrived) > 0:
		m.lastRing = now
		return m, m.ring(len(waiting), arrived[0])
	case len(waiting) > 0 && now.Sub(m.lastRing) >= deskRingEvery:
		m.lastRing = now
		return m, m.ring(len(waiting), desk.Item{})
	}
	return m, nil
}

// ring is the terminal bell plus a notification. first, when set, is the
// item that just arrived.
func (m deskModel) ring(waiting int, first desk.Item) tea.Cmd {
	title, body := deskNotification(waiting, first)
	notify, ctx := m.notify, m.ctx
	return tea.Batch(tea.Raw("\a"), func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, deskNotifyTimeout)
		defer cancel()
		_ = notify(ctx, title, body) // best effort: the bell has already rung
		return nil
	})
}

// deskNotification builds the notification text: inert, capped lines.
func deskNotification(waiting int, first desk.Item) (title, body string) {
	title = fmt.Sprintf("desk: %d waiting", waiting)
	if first.Name == "" {
		return title, "still waiting for you"
	}
	body = itemLabel(first.Name)
	if first.What != "" {
		body += ": " + first.What
	}
	return title, termsafe.SafeLineMax(body, deskNotifyMaxRunes)
}

// herdrNotify shows a herdr notification when the desk runs in a herdr pane,
// and does nothing anywhere else.
func herdrNotify(ctx context.Context, title, body string) error {
	if herdr.CheckSession(os.LookupEnv) != nil {
		return nil
	}
	path, err := osexec.LookPath(herdr.Binary)
	if err != nil {
		return nil //nolint:nilerr // no herdr binary on PATH: nothing to notify through
	}
	_, err = herdr.NotificationShow(ctx, exec.NewOSSensitiveRunner(), path, herdr.Notification{
		Title: title, Body: body, Sound: herdr.SoundRequest,
	})
	return err
}

func (m deskModel) styles() theme.Styles { return m.theme.Styles() }

// resultLine renders an action's outcome for the footer.
func (m deskModel) resultLine(text string, err error) string {
	st := m.styles()
	if err != nil {
		return st.Danger.Render(safeMessage(err.Error()))
	}
	return st.OK.Render(safeMessage(text))
}

func safeMessage(s string) string { return termsafe.SafeLineMax(s, deskMessageMax) }

func (m deskModel) selected() (queueRow, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return queueRow{}, false
	}
	return m.rows[m.cursor], true
}

func (m deskModel) updateKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	// y runs an item, or answers yes: a held y the terminal reports as a
	// repeat is never a second press (#1570). Only terminals with the Kitty
	// keyboard protocol report repeats (View asks them to); elsewhere a held
	// y arrives as fresh presses, and only the landing window stands in its way.
	if key == "y" && k.IsRepeat {
		return m, nil
	}
	if m.pager != nil {
		m.pagerKey(key)
		return m, nil
	}
	if m.rv != nil {
		return m.runViewKey(key)
	}
	if m.tl != nil {
		return m.timelineKey(key)
	}
	if m.confirm != confirmNone {
		return m.confirmKey(key)
	}
	// A result stays until the next key, then the hints come back.
	m.message = ""
	switch key {
	case "q":
		return m, tea.Quit
	case "j", "down":
		if m.cursor < len(m.rows)-1 {
			m.cursor++
		}
		m.chooseSelection()
		return m, nil
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
		}
		m.chooseSelection()
		return m, nil
	case "y":
		return m.run()
	case "s":
		return m.askSkip()
	case "u":
		return m.undo()
	case "a":
		return m.askAll()
	case "v":
		return m, m.view()
	case "l":
		return m, m.log()
	case "r":
		return m.openRunView()
	case "t":
		return m.openTimeline(), nil
	case "h":
		m.history = !m.history
		return m, nil
	case "?":
		// The key list, from the table the footer is drawn from (#1108).
		m.pager = &deskPager{title: "keys", lines: deskKeyLines(), keys: true, indent: 5}
		return m, nil
	}
	return m, nil
}

// run starts the selected item: a TTY item in this pane, anything else under
// a detached supervisor.
func (m deskModel) run() (tea.Model, tea.Cmd) {
	r, ok := m.selected()
	if !ok || m.busy {
		return m, nil
	}
	st := m.styles()
	if !r.runnable() {
		m.message = st.Warn.Render(safeMessage(notRunnable(r)))
		return m, nil
	}
	// One key, as the old desk had: the focus panel's short hash is what the
	// operator matches to the agent's report. So y acts only when the frame
	// on screen shows that hash, what and why; a window too small for them
	// refuses instead (#1098). a, which runs many, confirms.
	if !desk.ValidSHA256(r.item.Meta.SHA256) {
		m.message = st.Warn.Render(safeMessage("not run: " + itemLabel(r.item.Name) + " has no valid sha256 recorded · ask Claude to queue it again"))
		return m, nil
	}
	if m.advance == r.item.Name {
		// y started this item a moment ago and no scan has shown it running
		// yet, so the cursor has not moved on. Another y would only fail to
		// claim it and drop that move.
		m.message = st.Muted.Render(safeMessage(itemLabel(r.item.Name) + " is starting · the cursor moves on once the desk shows it running"))
		return m, nil
	}
	if m.moved != (watched{}) {
		// A scan, not a key, put this item under the cursor in place of the
		// one the operator was reading: they have not matched its hash.
		text := "not run: the selection moved from " + itemLabel(m.moved.name) + " to " + itemLabel(r.item.Name) + " · check its sha256, then y"
		if m.moved.name == r.item.Name {
			text = "not run: " + itemLabel(r.item.Name) + " was replaced since you read it · check its new sha256, then y"
		}
		m.message = st.Warn.Render(safeMessage(text))
		m.moved = watched{}
		return m, nil
	}
	if m.landed != "" {
		now := m.now()
		if m.landed == r.item.Name && now.Sub(m.landedAt) < deskLandGuard {
			// The cursor moved here after the last s or y a moment ago: this
			// y came too fast to have been meant for this item. Each refusal
			// restarts the window, so a held or repeated y never gets
			// through; a pause of deskLandGuard, or j/k, does.
			m.landedAt = now
			m.message = st.Warn.Render(safeMessage("not run: the cursor just moved to " + itemLabel(r.item.Name) + " · check its sha256, pause, then y"))
			return m, nil
		}
		m.landed = ""
	}
	if !m.dashboard().focusShownFor(r.item.Name) {
		// Short enough for a 66-column footer, which cut the longer form
		// (#1490).
		m.message = st.Warn.Render("not run: enlarge window to show the sha256")
		return m, nil
	}
	m.busy = true
	m.advance, m.advanceAt = r.item.Name, m.cursor
	return m.start(target{name: r.item.Name, sha: r.item.Meta.SHA256, tty: r.item.TTY})
}

// resolvedIf is name when err is nil: an action that failed has not
// resolved the item.
func resolvedIf(err error, t target) []watched {
	if err != nil {
		return nil
	}
	return []watched{{t.name, t.sha}}
}

// start runs one confirmed item at the hash that was on screen.
func (m deskModel) start(t target) (tea.Model, tea.Cmd) {
	if t.tty {
		m.message = ""
		return m, m.startTTY(t)
	}
	d := m.d
	return m, func() tea.Msg {
		text, err := launch(d, t)
		return deskResultMsg{text: text, err: err, resolved: resolvedIf(err, t)}
	}
}

// notRunnable is y's reply for a row that cannot run: what it is, and for a
// lost or changed item, what to do instead.
func notRunnable(r queueRow) string {
	label := itemLabel(r.item.Name)
	switch r.kind {
	case rowLost:
		return label + " was lost mid-run · " + lostNext
	case rowChanged:
		return label + " changed and did not run · " + changedNext
	}
	return label + " is " + rowLabel(r.kind) + "; only a waiting item runs"
}

func rowLabel(k rowKind) string {
	_, label, _ := rowLook(theme.Default().Styles(), k)
	return label
}

// launch claims one item at the hash shown and starts its supervisor.
func launch(d deskBackend, t target) (string, error) {
	c, err := d.Claim(t.name, t.sha)
	if err != nil {
		return "", err
	}
	if _, err := d.Launch(c); err != nil {
		return "", err
	}
	return "started " + itemLabel(t.name), nil
}

func (m deskModel) askSkip() (tea.Model, tea.Cmd) {
	r, ok := m.selected()
	if !ok || m.busy {
		return m, nil
	}
	if r.kind != rowWaiting && r.kind != rowHeld && r.kind != rowRefused && r.kind != rowLost {
		m.message = m.styles().Warn.Render(safeMessage(itemLabel(r.item.Name) + " is " + rowLabel(r.kind) + "; there is nothing to skip"))
		return m, nil
	}
	t := target{name: r.item.Name, sha: r.item.Meta.SHA256, lost: r.kind == rowLost}
	if !t.lost {
		if m.moved != (watched{}) {
			// As y does (#1098): a scan, not a key, put this item here.
			m.message = m.styles().Warn.Render(safeMessage("not skipped: the selection moved from " + itemLabel(m.moved.name) + " to " + itemLabel(r.item.Name) + " · check it, then s"))
			m.moved = watched{}
			return m, nil
		}
		// A skip is undone with u, so it acts at once. Clearing a lost run
		// has no undo and still asks first (#1483).
		m.busy = true
		return m, skipCmd(m.d, t)
	}
	m.confirm, m.targets = confirmSkip, []target{t}
	return m, nil
}

// skipCmd skips t: a waiting, held or refused item as the operator's skip,
// which u returns to the queue, and a lost run as lost, which it never does.
func skipCmd(d deskBackend, t target) tea.Cmd {
	name, sha, lost := t.name, t.sha, t.lost
	return func() tea.Msg {
		if lost {
			// A run that began is skipped as lost (Skip records SkipLost
			// for anything leaving running/) and is never offered to u.
			if err := d.Skip(name, desk.SkipLost); err != nil {
				return deskResultMsg{err: err}
			}
			return deskResultMsg{text: "cleared lost run " + itemLabel(name) + " · ask Claude to queue it again to rerun it"}
		}
		if err := d.Skip(name, desk.SkipOperator); err != nil {
			return deskResultMsg{err: err}
		}
		return deskResultMsg{text: "skipped " + itemLabel(name) + " · u to undo", skipped: name, resolved: []watched{{name, sha}}}
	}
}

// askAll captures every runnable item on screen now, at the hash shown. TTY
// items need the pane, so they are left for y; refused items cannot run.
// What arrives after this moment is not in the set.
func (m deskModel) askAll() (tea.Model, tea.Cmd) {
	if m.busy {
		return m, nil
	}
	ts := m.allTargets()
	if len(ts) == 0 {
		m.message = m.styles().Warn.Render("nothing to run: a TTY item runs with y, one at a time")
		return m, nil
	}
	if allPages(m.styles(), ts, m.screenWidth(), m.screenHeight()) == nil {
		m.message = m.styles().Warn.Render("not run: the window is too small to show a full sha256 · enlarge it, or run items one at a time with y")
		return m, nil
	}
	if !m.dashboard().focusShownForEach(targetNames(ts)) {
		// y's test for every item a would run (CAM-1130): where y would
		// refuse an item because the frame cannot show its short sha256,
		// what and why, a refuses the whole set rather than run it.
		m.message = m.styles().Warn.Render(allFocusRefusal)
		return m, nil
	}
	m.confirm, m.targets, m.page, m.anchor, m.refused = confirmAll, ts, 0, 0, false
	m.shown = make([]bool, len(ts))
	m.markShown()
	return m, nil
}

// allFocusRefusal is a's one line when y would refuse an item it would run.
const allFocusRefusal = "not run: enlarge the window to see each item's sha256, what and why"

// allFocusShownWithoutPrompt is askAll's test, re-run on y for each of the
// a prompt's targets that is still a waiting row: the dashboard as it is
// drawn with no prompt in the footer, at the window's size now. A target a
// rescan has taken off the queue is left to Claim, which refuses it at the
// hash captured (changed, or no longer waiting), as runAll reports.
func (m deskModel) allFocusShownWithoutPrompt() bool {
	var names []string
	for _, t := range m.targets {
		if slices.ContainsFunc(m.rows, func(r queueRow) bool { return r.runnable() && r.item.Name == t.name }) {
			names = append(names, t.name)
		}
	}
	if len(names) == 0 {
		return true
	}
	g := m
	g.confirm, g.message = confirmNone, ""
	return g.dashboard().focusShownForEach(names)
}

// allTargets is what a would run now: every waiting item on screen but the
// TTY ones, at the hash shown.
func (m deskModel) allTargets() []target {
	var ts []target
	for _, r := range m.rows {
		if r.runnable() && !r.item.TTY {
			ts = append(ts, target{name: r.item.Name, sha: r.item.Meta.SHA256})
		}
	}
	return ts
}

func targetNames(ts []target) []string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.name
	}
	return names
}

// allPages splits the a prompt's items into pages that fit under its
// header line in the footer room of a width x height window, each item
// whole: its name and every line of its full hash. nil means some item does
// not fit at all, so the prompt cannot show every hash it would run.
func allPages(st theme.Styles, ts []target, width, height int) [][]int {
	room := deskPromptRoom(height) - 1
	var pages [][]int
	var page []int
	used := 0
	for i, t := range ts {
		block := allBlock(st, t, width)
		for _, l := range block[1:] { // the hash lines; the label may be cut
			if ansi.StringWidth(l) > width {
				return nil
			}
		}
		if len(block) > room {
			return nil
		}
		if used+len(block) > room {
			pages, page, used = append(pages, page), nil, 0
		}
		page, used = append(page, i), used+len(block)
	}
	return append(pages, page)
}

// allBlock is one item in the a prompt: its label, cut to width, then its
// full sha256.
func allBlock(st theme.Styles, t target, width int) []string {
	return append([]string{cut("  "+st.Fg.Render(itemLabel(t.name)), width)}, hashLines(st, t.sha, width)...)
}

// markShown records the a prompt's current page as shown, at the window
// size it will be drawn at. The page is the one holding the anchor target,
// so a resize that re-pages keeps the operator's place in the list.
func (m *deskModel) markShown() {
	if m.confirm != confirmAll {
		return
	}
	pages := allPages(m.styles(), m.targets, m.screenWidth(), m.screenHeight())
	if pages == nil {
		return
	}
	m.page = 0
	for p, page := range pages {
		if slices.Contains(page, m.anchor) {
			m.page = p
		}
	}
	for _, i := range pages[m.page] {
		m.shown[i] = true
	}
}

// allShown reports whether every target's full hash has been on screen.
func (m deskModel) allShown() bool {
	for _, s := range m.shown {
		if !s {
			return false
		}
	}
	return len(m.shown) > 0
}

// screenWidth and screenHeight are the window everything is drawn in: the
// last size the terminal reported, or 80x24 until it reports one.
func (m deskModel) screenWidth() int {
	if m.width <= 0 || m.height <= 0 {
		return 80
	}
	return m.width
}

func (m deskModel) screenHeight() int {
	if m.width <= 0 || m.height <= 0 {
		return 24
	}
	return m.height
}

// allPageKey turns the a prompt's page when it has more than one; it
// reports false for any other key, and for every key on a single page,
// where the prompt says any other key cancels.
func (m *deskModel) allPageKey(key string) bool {
	pages := allPages(m.styles(), m.targets, m.screenWidth(), m.screenHeight())
	if len(pages) < 2 {
		return false
	}
	page := m.page
	switch key {
	case "space", "f", "pgdown", "j", "down":
		page++
	case "b", "pgup", "k", "up":
		page--
	default:
		return false
	}
	m.anchor = pages[min(max(page, 0), len(pages)-1)][0]
	m.refused = false
	m.markShown()
	return true
}

func (m deskModel) confirmKey(key string) (tea.Model, tea.Cmd) {
	if m.confirm == confirmAll {
		if allPages(m.styles(), m.targets, m.screenWidth(), m.screenHeight()) == nil {
			// The window shrank below one hash and the prompt says any key
			// cancels: y does too, whatever was shown before.
			key = "cancel"
		}
		if m.allPageKey(key) {
			return m, nil
		}
		if key == "y" && !m.allFocusShownWithoutPrompt() {
			// The window shrank since a asked: y would now refuse one of
			// these items, so a does too, whatever was shown (CAM-1130).
			m.confirm, m.targets, m.shown, m.page, m.anchor, m.refused = confirmNone, nil, nil, 0, 0, false
			m.message = m.styles().Warn.Render(allFocusRefusal)
			return m, nil
		}
		if key == "y" && !m.allShown() {
			// y never runs a hash the operator has not had on screen.
			m.refused = true
			return m, nil
		}
	}
	kind, ts := m.confirm, m.targets
	m.confirm, m.targets, m.shown, m.page, m.anchor, m.refused = confirmNone, nil, nil, 0, 0, false
	if key != "y" {
		m.message = m.styles().Muted.Render("cancelled")
		return m, nil
	}
	m.busy = true
	d := m.d
	switch kind {
	case confirmSkip:
		return m, skipCmd(d, ts[0])
	default:
		return m, func() tea.Msg { return runAll(d, ts) }
	}
}

// runAll starts exactly ts, each at the hash it had on screen. An item that
// changed since is not run (Claim moves it to skipped/), and one another
// desk took, or that a rescan already moved to skipped/, counts as no
// longer waiting. One whose hash on screen is not its queued hash is not
// run either, but stays waiting, so it is counted apart from changed
// (ErrWrongSHA also matches ErrChanged, so it is checked first).
func runAll(d deskBackend, ts []target) deskResultMsg {
	var started, changed, stale, gone int
	var errs []error
	var resolved []watched
	for _, t := range ts {
		_, err := launch(d, t)
		switch {
		case err == nil:
			started++
			resolved = append(resolved, watched{t.name, t.sha})
		case errors.Is(err, desk.ErrWrongSHA):
			stale++
		case errors.Is(err, desk.ErrChanged):
			changed++
		case errors.Is(err, desk.ErrClaimed):
			gone++
		default:
			errs = append(errs, err)
		}
	}
	text := fmt.Sprintf("started %d", started)
	if changed > 0 {
		text += fmt.Sprintf(" · %d changed, not run", changed)
	}
	if stale > 0 {
		text += fmt.Sprintf(" · %d stale on screen, still waiting", stale)
	}
	if gone > 0 {
		text += fmt.Sprintf(" · %d no longer waiting", gone)
	}
	return deskResultMsg{text: text, err: errors.Join(errs...), resolved: resolved}
}

func (m deskModel) undo() (tea.Model, tea.Cmd) {
	if m.busy {
		return m, nil
	}
	if len(m.skips) == 0 {
		text := "nothing to undo"
		if r, ok := m.selected(); ok && r.kind == rowChanged {
			// The desk skipped it, not the operator, and it cannot be re-armed.
			text = itemLabel(r.item.Name) + " changed; nothing to undo · " + changedNext
		}
		m.message = m.styles().Muted.Render(safeMessage(text))
		return m, nil
	}
	// Pop now, even if Unskip fails: an item that cannot come back (taken
	// by another desk, or gone) must not block undoing the ones below it.
	name := m.skips[len(m.skips)-1]
	m.skips = m.skips[:len(m.skips)-1]
	if m.landFrom == name {
		m.landFrom = "" // it is coming back: the cursor is not leaving it
	}
	m.busy = true
	d := m.d
	return m, func() tea.Msg {
		if err := d.Unskip(name); err != nil {
			return deskResultMsg{err: err, unskipped: name}
		}
		return deskResultMsg{text: "returned " + itemLabel(name) + " to the queue", unskipped: name}
	}
}

// view opens the selected item's script (or manifest) in the pager. A
// waiting item shows the bytes that were hashed, which are the bytes y runs.
func (m deskModel) view() tea.Cmd {
	r, ok := m.selected()
	return m.viewOf(r, ok)
}

// viewOf opens r's script or manifest in the pager; ok false does nothing.
func (m deskModel) viewOf(r queueRow, ok bool) tea.Cmd {
	if !ok {
		return nil
	}
	it, d := r.item, m.d
	return func() tea.Msg {
		data := it.Content
		if data == nil {
			rec, _, err := d.Record(it.Name)
			if err != nil {
				return deskPagerMsg{err: err}
			}
			data = rec
		}
		return deskPagerMsg{pager: &deskPager{title: "script · " + itemLabel(it.Name), lines: pagerLines(string(data), false)}}
	}
}

// log opens the selected item's log, or the latest run's when nothing is
// selected. A selected item that has not run says so.
func (m deskModel) log() tea.Cmd {
	r, ok := m.selected()
	return m.logOf(r, ok)
}

// logOf opens r's log, or the latest run's when ok is false.
func (m deskModel) logOf(r queueRow, ok bool) tea.Cmd {
	name := ""
	if ok {
		if !rowHasLog(r) {
			// No run, so no log: say so rather than open another item's log as
			// this one's (#1106).
			msg := itemLabel(r.item.Name) + " has not run, so it has no log"
			return func() tea.Msg { return deskPagerMsg{err: errors.New(msg)} }
		}
		name = r.item.Name
	}
	if name == "" && m.snap != nil && len(m.snap.Done) > 0 {
		name = m.snap.Done[0].Name
	}
	if name == "" {
		return func() tea.Msg { return deskPagerMsg{err: errors.New("no log yet: nothing has run")} }
	}
	d := m.d
	return func() tea.Msg {
		data, cut, err := d.LogTail(name, deskLogTail)
		if err != nil {
			return deskPagerMsg{err: err}
		}
		lines := pagerLines(string(data), true)
		if cut {
			lines = append([]string{"… earlier output not shown"}, lines...)
		}
		return deskPagerMsg{pager: &deskPager{title: "log · " + itemLabel(name), lines: lines}}
	}
}

// pagerLines splits text into inert lines. A log is terminal output: its
// SGR and cursor sequences are dropped, and a line a carriage return
// rewrote shows only its last version, as the terminal showed it.
//
// Every line is escaped whole, with no rune cap: v promises the bytes y runs,
// and a cut would hide part of them. Lines are soft-wrapped to the window
// when drawn (pagerRows), never cut. Input is already bounded (a record is
// at most 1 MiB, a log tail 256 KiB).
func pagerLines(text string, isLog bool) []string {
	raw := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	out := make([]string, len(raw))
	for i, l := range raw {
		if isLog {
			l = ansi.Strip(l)
			if j := strings.LastIndex(strings.TrimRight(l, "\r"), "\r"); j >= 0 {
				l = l[j+1:]
			}
			l = strings.TrimRight(l, "\r")
		}
		out[i] = termsafe.SafeLine(strings.ReplaceAll(l, "\t", "    "))
	}
	return out
}

// pagerWrapMark starts a soft-wrapped continuation row.
const pagerWrapMark = "↳ "

// pagerRows soft-wraps the pager's lines to width. A line that fits is one
// row; a longer one continues on rows that start with pagerWrapMark. The
// lines are already escaped, and an escape is plain text, so wrapping can
// split one across rows but never makes it live.
func pagerRows(lines []string, width int) []string {
	width = max(width, 8)
	var rows []string
	for _, l := range lines {
		if ansi.StringWidth(l) <= width {
			rows = append(rows, l)
			continue
		}
		first := ansi.Truncate(l, width, "")
		rows = append(rows, first)
		rest := strings.Split(ansi.Hardwrap(ansi.TruncateLeft(l, ansi.StringWidth(first), ""), width-ansi.StringWidth(pagerWrapMark), true), "\n")
		for _, r := range rest {
			rows = append(rows, pagerWrapMark+r)
		}
	}
	return rows
}

// rows is the pager's lines laid out at width. A key list wraps at spaces,
// with each continuation under the key's text, so a word is never split
// (#1490); a script or log keeps pagerRows' exact-bytes wrap.
func (p *deskPager) rows(width int) []string {
	if !p.keys {
		return pagerRows(p.lines, width)
	}
	indent := strings.Repeat(" ", p.indent)
	if width-len(indent) < 8 {
		// Too narrow to indent and still fit a word: wrap flush left, so
		// no row is wider than the window.
		indent = ""
	}
	width = max(width, 1)
	var rows []string
	for _, l := range p.lines {
		if ansi.StringWidth(l) <= width {
			rows = append(rows, l)
			continue
		}
		head := strings.Split(ansi.Wrap(l, width, ""), "\n")
		rows = append(rows, head[0])
		rest := strings.TrimLeft(strings.TrimPrefix(l, head[0]), " ")
		for _, r := range strings.Split(ansi.Wrap(rest, width-len(indent), ""), "\n") {
			rows = append(rows, indent+r)
		}
	}
	return rows
}

func (m *deskModel) pagerKey(key string) {
	p := m.pager
	page := max(m.height-2, 1)
	last := max(len(p.rows(m.width))-page, 0)
	switch key {
	case "q", "esc", "?":
		m.pager = nil
		m.refreshLanding()
		return
	case "v", "l":
		// v and l close the pagers they open. A key list (?) stays open:
		// in the run view, under its keys list, l and h step the replay.
		if !p.keys {
			m.pager = nil
			m.refreshLanding()
			return
		}
	case "j", "down":
		p.offset++
	case "k", "up":
		p.offset--
	case "space", "f", "pgdown":
		p.offset += page
	case "b", "pgup":
		p.offset -= page
	case "g", "home":
		p.offset = 0
	case "G", "end":
		p.offset = last
	}
	p.offset = min(max(p.offset, 0), last)
}

func (m deskModel) View() tea.View {
	width, height := m.screenWidth(), m.screenHeight()
	var content string
	if m.pager != nil {
		content = m.pagerView(width, height)
	} else if m.rv != nil {
		content = asciiFrame(m.rv.render(m.styles(), width, height), m.opts.ASCII)
	} else if m.tl != nil {
		text, _ := m.timeline().render()
		content = asciiFrame(text, m.opts.ASCII)
	} else {
		content = m.dashboard().render()
	}
	v := tea.NewView(content)
	v.AltScreen = true
	// Ask terminals that speak the Kitty keyboard protocol to mark a held
	// key's repeats, so updateKey can drop a repeated y (#1570). Releases
	// arrive too, as KeyReleaseMsg, which Update ignores. bubbletea pops
	// the protocol while a TTY item has the terminal and pushes it back after.
	v.KeyboardEnhancements.ReportEventTypes = true
	n := 0
	for _, r := range m.rows {
		if r.kind == rowWaiting {
			n++
		}
	}
	v.WindowTitle = asciiFrame(fmt.Sprintf("desk ● %d waiting", n), m.opts.ASCII)
	return v
}

// dashboard is the frame View draws, so the y gate checks the same layout
// the operator sees.
func (m deskModel) dashboard() deskFrame {
	th := m.theme
	opts := m.frame
	opts.Theme = &th
	f := deskFrame{
		snap: m.snap, width: m.screenWidth(), height: m.screenHeight(), now: m.now(), opts: opts,
		cursor: m.cursor, footer: m.footer(), confirming: m.confirm != confirmNone, canUndo: len(m.skips) > 0,
		tlNew: m.tlNewCount(), history: m.history,
	}
	if f.footer == "" {
		// The hints are drawn: offer a only where askAll would open its
		// prompt (CAM-1130). The hints are one line either way, so the
		// layout measured here is the one drawn.
		if ts := m.allTargets(); len(ts) > 0 {
			f.allHidden = !f.focusShownForEach(targetNames(ts))
		}
	}
	return f
}

// hashLines renders a full sha256 for the a prompt: "sha256 <64 hex>" on
// one line when it fits, else in equal chunks of 32, 16 or 8 characters, one
// per line, so the whole hash is on screen at width. A window too narrow for
// 8 gets lines wider than width, which allPages refuses. A hash that is not
// 64 hex characters is never drawn.
func hashLines(st theme.Styles, sha string, width int) []string {
	if !desk.ValidSHA256(sha) {
		return []string{"    " + st.Danger.Render("no valid hash recorded")}
	}
	const label = "    sha256 "
	chunk := 8
	for _, c := range []int{64, 32, 16} {
		if len(label)+c <= width {
			chunk = c
			break
		}
	}
	pad := strings.Repeat(" ", len(label))
	var out []string
	for i := 0; i < len(sha); i += chunk {
		lead := pad
		if i == 0 {
			lead = st.Muted.Render(label)
		}
		out = append(out, lead+st.Fg.Render(sha[i:i+chunk]))
	}
	return out
}

// footer is the prompt, or the last result; "" leaves the key hints.
func (m deskModel) footer() string {
	st := m.styles()
	switch m.confirm {
	case confirmSkip:
		// Only a lost run asks (a plain skip acts at once): it already ran,
		// or part of it did, so "skip" is the wrong word.
		return " " + st.Warn.Render("clear lost run "+itemLabel(m.targets[0].name)+"?") + st.Muted.Render("  y clear · any other key cancels")
	case confirmAll:
		width := m.screenWidth()
		pages := allPages(st, m.targets, width, m.screenHeight())
		if pages == nil {
			// The window shrank below one item since a was pressed.
			return " " + st.Warn.Render("too small for a full sha256; any key cancels")
		}
		// Each header puts what to do first and fits 80 columns.
		head := " " + st.Warn.Render(fmt.Sprintf("run these %d?", len(m.targets)))
		page := fmt.Sprintf("  page %d/%d · ", m.page+1, len(pages))
		switch {
		case len(pages) == 1:
			head += st.Muted.Render("  y run · any other key cancels")
		case m.refused:
			head += st.Muted.Render(page) + st.Warn.Render("not run: see every page first (space)")
		case m.allShown():
			head += st.Muted.Render(page + "y run · space/b page · esc cancels")
		default:
			head += st.Muted.Render(page + "space next · y after the last page · esc cancels")
		}
		lines := []string{cut(head, width)}
		for _, i := range pages[min(m.page, len(pages)-1)] {
			lines = append(lines, allBlock(st, m.targets[i], width)...)
		}
		return strings.Join(lines, "\n")
	}
	if m.message != "" {
		return " " + m.message
	}
	return ""
}

func (m deskModel) pagerView(width, height int) string {
	st := m.styles()
	p := m.pager
	rows := max(height-2, 1)
	all := p.rows(width)
	pos := fmt.Sprintf("%d-%d/%d", min(p.offset+1, len(all)), min(p.offset+rows, len(all)), len(all))
	lines := []string{cut(st.Header.Render(p.title)+st.Muted.Render("  "+pos), width)}
	for i := p.offset; i < len(all) && i < p.offset+rows; i++ {
		lines = append(lines, all[i])
	}
	for len(lines) < height-1 {
		lines = append(lines, "")
	}
	closeHint := "q close"
	if p.keys {
		closeHint = "? or q close"
	}
	lines = append(lines, cut(st.Muted.Render(" j/k scroll · space/b page · g/G top/bottom · "+closeHint), width))
	return strings.Join(lines, "\n")
}

// startTTY claims a TTY item at the hash shown and begins its run with this
// process as the owner, then hands it to tea.Exec.
func (m deskModel) startTTY(t target) tea.Cmd {
	d, argv := m.d, m.ttyArgv
	return func() tea.Msg {
		// The rc file comes first: once Claim succeeds, every later failure
		// leaves the item in running/ with no owner.
		rcFile, err := os.CreateTemp("", "forgectl-desk-rc-*")
		if err != nil {
			return deskTTYReadyMsg{err: fmt.Errorf("desk: rc file for %s: %w", itemLabel(t.name), err), name: t.name}
		}
		rcPath := rcFile.Name()
		if err := rcFile.Close(); err != nil {
			_ = os.Remove(rcPath)
			return deskTTYReadyMsg{err: err, name: t.name}
		}
		c, err := d.Claim(t.name, t.sha)
		if err != nil {
			_ = os.Remove(rcPath)
			return deskTTYReadyMsg{err: err, name: t.name}
		}
		run, err := newTTYRun(d, c, rcPath, argv)
		return deskTTYReadyMsg{run: run, err: err, name: t.name, sha: t.sha}
	}
}

// ttyRun is a TTY item run in the desk's own terminal. It is a tea.ExecCommand:
// tea suspends the dashboard, sets stdin and stdout to the terminal, and calls
// Run.
//
// The command is script(1) recording to done/<name>.log, around bash reading
// the verified bytes from fd 3 (see desk.AttachScript): the running/ record is
// never executed. The rc comes from a file the wrapper writes, since script(1)
// does not reliably pass its child's status back. Nothing here starts a new
// process group, so the script keeps the terminal's foreground and its
// prompts work.
type ttyRun struct {
	claimed *desk.Claimed
	run     *desk.Run
	cmd     *osexec.Cmd
	rcPath  string
	// log is done/<name>.log, created exclusively through the pinned root
	// and handed to script(1) as fd 4 (ttyLogFD): script never resolves a
	// path into the desk, so a symlink or a renamed desk cannot redirect it.
	log *os.File
	// logPath is where log is, for the dashboard's report of the run.
	logPath string
}

// ttyLogFD is the log operand script(1) gets: the log the desk created, on
// fd 4, after the script on fd 3.
const ttyLogFD = "/dev/fd/4"

func newTTYRun(d deskBackend, c *desk.Claimed, rcPath string, argv func(rcPath string) []string) (*ttyRun, error) {
	// Only a script runs in the terminal: bash reads the claimed bytes as a
	// script, and a manifest's bytes must never reach it that way.
	if c.Kind != desk.KindScript || !c.TTY {
		_ = os.Remove(rcPath)
		return nil, errors.Join(fmt.Errorf("desk: %s is a %s, not a TTY script; it does not run in the terminal", itemLabel(c.Name), c.Kind), d.Release(c.Name, desk.SkipLaunchFailed))
	}
	// A TTY item starts where a detached one does: in the home directory,
	// with the operator's environment minus bash's startup hooks. It is
	// settled before the run begins, so a missing home releases the claim
	// (launch-failed) rather than recording a run. Only Dir and Env are read
	// from itemEnv: script(1) is not chosen until the log exists.
	itemEnv := &osexec.Cmd{}
	if err := desk.ApplyItemEnv(itemEnv, c.Name); err != nil {
		_ = os.Remove(rcPath)
		return nil, errors.Join(err, d.Release(c.Name, desk.SkipLaunchFailed))
	}
	run, err := d.BeginRun(c.Name, os.Getpid())
	if err != nil {
		// The claim has no owner: end it in skipped/ rather than leave it
		// in running/ until the claim grace calls it lost.
		_ = os.Remove(rcPath)
		return nil, errors.Join(err, d.Release(c.Name, desk.SkipLaunchFailed))
	}
	logF, err := d.CreateLog(c.Name)
	if errors.Is(err, fs.ErrExist) {
		// Another run's log took the name after BeginRun's check: end this
		// run in skipped/ (name-reused) and leave that record alone.
		_ = os.Remove(rcPath)
		return nil, errors.Join(err, run.Abandon(desk.SkipReused))
	}
	if err != nil {
		// The run has begun (RUN-START is written): end it, as the
		// supervisor does when its log cannot be created.
		_ = os.Remove(rcPath)
		return nil, errors.Join(err, run.Finish(2, "internal"))
	}
	a := argv(rcPath)
	cmd := osexec.CommandContext(context.Background(), a[0], a[1:]...) //nolint:gosec // G204: script(1) and bash at fixed paths; the item arrives on fd 3
	cmd.Dir, cmd.Env = itemEnv.Dir, ttyEnv(itemEnv.Env)
	return &ttyRun{claimed: c, run: run, cmd: cmd, rcPath: rcPath, log: logF, logPath: filepath.Join(d.Path(), desk.DirDone, c.Name+".log")}, nil
}

// Run starts the command with the verified bytes on fd 3 and waits for it.
func (r *ttyRun) Run() error {
	defer r.closeLog()
	release, err := r.claimed.AttachScript(r.cmd)
	if err != nil {
		return err
	}
	r.cmd.ExtraFiles = append(r.cmd.ExtraFiles, r.log) // fd 4, after the script on fd 3
	err = r.cmd.Start()
	release()
	r.closeLog() // the child holds its own copy
	if err != nil {
		return err
	}
	return r.cmd.Wait()
}

func (r *ttyRun) closeLog() {
	if r.log != nil {
		_ = r.log.Close()
		r.log = nil
	}
}

func (r *ttyRun) SetStdin(in io.Reader) {
	if r.cmd.Stdin == nil {
		r.cmd.Stdin = in
	}
}

func (r *ttyRun) SetStdout(out io.Writer) {
	if r.cmd.Stdout == nil {
		r.cmd.Stdout = out
	}
}

func (r *ttyRun) SetStderr(out io.Writer) {
	if r.cmd.Stderr == nil {
		r.cmd.Stderr = out
	}
}

// finish reads the rc the wrapper wrote and records the end of the run.
// runErr is what Run returned: a command that never started is rc 127.
func (r *ttyRun) finish(runErr error) (int, error) {
	r.closeLog()              // Run may never have been called
	defer os.Remove(r.rcPath) //nolint:errcheck // a leftover temp file is harmless
	rc := 2
	var startErr *osexec.Error
	switch data, err := os.ReadFile(r.rcPath); {
	case errors.As(runErr, &startErr) || (runErr != nil && r.cmd.Process == nil):
		rc = 127
	case err == nil && strings.TrimSpace(string(data)) != "":
		if v, perr := strconv.Atoi(strings.TrimSpace(string(data))); perr == nil {
			rc = v
		}
	}
	reason := desk.StepOK
	if rc != 0 {
		reason = desk.StepFailed
	}
	if err := r.run.Finish(rc, reason); err != nil {
		return rc, err
	}
	if rc == 127 && runErr != nil {
		return rc, fmt.Errorf("desk: could not start %s: %w", itemLabel(r.claimed.Name), runErr)
	}
	return rc, nil
}

// ttyWrapper runs the script and writes its status to the rc file:
// $1 is bash, $2 the script operand (desk.ScriptFDPath), $3 the rc file. It
// first closes fd 4, the log script(1) was handed: script holds its own
// descriptor on the log, and the item and anything it starts must not hold
// a writable one on the done/ record. (fd 3 is closed by the desk's prelude
// inside the script itself.)
const ttyWrapper = `exec 4>&-; "$1" "$2"; echo $? > "$3"`

// reportEnded turns a "started X" line still on screen into X's outcome once
// its run has ended, so the footer never says a finished run just started.
func (m *deskModel) reportEnded() {
	if m.runStarted == "" || m.snap == nil {
		return
	}
	for _, it := range m.snap.Running {
		if it.Name == m.runStarted && it.State == desk.StateLost {
			if m.message == m.startedLine {
				m.message = m.styles().Warn.Render(safeMessage(itemLabel(it.Name) + " was lost mid-run · " + lostNext))
			}
			m.runStarted, m.startedLine = "", ""
			return
		}
	}
	for _, it := range m.snap.Done {
		if it.Name != m.runStarted {
			continue
		}
		if m.message == m.startedLine {
			outcome, style := "ok", m.styles().OK
			switch {
			case it.ExitCode == nil:
				outcome, style = "no exit recorded", m.styles().Muted
			case *it.ExitCode != 0:
				outcome, style = "exit "+strconv.Itoa(*it.ExitCode), m.styles().Danger
			}
			m.message = style.Render(safeMessage(itemLabel(it.Name) + " ended: " + outcome))
		}
		m.runStarted, m.startedLine = "", ""
		return
	}
}

// timeline is the frame View draws while the timeline is open.
func (m deskModel) timeline() tlFrame {
	th := m.theme
	footer := ""
	if m.message != "" {
		footer = " " + m.message
	}
	f := tlFrame{
		snap: m.snap, steps: m.frame.Steps, width: m.screenWidth(), height: m.screenHeight(),
		now: m.now(), seen: m.tlSeen, theme: &th, footer: footer,
	}
	if m.tl != nil {
		f.cursor, f.offset = m.tl.cursor, m.tl.offset
	}
	return f
}

// tlNewCount is how many timeline entries are new since the operator last
// closed it.
func (m deskModel) tlNewCount() int {
	n := 0
	for _, e := range deskTimeline(m.snap) {
		if tlNew(e, m.tlSeen) {
			n++
		}
	}
	return n
}

// openTimeline opens the timeline on its newest entry.
func (m deskModel) openTimeline() deskModel {
	m.tl = &deskTimelineView{}
	m.syncTimeline()
	return m
}

// closeTimeline goes back to the dashboard. What was on the timeline has
// now been seen, so it is no longer new.
func (m *deskModel) closeTimeline() {
	m.tl = nil
	m.tlSeen = m.now()
	m.refreshLanding()
}

// syncTimeline keeps the selection on the same item across a rescan (by
// name), and the scroll where the frame drew it.
func (m *deskModel) syncTimeline() {
	v := m.tl
	if v == nil {
		return
	}
	entries := deskTimeline(m.snap)
	// A name can be on two entries (a run in done/ and a later item skipped
	// as name-reused), so the selection is the name and the kind of row.
	if v.name != "" {
		if i := slices.IndexFunc(entries, func(e tlEntry) bool { return e.row.item.Name == v.name && e.row.kind == v.kind }); i >= 0 {
			v.cursor = i
		}
	}
	v.cursor = min(max(v.cursor, 0), max(len(entries)-1, 0))
	v.name = ""
	if len(entries) > 0 {
		v.name, v.kind = entries[v.cursor].row.item.Name, entries[v.cursor].row.kind
	}
	_, v.offset = m.timeline().render()
}

// selectedEntry is the timeline's selected entry.
func (m deskModel) selectedEntry() (tlEntry, bool) {
	entries := deskTimeline(m.snap)
	if m.tl == nil || len(entries) == 0 {
		return tlEntry{}, false
	}
	return entries[min(max(m.tl.cursor, 0), len(entries)-1)], true
}

// timelineRunView opens the run view for an entry that ran. One that did
// not says so: its name may belong to another item's run (a name-reused
// skip), which must not be shown as its own (#1106).
func (m deskModel) timelineRunView(e tlEntry) (tea.Model, tea.Cmd) {
	if !e.hasRun() {
		m.message = m.styles().Muted.Render(safeMessage(itemLabel(e.row.item.Name) + " did not run, so there is no run to show · v shows its script"))
		return m, nil
	}
	return m.openRunViewOf(e.row, true)
}

// timelineKey handles a key while the timeline is open. Nothing here runs or
// skips an item: enter on a waiting entry goes back to the dashboard with it
// selected, where y acts only on the hash the focus panel shows (#1098).
func (m deskModel) timelineKey(key string) (tea.Model, tea.Cmd) {
	m.message = ""
	v := m.tl
	n := len(deskTimeline(m.snap))
	switch key {
	case "t", "esc", "q":
		m.closeTimeline()
		return m, nil
	case "j", "down":
		v.cursor = min(v.cursor+1, max(n-1, 0))
	case "k", "up":
		v.cursor = max(v.cursor-1, 0)
	case "g", "home":
		v.cursor = 0
	case "G", "end":
		v.cursor = max(n-1, 0)
	case "enter":
		e, ok := m.selectedEntry()
		if !ok {
			return m, nil
		}
		// What needs you is acted on from the dashboard: y on a waiting
		// item's hash, s to clear a lost run.
		if i := slices.IndexFunc(m.rows, func(r queueRow) bool { return r.item.Name == e.row.item.Name && r.kind == e.row.kind }); i >= 0 && e.needsYou() {
			m.closeTimeline()
			m.cursor = i
			m.chooseSelection()
			return m, nil
		}
		return m.timelineRunView(e)
	case "r":
		if e, ok := m.selectedEntry(); ok {
			return m.timelineRunView(e)
		}
		return m, nil
	case "l":
		e, ok := m.selectedEntry()
		if !ok {
			return m, nil
		}
		return m, m.logOf(e.row, true)
	case "v":
		e, ok := m.selectedEntry()
		return m, m.viewOf(e.row, ok)
	}
	v.name = ""
	m.syncTimeline()
	return m, nil
}

// Package notify posts a desktop notification on macOS. It knows nothing of
// forgectl's own types: a caller hands it a [Message] of plain strings, and on
// any other platform Notify is a no-op.
//
// # Senders
//
// macOS credits a notification to the app that posted it, and a click opens
// that app. Notify tries up to three senders in this order and stops at the
// first that posts, so a missing or failing one never loses the signal:
//
//  1. herdr-app, when it is on PATH and its command list has app.notify
//     (herdrapp.go). The banner is the app's own, and the app handles the
//     click: it shows the terminal that raised the banner. No shell string
//     is involved.
//  2. terminal-notifier, when it is on PATH. A click runs a command (forgectl
//     herdr _focus-terminal, which shows the herdr-app tab of that terminal)
//     and brings herdr-app forward. It exits 3 when its notification
//     permission is off.
//  3. osascript. Its banners belong to Script Editor, so a click opens Script
//     Editor's file panel: the signal arrives, only the click target is lost.
//
// The first two take a group, which lets a later call replace or remove the
// banner.
//
// # ARGV-PASSING IS LOAD-BEARING
//
// The title and body reach every sender as argv elements, never spliced into
// a script or a shell string. herdr-app gets them inside one element, a JSON
// object encoding/json built. For osascript the AppleScript source is the
// constant notifyScript and the strings arrive as `on run argv` arguments,
// so a body carrying quotes, `& do shell script "…"`, or `$(...)` stays a
// string. internal/clip's file_darwin.go follows the same rule.
//
// terminal-notifier's -execute value is the one shell string here (its click
// runs it through /bin/sh). It is built by clickCommand from only three
// parts: forgectl's own executable path, the fixed verb, and ids that passed
// idPattern, each single-quoted by shellQuote. The title and body never
// enter it. Never build it with fmt.Sprintf over caller text.
package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/herdrapp"
	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Sender names, as Sent.Sender reports them.
const (
	SenderHerdrApp         = herdrAppBinary
	SenderTerminalNotifier = "terminal-notifier"
	SenderOsascript        = "osascript"
)

// herdrAppBundle is herdr-app's bundle id: a click brings it forward.
const herdrAppBundle = "dev.herdr.app"

// herdrAppBinary is the herdr-app CLI: the first sender, and what the click
// command drives. Its name is set in one place, internal/herdrapp.
const herdrAppBinary = herdrapp.AppBinary

// notifyScript shows argv[1] as the notification body under argv[0] as its
// title. Both arrive as positional arguments; see the package doc.
const notifyScript = "on run argv\n\tdisplay notification (item 2 of argv) with title (item 1 of argv)\nend run"

// Caps on the two fields, in runes of termsafe.SafeLineMax output. A
// notification banner shows far less than either; the caps bound what a
// hostile or runaway value can put on a command line.
const (
	maxTitleRunes = 64
	maxBodyRunes  = 256
)

// maxIDLen caps a group or terminal id; idPattern enforces it.
const maxIDLen = 64

// idPattern is every id that may reach a sender or the click command: a
// group, and a herdr-app terminal address. herdr-app takes the same set as a
// tag.
var idPattern = lazyregexp.New(`^[A-Za-z0-9_-]{1,64}$`)

// defaultTimeout bounds one sender invocation. A notification is a courtesy:
// a hung sender must not hold up the caller that asked for it.
const defaultTimeout = 5 * time.Second

// Message is one notification.
type Message struct {
	Title string
	Body  string
	// Group names the banner so a later Notify with the same group replaces
	// it and Remove clears it. Empty, or not matching idPattern: no group.
	// GroupID builds a valid one from any key.
	Group string
	// Terminal is the herdr-app terminal (HC_TERMINAL_ID) a click shows.
	// Empty, or not matching idPattern: a click only brings herdr-app forward.
	Terminal string
}

// Sent says how a notification went out.
type Sent struct {
	// Sender is the sender that posted it: SenderHerdrApp,
	// SenderTerminalNotifier or SenderOsascript. Empty when nothing was
	// posted (off darwin).
	Sender string
	// Fallback is the failure of every sender tried before Sender, nil when
	// none failed. A sender that is not installed, or a herdr-app without
	// app.notify, was not tried and is no failure.
	Fallback error
}

// Client posts notifications through exec.Runner (never os/exec directly).
type Client struct {
	run exec.Runner

	// goos is runtime.GOOS by default; WithGOOS overrides it for tests.
	goos string

	// lookPath finds terminal-notifier and herdr-app; WithLookPath overrides
	// it so tests never see the host's binaries.
	lookPath func(string) (string, error)

	// executable is forgectl's own path, for the click command.
	executable func() (string, error)

	// timeout bounds each sender call.
	timeout time.Duration

	// appHung and tnHung are set once that sender runs out of time in Remove,
	// which then no longer asks it.
	appHung, tnHung atomic.Bool
}

// Option configures a Client at construction.
type Option func(*Client)

// WithGOOS overrides the platform Notify checks against: a test-only hook,
// as in internal/clip.
func WithGOOS(goos string) Option {
	return func(c *Client) { c.goos = goos }
}

// WithLookPath overrides how terminal-notifier and herdr-app are found.
func WithLookPath(fn func(string) (string, error)) Option {
	return func(c *Client) { c.lookPath = fn }
}

// WithExecutable overrides how forgectl's own path is found.
func WithExecutable(fn func() (string, error)) Option {
	return func(c *Client) { c.executable = fn }
}

// New builds a Client over the given Runner.
func New(run exec.Runner, opts ...Option) *Client {
	c := &Client{
		run:        run,
		goos:       runtime.GOOS,
		lookPath:   osexec.LookPath,
		executable: os.Executable,
		timeout:    defaultTimeout,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Supported reports whether Notify posts anything on this platform: only
// darwin does. Elsewhere Notify is a no-op that returns nil, so a caller that
// wants to know whether anyone was told asks this first.
func (c *Client) Supported() bool { return c.goos == "darwin" }

// Sender names the sender Notify uses here when herdr-app does not post:
// terminal-notifier when it is on PATH, else osascript. Empty off darwin. It
// spawns nothing, so it cannot say whether herdr-app has app.notify.
func (c *Client) Sender() string {
	if !c.Supported() {
		return ""
	}
	if _, ok := c.terminalNotifier(); ok {
		return SenderTerminalNotifier
	}
	return SenderOsascript
}

// SenderPath is where terminal-notifier is, when Sender would use it.
func (c *Client) SenderPath() (string, bool) {
	if !c.Supported() {
		return "", false
	}
	return c.terminalNotifier()
}

func (c *Client) terminalNotifier() (string, bool) {
	p, err := c.lookPath(SenderTerminalNotifier)
	return p, err == nil && p != ""
}

// attempt is one sender Notify may use.
type attempt struct {
	sender string
	post   func(context.Context) error
}

// Notify posts one desktop notification. Off darwin it returns a zero Sent
// and nil without spawning anything. Title and body are rendered inert and
// capped with termsafe.SafeLineMax first, and a returned error is sanitized,
// because *exec.CommandError echoes its argv verbatim.
//
// It tries the senders in the package doc's order. When one fails the next
// posts the same text, and Sent.Fallback carries the failures; the returned
// error is non-nil only when no sender posted.
func (c *Client) Notify(ctx context.Context, m Message) (Sent, error) {
	if !c.Supported() {
		return Sent{}, nil
	}
	title := termsafe.SafeLineMax(m.Title, maxTitleRunes)
	body := termsafe.SafeLineMax(m.Body, maxBodyRunes)

	var attempts []attempt
	if app, ok := c.herdrApp(); ok {
		attempts = append(attempts, attempt{SenderHerdrApp, func(ctx context.Context) error {
			return c.appNotify(ctx, app, title, body, m)
		}})
	}
	if tn, ok := c.terminalNotifier(); ok {
		attempts = append(attempts, attempt{SenderTerminalNotifier, func(ctx context.Context) error {
			args := c.terminalNotifierArgs(title, body, m)
			// The caller shows a failure in one capped line: without its
			// argv, the exit status and stderr that say why still fit.
			return c.runSender(exec.WithOpaqueArgs(ctx, 0, len(args)), tn, args)
		}})
	}
	attempts = append(attempts, attempt{SenderOsascript, func(ctx context.Context) error {
		args := []string{"-e", notifyScript, "--", title, body}
		return c.runSender(exec.WithOpaqueArgs(ctx, len(args)-2, 2), SenderOsascript, args)
	}})

	var failed error
	for i, a := range attempts {
		err := runBounded(ctx, c.share(ctx, len(attempts)-i), a.post)
		if err == nil {
			return Sent{Sender: a.sender, Fallback: failed}, nil
		}
		if errors.Is(err, errNoAppCommand) {
			continue
		}
		failed = addFailure(failed, fmt.Errorf("%s notification: %w", a.sender, termsafe.Error(err)))
		if ctx.Err() != nil {
			// The caller's own deadline is spent: the next sender would
			// start already cancelled.
			break
		}
	}
	return Sent{}, failed
}

// addFailure appends err to failed on one line (errors.Join would put a
// newline into a one-line warning).
func addFailure(failed, err error) error {
	if failed == nil {
		return err
	}
	return fmt.Errorf("%w; %w", failed, err)
}

// share bounds one sender when left senders, itself included, may still have
// to run: an equal part of what the caller's deadline leaves, so a slow or
// hung one (a cold start, a value it mis-parses) cannot use the whole budget
// and leave the ones after it none.
func (c *Client) share(ctx context.Context, left int) time.Duration {
	d := c.timeout
	if dl, ok := ctx.Deadline(); ok {
		if part := time.Until(dl) / time.Duration(left); part < d {
			d = part
		}
	}
	return d
}

// runBounded runs fn under its own timeout, inside the caller's ctx. A failure
// after that time ran out always unwraps to the context's error: a killed
// child reports only its signal.
func runBounded(ctx context.Context, d time.Duration, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	err := fn(ctx)
	if err != nil && ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
		return fmt.Errorf("%w: %w", ctx.Err(), err)
	}
	return err
}

func (c *Client) runSender(ctx context.Context, name string, args []string) error {
	_, err := c.run.Run(ctx, name, args...)
	return err
}

// terminalNotifierArgs is terminal-notifier's argv. Title and body are
// separate elements; only clickCommand's output is a shell string. Every
// free-text value goes through tnValue.
func (c *Client) terminalNotifierArgs(title, body string, m Message) []string {
	args := []string{"-title", tnValue(title), "-message", tnValue(body)}
	if idPattern.MatchString(m.Group) {
		args = append(args, "-group", m.Group)
	}
	herdrApp, ok := c.herdrApp()
	if !ok {
		return args
	}
	if cmd, ok := c.clickCommand(herdrApp, m.Terminal); ok {
		args = append(args, "-execute", tnValue(cmd))
	}
	return append(args, "-activate", herdrAppBundle)
}

// tnValue escapes one option value for terminal-notifier. It reads values
// through NSUserDefaults, which parses each as a property list: one starting
// with [, (, { or a quote is misread, and the notification fails (exit 2) or
// hangs until the timeout. terminal-notifier strips one leading backslash
// from every string value (AppDelegate.m, objectForKeyedSubscript:), so a
// backslash in front of every value is exact for all of them.
func tnValue(s string) string { return "\\" + s }

// herdrApp is the absolute path of herdr-app, when it is installed. A click
// runs from launchd's bare PATH, so the click command names it in full.
func (c *Client) herdrApp() (string, bool) {
	p, err := c.lookPath(herdrAppBinary)
	if err != nil || p == "" {
		return "", false
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	return abs, true
}

// clickCommand is the shell command a click runs: forgectl herdr
// _focus-terminal for
// one herdr-app terminal. It returns false, so the click only brings
// herdr-app forward, when the terminal id is not one idPattern accepts or
// forgectl's own path is unknown.
//
// The executable path is not resolved through symlinks: brew's link
// (/opt/homebrew/bin/forgectl) outlives an upgrade, a versioned Caskroom path
// does not, and a banner can sit in Notification Center across one.
func (c *Client) clickCommand(herdrApp, terminal string) (string, bool) {
	if !idPattern.MatchString(terminal) {
		return "", false
	}
	self, err := c.executable()
	if err != nil || self == "" {
		return "", false
	}
	self, err = filepath.Abs(self)
	if err != nil {
		return "", false
	}
	parts := []string{self, "herdr", "_focus-terminal", "--terminal", terminal, "--herdr-app", herdrApp}
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = shellQuote(p)
	}
	return strings.Join(quoted, " "), true
}

// shellQuote single-quotes s for /bin/sh. Each single quote in s closes the
// quoted run, is written as a backslash-escaped quote, and reopens it, so no
// character inside is special to the shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Remove clears the banner of a group. A banner does not record which sender
// posted it (herdr-app may have been closed then and open now), so it asks
// each one that has groups: herdr-app, when it has the command, and
// terminal-notifier. It does nothing off darwin, for a group idPattern
// rejects, or for an osascript banner, which has no group. Best effort: the
// caller drops the error or reports it, never fails on it.
//
// A sender that runs out of time is not asked again by this Client, so a
// caller with many banners to clear waits for a hung one once if it keeps the
// Client. The other sender is still asked for each.
func (c *Client) Remove(ctx context.Context, group string) error {
	if !c.Supported() || !idPattern.MatchString(group) {
		return nil
	}
	tn, hasTN := c.terminalNotifier()
	hasTN = hasTN && !c.tnHung.Load()
	var failed error
	if app, ok := c.herdrApp(); ok && !c.appHung.Load() {
		left := 1
		if hasTN {
			left = 2
		}
		err := runBounded(ctx, c.share(ctx, left), func(ctx context.Context) error { return c.appWithdraw(ctx, app, group) })
		if errors.Is(err, context.DeadlineExceeded) {
			c.appHung.Store(true)
		}
		if err != nil && !errors.Is(err, errNoAppCommand) {
			failed = fmt.Errorf("herdr-app withdraw: %w", termsafe.Error(err))
		}
	}
	// With the caller's time already spent, terminal-notifier would start
	// cancelled and count as hung without having been asked.
	if hasTN && ctx.Err() == nil {
		err := runBounded(ctx, c.timeout, func(ctx context.Context) error { return c.runSender(ctx, tn, []string{"-remove", group}) })
		if errors.Is(err, context.DeadlineExceeded) {
			c.tnHung.Store(true)
		}
		if err != nil {
			failed = addFailure(failed, fmt.Errorf("terminal-notifier remove: %w", termsafe.Error(err)))
		}
	}
	return failed
}

// GroupID builds a group id from a kind ("desk") and any key: the
// key's runes outside idPattern's set become '-', and the whole is capped
// at the pattern's limit. Two keys that differ only in those runes share a
// group; callers key by names that are already plain.
func GroupID(kind, key string) string {
	var b strings.Builder
	for _, r := range "forgectl-" + kind + "-" + key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= maxIDLen {
			break
		}
	}
	return b.String()
}

// ValidID reports whether id may be a group or a click target.
func ValidID(id string) bool { return idPattern.MatchString(id) }

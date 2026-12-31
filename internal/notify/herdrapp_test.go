package notify

// Test plan for herdrapp.go and its place in Notify and Remove
//
//   [x] herdr-app with app.notify posts first, title and body as strings in
//       one JSON argument, and no other sender runs
//   [x] A body that parses as JSON stays a string; hostile text stays one value
//   [x] An invalid group or terminal is left out
//   [x] herdr-app missing, without the command, or failing in any way: the
//       next sender posts; only a failure is reported as Fallback
//   [x] osascript still posts when both senders before it fail
//   [x] All three failing returns all three errors on one line
//   [x] A hung herdr-app leaves both later senders time
//   [x] A real child: exit codes, herdr-app's reason, no item text in the error
//   [x] Off darwin nothing spawns
//   [x] Remove asks both senders; each failing leaves the other asked
//   [x] Remove stops asking a sender that hung, and only that one

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
)

const newAppCommands = `[{"name":"app.help"},{"name":"app.notify"},{"name":"app.withdraw_notification"}]`

// newApp is a FakeRunner whose herdr-app has the notification commands and
// answers `do` with reply and err. Every other sender answers with others.
func newApp(reply string, err error, others func(name string) error) *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		switch {
		case name == appPath && args[0] == "commands":
			return newAppCommands, nil
		case name == appPath:
			return reply, err
		case others != nil:
			return "", others(name)
		}
		return "", nil
	}}
}

func appClient(run exec.Runner, found map[string]string) *Client {
	return New(run, WithGOOS("darwin"), WithLookPath(look(found)),
		WithExecutable(func() (string, error) { return selfPath, nil }))
}

// names is the binaries called, in order.
func names(fake *exec.FakeRunner) string {
	var ns []string
	for _, c := range fake.Calls {
		ns = append(ns, filepath.Base(c.Name))
	}
	return strings.Join(ns, " ")
}

func TestNotify_HerdrAppPostsFirst(t *testing.T) {
	fake := newApp(`{"ok": true}`, nil, nil)
	sent, err := appClient(fake, both()).Notify(context.Background(), Message{Title: "1 waiting", Body: "item", Group: "forgectl-desk-x", Terminal: "t146"})
	if err != nil || sent != (Sent{Sender: SenderHerdrApp}) {
		t.Fatalf("Notify = %+v, %v; want herdr-app with no fallback", sent, err)
	}
	if got := names(fake); got != "herdr-app herdr-app" {
		t.Fatalf("called %q, want only herdr-app (its command list, then the post)", got)
	}
	want := []string{"do", "app.notify", `{"title":"1 waiting","body":"item","tag":"forgectl-desk-x","terminal":"t146"}`}
	if got := fake.Last().Args; strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("args = %q, want %q", got, want)
	}
}

func TestNotify_HerdrAppTextStaysAString(t *testing.T) {
	for _, body := range []string{"42", "null", `["a"]`, `{"x":1}`, `","terminal":"t9`, "--tag", "'; touch /tmp/p; $(id)"} {
		fake := newApp(`{"ok": true}`, nil, nil)
		if _, err := appClient(fake, both()).Notify(context.Background(), Message{Title: body, Body: body}); err != nil {
			t.Fatalf("Notify(%q): %v", body, err)
		}
		args := fake.Last().Args
		var got map[string]any
		if len(args) != 3 || json.Unmarshal([]byte(args[2]), &got) != nil {
			t.Fatalf("args = %q, want one JSON object", args)
		}
		if len(got) != 2 || got["title"] != body || got["body"] != body {
			t.Errorf("arguments for %q = %v, want only the title and body, unchanged", body, got)
		}
	}
}

func TestNotify_HerdrAppDropsInvalidIDs(t *testing.T) {
	fake := newApp(`{"ok": true}`, nil, nil)
	if _, err := appClient(fake, both()).Notify(context.Background(), Message{Title: "t", Body: "b", Group: "bad group", Terminal: "t1;x"}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if got := fake.Last().Args[2]; got != `{"title":"t","body":"b"}` {
		t.Errorf("arguments = %s, want no tag and no terminal", got)
	}
}

// Whatever herdr-app does short of saying ok, the operator is still told.
func TestNotify_HerdrAppFallsThroughToTheNextSender(t *testing.T) {
	boom := errors.New("exit status 2")
	cases := []struct {
		name         string
		commands     string
		commandsErr  error
		reply        string
		replyErr     error
		wantFallback bool
	}{
		{name: "no window", commands: newAppCommands, replyErr: boom, wantFallback: true},
		{name: "ok is false", commands: newAppCommands, reply: `{"ok":false}`, wantFallback: true},
		{name: "a reply without ok", commands: newAppCommands, reply: `{}`, wantFallback: true},
		{name: "a reply that is not JSON", commands: newAppCommands, reply: "posted", wantFallback: true},
		{name: "no reply", commands: newAppCommands, wantFallback: true},
		{name: "the command list fails", commandsErr: boom, wantFallback: true},
		{name: "the command list is not JSON", commands: "usage", wantFallback: true},
		{name: "no app.notify", commands: `[{"name":"app.help"}]`},
		{name: "an empty command list", commands: `[]`},
	}
	for _, tc := range cases {
		for _, next := range []string{SenderTerminalNotifier, SenderOsascript} {
			t.Run(tc.name+" then "+next, func(t *testing.T) {
				fake := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
					switch {
					case name != appPath:
						return "", nil
					case args[0] == "commands":
						return tc.commands, tc.commandsErr
					}
					return tc.reply, tc.replyErr
				}}
				found := both()
				if next == SenderOsascript {
					delete(found, SenderTerminalNotifier)
				}
				sent, err := appClient(fake, found).Notify(context.Background(), Message{Title: "t", Body: "b"})
				if err != nil || sent.Sender != next {
					t.Fatalf("Notify = %+v, %v; want %s", sent, err, next)
				}
				if (sent.Fallback != nil) != tc.wantFallback {
					t.Errorf("Fallback = %v, want one: %v", sent.Fallback, tc.wantFallback)
				}
				if got := filepath.Base(fake.Last().Name); got != next {
					t.Errorf("last call = %s, want %s", got, next)
				}
			})
		}
	}
}

func TestNotify_NoHerdrAppIsNeverCalled(t *testing.T) {
	fake := &exec.FakeRunner{}
	sent, err := appClient(fake, map[string]string{SenderTerminalNotifier: tnPath}).Notify(context.Background(), Message{Title: "t", Body: "b"})
	if err != nil || sent != (Sent{Sender: SenderTerminalNotifier}) || names(fake) != "terminal-notifier" {
		t.Errorf("Notify = %+v, %v after %q; want terminal-notifier alone", sent, err, names(fake))
	}
}

func TestNotify_OsascriptPostsWhenBothBeforeItFail(t *testing.T) {
	appErr, tnErr := errors.New("app down"), errors.New("tn down")
	fake := newApp("", appErr, func(name string) error {
		if name == tnPath {
			return tnErr
		}
		return nil
	})
	sent, err := appClient(fake, both()).Notify(context.Background(), Message{Title: "t", Body: "b"})
	if err != nil || sent.Sender != SenderOsascript {
		t.Fatalf("Notify = %+v, %v; want osascript", sent, err)
	}
	if !errors.Is(sent.Fallback, appErr) || !errors.Is(sent.Fallback, tnErr) {
		t.Errorf("Fallback = %v, want both failures", sent.Fallback)
	}
}

func TestNotify_AllThreeFailing(t *testing.T) {
	appErr, restErr := errors.New("app down"), errors.New("rest down")
	fake := newApp("", appErr, func(string) error { return restErr })
	sent, err := appClient(fake, both()).Notify(context.Background(), Message{Title: "t", Body: "b"})
	if sent != (Sent{}) || !errors.Is(err, appErr) || !errors.Is(err, restErr) {
		t.Fatalf("Notify = %+v, %v; want nothing sent and every failure", sent, err)
	}
	for _, s := range []string{"herdr-app notification: ", "terminal-notifier notification: ", "osascript notification: "} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q does not name %q", err, s)
		}
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("error %q spans lines", err)
	}
}

// hangRunner blocks the named binaries until their context ends.
type hangRunner struct {
	hang map[string]bool
	live map[string]bool // whether each other binary started with time left
}

func (h *hangRunner) Run(ctx context.Context, name string, _ ...string) (string, error) {
	if h.hang[name] {
		<-ctx.Done()
		return "", ctx.Err()
	}
	h.live[name] = ctx.Err() == nil
	return "", nil
}

type hangOnly struct {
	*exec.FakeRunner
	*hangRunner
}

func (h hangOnly) Run(ctx context.Context, name string, args ...string) (string, error) {
	return h.hangRunner.Run(ctx, name, args...)
}

func TestNotify_HungSendersLeaveTheLaterOnesTime(t *testing.T) {
	for _, tc := range []struct {
		hang []string
		want string
	}{
		{[]string{appPath}, SenderTerminalNotifier},
		{[]string{appPath, tnPath}, SenderOsascript},
	} {
		h := &hangRunner{hang: map[string]bool{}, live: map[string]bool{}}
		for _, n := range tc.hang {
			h.hang[n] = true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		sent, err := appClient(hangOnly{&exec.FakeRunner{}, h}, both()).Notify(ctx, Message{Title: "t", Body: "b"})
		cancel()
		if err != nil || sent.Sender != tc.want || !errors.Is(sent.Fallback, context.DeadlineExceeded) {
			t.Errorf("hung %v: Notify = %+v, %v; want %s with the deadline as Fallback", tc.hang, sent, err, tc.want)
		}
		for n, live := range h.live {
			if !live {
				t.Errorf("hung %v: %s started with no time left", tc.hang, n)
			}
		}
	}
}

func TestNotify_HerdrAppOffDarwinSpawnsNothing(t *testing.T) {
	fake := newApp(`{"ok":true}`, nil, nil)
	c := New(fake, WithGOOS("linux"), WithLookPath(look(both())))
	sent, err := c.Notify(context.Background(), Message{Title: "t", Body: "b"})
	if rerr := c.Remove(context.Background(), "g"); err != nil || rerr != nil || sent != (Sent{}) || len(fake.Calls) != 0 {
		t.Errorf("Notify = %+v, %v, Remove = %v, calls %q; want nothing done", sent, err, rerr, names(fake))
	}
}

// A real child process, standing in for herdr-app's own CLI: the reply is on
// stdout, exit 1 carries an "error", exit 2 a stderr line.
func TestNotify_HerdrAppRealChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	const secret = "the-item-text"
	for _, tc := range []struct {
		name, do, want string
	}{
		{"posted", `echo '{"ok": true}'`, ""},
		{"permission off", `printf '{\n  "error": "notifications_denied"\n}\n'; exit 1`, "herdr-app said: notifications_denied"},
		{"no window", `echo "herdr-app: no Herdr window" >&2; exit 2`, "no Herdr window"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := filepath.Join(t.TempDir(), "herdr-app")
			script := "#!/bin/sh\nif [ \"$1\" = commands ]; then echo '" + newAppCommands + "'; exit 0; fi\n" + tc.do + "\n"
			if err := os.WriteFile(app, []byte(script), 0o700); err != nil { //nolint:gosec // G306: an executable stub in the test's temp dir
				t.Fatal(err)
			}
			err := New(exec.OSRunner{}, WithGOOS("darwin")).appNotify(t.Context(), app, "title", secret, Message{})
			if tc.want == "" {
				if err != nil {
					t.Fatalf("appNotify: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q in it", err, tc.want)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error %q carries the item's text", err)
			}
		})
	}
}

// The whole Fallback, through real children, fits the 400 runes a desk
// warning shows, names every cause, and carries no item text.
func TestNotify_FallbackNamesEveryCauseInOneShortLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	dir := t.TempDir()
	stub := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil { //nolint:gosec // G306: an executable stub in the test's temp dir
			t.Fatal(err)
		}
		return p
	}
	found := map[string]string{
		herdrAppBinary:         stub(herdrAppBinary, "[ \"$1\" = commands ] && echo '"+newAppCommands+"' && exit 0\necho 'herdr-app: no Herdr window' >&2; exit 2"),
		SenderTerminalNotifier: stub(SenderTerminalNotifier, "exit 3"),
	}
	stub(SenderOsascript, "exit 0")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	sent, err := appClient(exec.OSRunner{}, found).Notify(t.Context(), Message{Title: "1 waiting", Body: strings.Repeat("item text ", 20), Group: "g", Terminal: "t1"})
	if err != nil || sent.Sender != SenderOsascript || sent.Fallback == nil {
		t.Fatalf("Notify = %+v, %v; want osascript with a Fallback", sent, err)
	}
	got := strings.ReplaceAll(sent.Fallback.Error(), dir, "/opt/homebrew/bin")
	if !strings.Contains(got, "no Herdr window") || !strings.Contains(got, "exit status 3") || strings.Contains(got, "item text") || len(got) > 400 {
		t.Errorf("Fallback (%d bytes) = %q; want both causes, no item text, at most 400 bytes", len(got), got)
	}
}

// A real child killed at its deadline reads as a deadline, which is how a
// caller knows a sender hung.
func TestRemove_HungChildIsADeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	app := filepath.Join(t.TempDir(), herdrAppBinary)
	if err := os.WriteFile(app, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil { //nolint:gosec // G306: an executable stub in the test's temp dir
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err := appClient(exec.OSRunner{}, map[string]string{herdrAppBinary: app}).Remove(ctx, "g")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Remove = %v, want a deadline", err)
	}
}

func TestRemove_AsksBothSenders(t *testing.T) {
	down := errors.New("down")
	for _, tc := range []struct {
		name          string
		appErr, tnErr error
	}{
		{"both work", nil, nil}, {"herdr-app is closed", down, nil}, {"terminal-notifier fails", nil, down},
	} {
		fake := newApp(`{"ok":true}`, tc.appErr, func(string) error { return tc.tnErr })
		err := appClient(fake, both()).Remove(context.Background(), "forgectl-desk-x")
		if (err != nil) != (tc.appErr != nil || tc.tnErr != nil) {
			t.Errorf("%s: Remove = %v", tc.name, err)
		}
		if got := names(fake); got != "herdr-app herdr-app terminal-notifier" {
			t.Fatalf("%s: called %q, want both senders asked", tc.name, got)
		}
		if got := strings.Join(fake.Calls[1].Args, " "); got != `do app.withdraw_notification {"tag":"forgectl-desk-x"}` {
			t.Errorf("%s: herdr-app args = %s", tc.name, got)
		}
	}
	// Without terminal-notifier, only herdr-app.
	fake := newApp(`{"ok":true}`, nil, nil)
	if err := appClient(fake, map[string]string{herdrAppBinary: appPath}).Remove(context.Background(), "g"); err != nil || names(fake) != "herdr-app herdr-app" {
		t.Errorf("Remove = %v after %q; want herdr-app alone", err, names(fake))
	}
}

// One hung sender is asked once, and the other for every banner. A sender
// that only fails is asked every time.
func TestRemove_StopsAskingOnlyTheHungSender(t *testing.T) {
	hung, down := context.DeadlineExceeded, errors.New("down")
	for _, tc := range []struct {
		name          string
		appErr, tnErr error
		want          string
	}{
		{"herdr-app hangs", hung, nil, "herdr-app herdr-app terminal-notifier terminal-notifier terminal-notifier"},
		{"terminal-notifier hangs", nil, hung, "herdr-app herdr-app terminal-notifier herdr-app herdr-app herdr-app herdr-app"},
		{"herdr-app fails", down, nil, strings.TrimSpace(strings.Repeat("herdr-app herdr-app terminal-notifier ", 3))},
		{"terminal-notifier fails", nil, down, strings.TrimSpace(strings.Repeat("herdr-app herdr-app terminal-notifier ", 3))},
	} {
		fake := newApp(`{"ok":true}`, tc.appErr, func(string) error { return tc.tnErr })
		c := appClient(fake, both())
		for range 3 {
			_ = c.Remove(context.Background(), "g")
		}
		if got := names(fake); got != tc.want {
			t.Errorf("%s: called %q, want %q", tc.name, got, tc.want)
		}
	}
}

// herdr-app using up the caller's time does not count against
// terminal-notifier, which was never asked.
func TestRemove_SpentDeadlineDoesNotBlameTheNextSender(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	fake := newApp(`{"ok":true}`, nil, nil)
	answer := fake.RunFunc
	fake.RunFunc = func(name string, args []string) (string, error) {
		if name == appPath {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return answer(name, args)
	}
	c := appClient(fake, both())
	_ = c.Remove(ctx, "g")
	if err := c.Remove(t.Context(), "g"); err != nil || names(fake) != "herdr-app terminal-notifier" {
		t.Errorf("second Remove = %v after %q; want terminal-notifier asked then", err, names(fake))
	}
}

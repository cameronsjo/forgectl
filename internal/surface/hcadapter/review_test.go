//go:build unix

package hcadapter

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// TestCoreAnswers_OnlyForTheSelectedListeningCore: `pr list` runs hc only after
// this says yes, because any hc command starts a core when none runs.
func TestCoreAnswers_OnlyForTheSelectedListeningCore(t *testing.T) {
	dir, err := os.MkdirTemp("", "ca")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listen := func(name string) (string, *net.UnixListener) {
		t.Helper()
		path := filepath.Join(dir, name)
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return path, l
	}
	work, _ := listen("work.sock")
	stale, l := listen("stale.sock")
	l.SetUnlinkOnClose(false)
	_ = l.Close() // the socket stays, with nobody listening

	for name, tc := range map[string]struct {
		env  map[string]string
		want bool
	}{
		"nothing set":                          {nil, false},
		"named socket":                         {map[string]string{"HC_SOCKET": work}, true},
		"a crashed core's socket":              {map[string]string{"HC_SOCKET": stale}, false},
		"this terminal's core is the selected": {map[string]string{"HC_SESSION": "work", "HC_TERMINAL_SOCKET": work}, true},
		"this terminal's core is another":      {map[string]string{"HC_SESSION": "other", "HC_TERMINAL_SOCKET": work}, false},
		"an unusable session name":             {map[string]string{"HC_SESSION": "a b", "HC_TERMINAL_SOCKET": work}, false},
	} {
		if got := CoreAnswers(context.Background(), func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("%s: CoreAnswers = %v, want %v", name, got, tc.want)
		}
	}
}

// TestCoreFound_InTheLayoutHcUses: hc keeps each session's socket in a directory
// of its own. From a shell that is not an hc terminal there is no
// HC_TERMINAL_SOCKET, so these paths are the only way to the core.
func TestCoreFound_InTheLayoutHcUses(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "hc") // short: a socket path has about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	state := filepath.Join(home, ".local", "state")
	for _, session := range []string{"default", "work"} {
		path := filepath.Join(state, "herdr-core", session, session+".sock")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want bool
	}{
		"under HOME":                    {map[string]string{"HOME": home}, true},
		"under XDG_STATE_HOME":          {map[string]string{"XDG_STATE_HOME": state}, true},
		"a named session":               {map[string]string{"HOME": home, "HC_SESSION": "work"}, true},
		"a session with no core":        {map[string]string{"HOME": home, "HC_SESSION": "other"}, false},
		"another state dir, no core in": {map[string]string{"XDG_STATE_HOME": home}, false},
	} {
		getenv := func(k string) string { return tc.env[k] }
		if got := CoreAnswers(context.Background(), getenv); got != tc.want {
			t.Errorf("%s: CoreAnswers = %v, want %v", name, got, tc.want)
		}
	}
}

func TestLabelReview_RefusesAKeyThatIsNotADigest(t *testing.T) {
	a := &Adapter{}
	for _, key := range []string{"", "short", "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", "abcdefghijklmnopqrstuvwxyz23456=", "abcdefghijklmnopqrstuvwxyz2345670"} {
		if err := a.LabelReview(key, false); err == nil || a.labels != nil {
			t.Errorf("LabelReview(%q) = %v, labels %v; want a refusal", key, err, a.labels)
		}
	}
}

func TestReviews_FetchesTerminalsConcurrentlyInListingOrder(t *testing.T) {
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		t.Fatal(err)
	}
	owner := tag.OwnershipName()
	const digest = "abcdefghijklmnopqrstuvwxyz234567"
	replies := map[string]string{
		"t1": `{"address":"t1","created_ms":1700000000001,"state":"live","labels":{"forgectl.surface":"` + owner + `","forgectl.review":"` + digest + `"}}`,
		"t3": `{"address":"t3","created_ms":1700000000003,"state":"finished","labels":{"forgectl.surface":"` + owner + `","forgectl.review":"` + digest + `"}}`,
		"t5": `{"address":"t5","created_ms":1700000000005,"state":"live","labels":{"forgectl.surface":"` + owner + `","forgectl.review":"` + digest + `"}}`,
	}
	allKnown := map[string]string{
		"t1": "", "t2": "", "t3": "", "t4": "", "t5": "", "m5/t9": "",
	}

	var active, maxActive, remoteGets atomic.Int32
	runner := &exec.FakeSensitiveRunner{RunFunc: func(cmd exec.SensitiveCommand) (exec.SensitiveResult, error) {
		switch verbOf(cmd) {
		case "server":
			return ok(`{"core":{"id":"core-1","name":"m"}}`), nil
		case "ls":
			return ok(`{"hidden_finished":0,"terminals":[{"address":"t1"},{"address":"t2"},{"address":"m5/t9"},{"address":"t3"},{"address":"t4"},{"address":"t5"}]}`), nil
		case "get":
			addr := lastAddress(cmd, allKnown)
			if addr == "m5/t9" {
				remoteGets.Add(1)
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			if addr == "t1" {
				time.Sleep(30 * time.Millisecond)
			} else {
				time.Sleep(10 * time.Millisecond)
			}
			active.Add(-1)
			if addr == "t2" {
				return fail(cmd.Kind, `{"error":{"kind":"not_found","message":"gone"}}`, 3)
			}
			if addr == "t4" {
				return fail(cmd.Kind, `{"error":{"kind":"internal","message":"wedged"}}`, 1)
			}
			return ok(replies[addr]), nil
		}
		return fail(cmd.Kind, `{}`, 1)
	}}

	a, err := New(runner, "/usr/local/bin/hc", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := a.Reviews(context.Background())
	if err != nil {
		t.Fatalf("Reviews: %v", err)
	}
	var addrs []string
	for _, r := range got {
		addrs = append(addrs, r.Address)
	}
	if want := []string{"t1", "t3", "t4", "t5"}; !slices.Equal(addrs, want) {
		t.Fatalf("Reviews addresses = %v, want %v", addrs, want)
	}
	if !got[1].Finished || !got[2].Unreadable || got[0].Unreadable || got[3].Unreadable {
		t.Fatalf("Reviews records = %+v", got)
	}
	if remoteGets.Load() != 0 {
		t.Fatalf("remote address m5/t9 reached hc get %d time(s)", remoteGets.Load())
	}
	if peak := maxActive.Load(); peak < 2 {
		t.Fatalf("peak concurrent hc get = %d, want >= 2", peak)
	}
}

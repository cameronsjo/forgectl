//go:build unix

package hcadapter

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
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

func TestLabelReview_RefusesAKeyThatIsNotADigest(t *testing.T) {
	a := &Adapter{}
	for _, key := range []string{"", "short", "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", "abcdefghijklmnopqrstuvwxyz23456=", "abcdefghijklmnopqrstuvwxyz2345670"} {
		if err := a.LabelReview(key, false); err == nil || a.labels != nil {
			t.Errorf("LabelReview(%q) = %v, labels %v; want a refusal", key, err, a.labels)
		}
	}
}

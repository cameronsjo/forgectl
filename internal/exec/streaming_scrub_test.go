//go:build unix

package exec

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRunStreamingScrubbed_DropsTheLauncherHandles: the long-lived hc
// subscription gets the same environment as a sensitive hc call: the
// launcher's handles gone, the core selection and the rest byte-exact.
func TestRunStreamingScrubbed_DropsTheLauncherHandles(t *testing.T) {
	gone := []string{"CLAUDE_CODE_MESSAGING_TOKEN", "HC_TERMINAL_ID", "HC_SCOPE", "HC_TERMINAL_SOCKET", "HERDR_ACTIVE_PANE_ID", "FORGECTL_WORKER", "CLAUDE_PID", "CLAUDE_FOO"}
	for _, k := range gone {
		t.Setenv(k, "launcher-"+k)
	}
	t.Setenv("HC_SESSION", "work")
	t.Setenv("FORGECTL_UNRELATED", "keep")
	t.Setenv("CLAUDE_CONFIG_DIR", "/x/claude")
	var out bytes.Buffer
	if err := (OSRunner{}).RunStreamingScrubbed(context.Background(), &out, io.Discard, "/usr/bin/env"); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, k := range gone {
		if strings.Contains(got, k+"=") {
			t.Errorf("%s reached the streamed child", k)
		}
	}
	for _, kv := range []string{"HC_SESSION=work", "FORGECTL_UNRELATED=keep", "CLAUDE_CONFIG_DIR=/x/claude"} {
		if !strings.Contains(got, kv+"\n") {
			t.Errorf("%s did not reach the streamed child", kv)
		}
	}
}

// TestRunInteractiveScrubbed_DropsTheLauncherHandles: an hc attach must reach
// the core that HC_SESSION selects, as every other hc call does, and not the one
// the launcher's own terminal runs in.
func TestRunInteractiveScrubbed_DropsTheLauncherHandles(t *testing.T) {
	gone := []string{"HC_TERMINAL_SOCKET", "HC_TERMINAL_ID", "OSC7577_TOKEN", "REX_SERVER"}
	for _, k := range gone {
		t.Setenv(k, "launcher-"+k)
	}
	t.Setenv("HC_SESSION", "work")
	path := filepath.Join(t.TempDir(), "env")
	if err := (OSRunner{}).RunInteractiveScrubbed(context.Background(), "/bin/sh", "-c", `env > "$0"`, path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path) //nolint:gosec // G304: test-owned temp file
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range gone {
		if strings.Contains(string(got), k+"=") {
			t.Errorf("%s reached the attached child", k)
		}
	}
	if !strings.Contains(string(got), "HC_SESSION=work\n") {
		t.Error("HC_SESSION did not reach the attached child")
	}
}

// TestWithoutLauncherSessionHandles_NeverNil: an empty result must stay an
// empty slice, because a nil cmd.Env inherits this process's environment.
func TestWithoutLauncherSessionHandles_NeverNil(t *testing.T) {
	if got := withoutLauncherSessionHandles([]string{"HC_SCOPE=x"}); got == nil || len(got) != 0 {
		t.Fatalf("got %#v, want an empty non-nil slice", got)
	}
}

// TestWithoutLauncherSessionHandles_DropsRex: the streamed child is an hc
// subscription, so every REX_ variable goes with the handles (forgectl#1459).
func TestWithoutLauncherSessionHandles_DropsRex(t *testing.T) {
	got := withoutLauncherSessionHandles([]string{"REX_SERVER=/s", "REX_BLOCK=b", "PATH=/bin"})
	if want := []string{"PATH=/bin"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

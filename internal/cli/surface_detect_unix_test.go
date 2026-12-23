//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
)

// TestSurfaceDetectCommand runs the real command against a stand-in hc and a
// real socket: hc never runs while nothing listens, and once a core does, a
// terminal whose program is this test's parent is the caller's and one whose
// program is not is refused.
func TestSurfaceDetectCommand(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sd") // short: a socket path has about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, k := range []string{"HC_SESSION", "HC_SOCKET", "HC_TERMINAL_SOCKET", "XDG_RUNTIME_DIR", "FORGECTL_DRAIN_WORKER"} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("HC_TERMINAL_ID", "t7")
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	writeHc := func(pid int) {
		script := `#!/bin/sh
echo "$*" >>'` + log + `'
case "$*" in
"server status --json") echo '{"core":{"id":"core1"},"version":"0.1.23"}' ;;
"get --json -- t7") echo '{"address":"t7","created_ms":1,"state":"live","pid":` + strconv.Itoa(pid) + `,"labels":{"herdr.space":"sp1"}}' ;;
*) exit 9 ;;
esac
`
		if err := os.WriteFile(filepath.Join(bin, "hc"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: the stand-in must be executable
			t.Fatal(err)
		}
	}
	detect := func() detectedSurface {
		t.Helper()
		var out bytes.Buffer
		cmd := newSurfaceDetectCmd(module.Deps{Runner: exec.OSRunner{}})
		cmd.SetArgs([]string{"--json"})
		cmd.SetOut(&out)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		var r detectResult
		if err := json.Unmarshal(out.Bytes(), &r); err != nil || len(r.Surfaces) != 1 {
			t.Fatalf("detect printed %s (%v)", out.String(), err)
		}
		return r.Surfaces[0]
	}

	writeHc(os.Getppid())
	if got := detect(); got.Server != "not-running" || !got.CLIFound || got.CallerInside || !got.LaunchAccepts {
		t.Fatalf("no core: %+v", got)
	}
	if ran, err := os.ReadFile(log); err == nil { //nolint:gosec // G304: a file in the test's own temp directory
		t.Fatalf("detect ran hc with no core listening, which starts one: %s", ran)
	}

	sock := filepath.Join(dir, "herdr-core", "default", "default.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if got := detect(); got.Server != "running" || got.Version != "0.1.23" || got.Worker != "supported" || !got.CallerInside || got.Terminal != "t7" || got.Space != "sp1" {
		t.Fatalf("inside: %+v", got)
	}
	writeHc(os.Getpid()) // this process is not its own ancestor
	if got := detect(); got.CallerInside || got.Terminal != "" || !strings.Contains(got.CallerReason, "not an ancestor") {
		t.Fatalf("inherited id: %+v", got)
	}
}

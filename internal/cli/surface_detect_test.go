package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// fakeDetectHc counts its calls: each one would start a core if none ran.
type fakeDetectHc struct {
	version    string
	versionErr error
	pid        int
	space      string
	pidErr     error
	calls      int
}

func (f *fakeDetectHc) CoreVersion(context.Context) (string, error) {
	f.calls++
	return f.version, f.versionErr
}

func (f *fakeDetectHc) LiveTerminalAt(context.Context, string) (hcadapter.LiveTerminal, error) {
	f.calls++
	return hcadapter.LiveTerminal{PID: f.pid, Space: f.space}, f.pidErr
}

// TestDetectHcSurface pins forgectl#1437: what each finding is, that hc runs
// only when a core already listens, and that an inherited HC_TERMINAL_ID never
// reads as being inside.
func TestDetectHcSurface(t *testing.T) {
	inHc := map[string]string{"HC_TERMINAL_ID": "t7"}
	for name, tc := range map[string]struct {
		env     map[string]string
		state   hcadapter.CoreState
		openErr error
		hc      fakeDetectHc
		want    detectedSurface
		reason  string // substring of caller_reason
		launch  string // substring of launch_reason
		asks    bool   // hc may run
	}{
		"inside a live terminal": {
			env: inHc, state: hcadapter.CoreRunning, hc: fakeDetectHc{version: "0.1.23", pid: 42, space: "sp1"}, asks: true,
			want: detectedSurface{CLIFound: true, Server: "running", Version: "0.1.23", Worker: "supported",
				CallerInside: true, Terminal: "t7", Space: "sp1", LaunchAccepts: true},
		},
		"inherited through a tmux server": {
			env: inHc, state: hcadapter.CoreRunning, hc: fakeDetectHc{version: "0.1.21", pid: 99, space: "sp1"}, asks: true,
			want:   detectedSurface{CLIFound: true, Server: "running", Version: "0.1.21", Worker: "supported", LaunchAccepts: true},
			reason: "not an ancestor",
		},
		"terminal of another core": {
			env: inHc, state: hcadapter.CoreRunning, hc: fakeDetectHc{version: "0.1.21", pidErr: fmt.Errorf("hc get: %w", hcadapter.ErrNoTerminal)}, asks: true,
			want:   detectedSurface{CLIFound: true, Server: "running", Version: "0.1.21", Worker: "supported", LaunchAccepts: true},
			reason: "has no terminal t7",
		},
		"hc cannot say": {
			env: inHc, state: hcadapter.CoreRunning, hc: fakeDetectHc{versionErr: hcadapter.ErrQueryFailed, pidErr: hcadapter.ErrQueryFailed}, asks: true,
			want:   detectedSurface{CLIFound: true, Server: "running", Worker: "unknown", LaunchAccepts: true},
			reason: "did not confirm",
		},
		"outside hc": {
			state: hcadapter.CoreRunning, hc: fakeDetectHc{version: "0.1.9", pid: 42}, asks: true,
			want:   detectedSurface{CLIFound: true, Server: "running", Version: "0.1.9", Worker: "unknown", LaunchAccepts: true},
			reason: "names no hc terminal",
		},
		"no core": {
			env: inHc, state: hcadapter.CoreNotRunning, hc: fakeDetectHc{version: "0.1.23", pid: 42},
			want:   detectedSurface{CLIFound: true, Server: "not-running", Worker: "unknown", LaunchAccepts: true},
			reason: "no core was found",
		},
		"core unknown": {
			env: inHc, state: hcadapter.CoreUnknown, hc: fakeDetectHc{version: "0.1.23", pid: 42},
			want:   detectedSurface{CLIFound: true, Server: "unknown", Worker: "unknown", LaunchAccepts: true},
			reason: "no core was found",
		},
		"no hc": {
			env: inHc, state: hcadapter.CoreRunning, openErr: errHcNotOnPath,
			want:   detectedSurface{Server: "running", Worker: "unknown"},
			reason: "could not be asked", launch: "not found on PATH",
		},
		"unusable session": {
			state: hcadapter.CoreUnknown, openErr: hcadapter.ErrResolveSession,
			want:   detectedSurface{CLIFound: true, Server: "unknown", Worker: "unknown"},
			reason: "names no hc terminal", launch: "cannot resolve the hc session",
		},
		"inside a worker": {
			env: map[string]string{"HC_TERMINAL_ID": "t7", launch.DrainWorkerEnv: "1"}, state: hcadapter.CoreRunning,
			hc: fakeDetectHc{version: "0.1.23", pid: 42, space: "sp1"}, asks: true,
			want: detectedSurface{CLIFound: true, Server: "running", Version: "0.1.23", Worker: "supported",
				CallerInside: true, Terminal: "t7", Space: "sp1"},
			launch: "refuses to run inside a drain worker",
		},
	} {
		t.Run(name, func(t *testing.T) {
			hc := tc.hc
			res := detectSurfaces(t.Context(), detectProbes{
				getenv:    func(k string) string { return tc.env[k] },
				openHc:    func() (detectHc, error) { return &hc, tc.openErr },
				coreState: func(context.Context) hcadapter.CoreState { return tc.state },
				ancestors: func() map[int]bool { return map[int]bool{41: true, 42: true} },
			})
			if len(res.Surfaces) != 1 {
				t.Fatalf("surfaces = %+v, want hc alone", res.Surfaces)
			}
			got := res.Surfaces[0]
			if !strings.Contains(got.CallerReason, tc.reason) || (got.CallerReason == "") != got.CallerInside {
				t.Errorf("caller_reason = %q, want it to hold %q", got.CallerReason, tc.reason)
			}
			if !strings.Contains(got.LaunchReason, tc.launch) || (got.LaunchReason == "") != got.LaunchAccepts {
				t.Errorf("launch_reason = %q, want it to hold %q", got.LaunchReason, tc.launch)
			}
			tc.want.Surface, tc.want.CallerReason, tc.want.LaunchReason = "hc", got.CallerReason, got.LaunchReason
			if got != tc.want {
				t.Errorf("detected %+v\nwant     %+v", got, tc.want)
			}
			if wantLaunch := map[bool]string{true: "hc"}[tc.want.LaunchAccepts]; res.LaunchSurface != wantLaunch {
				t.Errorf("launch_surface = %q, want %q", res.LaunchSurface, wantLaunch)
			}
			if !tc.asks && hc.calls > 0 {
				t.Errorf("hc ran %d times with no core known to run", hc.calls)
			}
		})
	}
}

func TestVersionAtLeast(t *testing.T) {
	for v, want := range map[string]bool{
		"0.1.15": true, "0.1.21": true, "v0.1.15": true, "0.2.0": true, "1.0.0": true, "0.1.15-rc1": true,
		"0.1.14": false, "0.1.9": false, "0.0.99": false, "": false, "0.1": false, "0.1.x": false, "0.1.-1": false,
	} {
		if got := versionAtLeast(v, "0.1.15"); got != want {
			t.Errorf("versionAtLeast(%q) = %v, want %v", v, got, want)
		}
	}
}

// TestReportDetect: --json always carries the fields a caller branches on, and
// the text form escapes what hc printed.
func TestReportDetect(t *testing.T) {
	render := func(r detectResult, asJSON bool) string {
		var out bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		if err := reportDetect(cmd, r, asJSON); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	r := detectResult{Surfaces: []detectedSurface{{Surface: "hc", Server: hcadapter.CoreNotRunning, Worker: "unknown", CallerReason: "why"}}}
	var got struct {
		Surfaces []map[string]any `json:"surfaces"`
		Launch   *string          `json:"launch_surface"`
	}
	if err := json.Unmarshal([]byte(render(r, true)), &got); err != nil || got.Launch == nil || len(got.Surfaces) != 1 {
		t.Fatalf("json = %+v, %v", got, errors.Join(err))
	}
	for _, k := range []string{"surface", "cli_found", "server", "worker", "caller_inside", "launch_accepts"} {
		if _, ok := got.Surfaces[0][k]; !ok {
			t.Errorf("--json leaves out %q", k)
		}
	}
	r.Surfaces[0].Version = "0.1.23\x1b[31m"
	if text := render(r, false); strings.Contains(text, "\x1b") || !strings.Contains(text, "you are inside: no (why)") {
		t.Errorf("text form:\n%s", text)
	}
}

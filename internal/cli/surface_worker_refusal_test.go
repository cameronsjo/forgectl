package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
)

// Inside a launched worker, surface launch, brief, keys, close and forget refuse
// before doing anything: a worker must not start or drive another worker by
// accident (security review of cameronsjo/forgectl#1203;
// cameronsjo/forgectl#1205). Each case fails when its command stops calling
// refuseInDrainWorker.
func TestWorkerStartingCommandsRefuseInADrainWorker(t *testing.T) {
	t.Setenv(launch.DrainWorkerEnv, "1")
	// A scratch state dir: if a refusal were ever missing, the command must
	// not reach the operator's real ledgers.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cmd := &cobra.Command{}
	for name, run := range map[string]func() error{
		"surface launch": func() error {
			return runSurfaceLaunch(cmd, module.Deps{}, surfaceLaunchOptions{Backend: "herdr"})
		},
		// A worker must not type into a sibling worker (cameronsjo/forgectl#1205).
		"surface brief": func() error {
			return runSurfaceBrief(cmd, module.Deps{}, briefOptions{Repo: "/nonexistent", Name: "x", Text: "hi", Readback: time.Second, Start: time.Second})
		},
		"surface keys": func() error {
			return runSurfaceKeys(cmd, module.Deps{}, keysOptions{Repo: "/nonexistent", Name: "x", Key: "esc"})
		},
		// Nor close or forget a sibling (cameronsjo/forgectl#1215).
		"surface close": func() error {
			return runSurfaceClose(cmd, module.Deps{}, closeOptions{Repo: "/nonexistent", Name: "x"})
		},
		"surface forget": func() error {
			return runSurfaceForget(cmd, module.Deps{}, forgetOptions{Repo: "/nonexistent", Name: "x"})
		},
	} {
		err := run()
		if err == nil || ExitCode(err) != exitUsage || !strings.Contains(err.Error(), name+" refuses to run inside a drain worker") {
			t.Errorf("%s: err %v (exit %d), want the drain-worker refusal, exit 2", name, err, ExitCode(err))
		}
	}
}

func TestRefuseInDrainWorkerIgnoresAnUnsetMarker(t *testing.T) {
	if err := refuseInDrainWorker(func(string) string { return "" }, "surface launch"); err != nil {
		t.Fatalf("unset marker refused: %v", err)
	}
}

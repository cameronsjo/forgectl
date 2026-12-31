//go:build unix

package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
)

// TestPiWorkerLaunchesThroughTheRealBuild drives the real build step for a
// pi spec: the invocation is pi's, with the model flag and the brief after
// `--`, and the ledger row records harness pi with no claude session id.
func TestPiWorkerLaunchesThroughTheRealBuild(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // G306: the stub must be executable to resolve as the pi binary
		t.Fatal(err)
	}
	t.Setenv("FORGECTL_PI_BIN", bin)
	led := testWorkerLedger(t)
	var launched []launch.Invocation
	spec := workerSpec{name: "w1", branch: "feat/w1", harness: "pi", model: "qwen-27b"}
	if _, err := attemptWorker(context.Background(), led, "w1", "feat/w1", inProcessStepsFor(t, led, &launched, spec)); err != nil {
		t.Fatalf("attemptWorker: %v", err)
	}
	if len(launched) != 1 {
		t.Fatalf("launched %d", len(launched))
	}
	inv := launched[0]
	// The brief is the last argument: the task, then the provenance note (#1220),
	// which for pi carries the host digest and no session id.
	if inv.Harness != "pi" || inv.Binary.Path != bin || len(inv.Args) != 4 || !slices.Equal(inv.Args[:3], []string{"--model", "qwen-27b", "--"}) ||
		!strings.HasPrefix(inv.Args[3], "<forgectl ") || !strings.Contains(inv.Args[3], "\nFix it.\n") || strings.Contains(inv.Args[3], `--trailer "Session-Id:`) {
		t.Fatalf("invocation harness %q binary %q argv %q; want pi with --model qwen-27b -- <brief>", inv.Harness, inv.Binary.Path, inv.Args)
	}
	if row := onlyRow(t, led); row.Harness != "pi" || row.SessionID != "" || row.Transcript != "" {
		t.Fatalf("ledger row %+v; want harness pi and no claude session", row)
	}
}

// TestSurfaceLaunchHelpPiPosture pins the help wording of the worker posture
// paragraph of `surface launch --help`, which describes applyWorkerFloor
// (whose default branch is tested in internal/launch). A pi worker runs with
// pi's own config (ADR-0010, 2026-10-08 amendment) rather than being refused,
// and a harness with no worker posture mapping is refused (forgectl#1441).
func TestSurfaceLaunchHelpPiPosture(t *testing.T) {
	long := strings.Join(strings.Fields(newSurfaceLaunchCmd(module.Deps{}).Long), " ")
	if strings.Contains(long, "pi and anything looser are refused") {
		t.Errorf("help still says pi workers are refused:\n%s", long)
	}
	for _, want := range []string{"pi worker has no posture flag to cap", "pi's own config", "Any other harness is refused"} {
		if !strings.Contains(long, want) {
			t.Errorf("surface launch help lacks %q", want)
		}
	}
}

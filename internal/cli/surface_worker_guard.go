package cli

import (
	"fmt"

	"github.com/cameronsjo/forgectl/internal/launch"
)

// refuseInDrainWorker refuses verb inside a launched worker. The name and the
// variable say "drain", but this is not a queue feature: every worker launch
// sets FORGECTL_DRAIN_WORKER (launch.DrainWorkerEnv), `surface launch
// --worktree` included, and this check is what stops a worker from launching,
// briefing, closing or forgetting other workers. The commands that queue or
// drain work, or merge a PR, call it too.
//
// It is a courtesy refusal, not a boundary: a worker runs as the operator and
// can unset the variable. It stops accidents.
func refuseInDrainWorker(getenv func(string) string, verb string) error {
	if getenv(launch.DrainWorkerEnv) == "" {
		return nil
	}
	return WithExitCode(fmt.Errorf("%s refuses to run inside a drain worker (%s is set): a worker must not start or drive another worker or merge a PR; run it from your own terminal", verb, launch.DrainWorkerEnv), exitUsage)
}

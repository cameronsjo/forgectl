// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package hcadapter

import (
	"context"
	"errors"
	"fmt"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// ErrBadMark reports a mark forgectl will not pass to hc.
var ErrBadMark = errors.New("hc: invalid mark")

// Mark labels the existing terminal at addr with id's agent.* labels
// (hc label), so a later restore can find which harness session ran there.
// It needs a kind and a session id in the harness's own shape
// (ValidHarnessSession); a worker or role is never set this way. Everything
// is checked before hc runs.
//
// A mark with no State removes agent.state: a session marked now is running,
// so an earlier "ended" (a /clear ends one session and starts the next in the
// same terminal) or "restored" must not hide it from a later restore.
func (a *Adapter) Mark(ctx context.Context, addr string, id AgentIdentity) error {
	if !ValidAddress(addr) {
		return fmt.Errorf("%w: terminal must be a local address such as t7", ErrBadMark)
	}
	if id.Kind == "" || !ValidHarnessSession(id.Session) || id.Worker != "" || id.Role != "" {
		return fmt.Errorf("%w: needs a harness kind and a canonical lowercase UUID session id, and nothing else", ErrBadMark)
	}
	if err := id.Validate(); err != nil {
		return err
	}
	args := []exec.Arg{exec.MustFixed("label"), exec.EndOfOptions(), exec.Opaque(addr)}
	for _, p := range id.pairs() {
		args = append(args, exec.Opaque(p))
	}
	if id.State == "" {
		args = append(args, exec.Opaque(LabelAgentState+"=")) // hc label: "key=" removes it
	}
	res, err := a.run.RunSensitive(ctx, a.command(exec.KindHcLabel, args...))
	if err != nil {
		return a.queryError("label", res, err)
	}
	return nil
}

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// ErrNoArgv reports a harness the table has no resume argv for.
var ErrNoArgv = errors.New("no resume argv")

// HarnessArgv is the fixed resume argv for Codex, Pi and agy: the binary's
// absolute path and the session id, nothing else. Claude Code's argv comes
// from forgectl resume's own builder (launch.ResumeArgs) instead, so it gets
// the launch posture. No permission mode is ever carried.
func HarnessArgv(kind, bin, session string) ([]string, error) {
	if !filepath.IsAbs(bin) {
		return nil, fmt.Errorf("%w: %s is not installed", ErrNoArgv, kind)
	}
	if !hcadapter.ValidHarnessSession(session) {
		return nil, fmt.Errorf("%w: the session id is not a canonical UUID", ErrNoArgv)
	}
	switch kind {
	case "codex":
		return []string{bin, "resume", session}, nil
	case "pi":
		return []string{bin, "--session", session}, nil
	case "agy":
		return []string{bin, "--conversation=" + session}, nil
	}
	return nil, fmt.Errorf("%w: harness %q", ErrNoArgv, kind)
}

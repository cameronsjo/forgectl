// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import (
	"os"
	osexec "os/exec"

	"github.com/cameronsjo/forgectl/internal/clihost"
	"github.com/cameronsjo/forgectl/internal/sessions"
)

const (
	jsonCodeUsage          = "usage_error"
	jsonCodeNotConfigured  = "not_configured"
	jsonCodeUnavailable    = "unavailable"
	jsonCodeFailed         = "failed"
	jsonCodeUnknownCommand = "unknown_command"
)

var (
	withJSONCode = clihost.WithJSONCode
	jsonVerdict  = clihost.JSONVerdict
	jsonOSArgs   = func() []string { return os.Args[1:] }
)

func runFailureCode(err error) string {
	switch {
	case clihost.ChainIs(err, osexec.ErrNotFound):
		return jsonCodeNotConfigured
	case clihost.ChainIs(err, sessions.ErrUnreachable):
		return jsonCodeUnavailable
	}
	if err != nil && ExitCode(err) == exitUsage {
		return jsonCodeUsage
	}
	return jsonCodeFailed
}

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package herdr

import (
	"context"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/herdrapp"
)

// Forwarding aliases for internal/herdrapp so callers can migrate cleanly.
const (
	AppBinary = herdrapp.AppBinary
	HostNone  = herdrapp.HostNone
	HostHerdr = herdrapp.HostHerdr
	HostApp   = herdrapp.HostApp
)

type (
	AppClient = herdrapp.AppClient
	NewTab    = herdrapp.NewTab
	Host      = herdrapp.Host
)

var ErrRemoteSpace = herdrapp.ErrRemoteSpace

func NewApp(r exec.Runner) *AppClient                       { return herdrapp.NewApp(r) }
func CheckTabFolder(folder string) error                    { return herdrapp.CheckTabFolder(folder) }
func CheckOpenTab(ctx context.Context, r exec.Runner) error { return herdrapp.CheckOpenTab(ctx, r) }
func AppCommands(ctx context.Context, r exec.Runner, bin string) ([]string, error) {
	return herdrapp.AppCommands(ctx, r, bin)
}
func DetectHost(lookupEnv func(string) (string, bool)) Host { return herdrapp.DetectHost(lookupEnv) }

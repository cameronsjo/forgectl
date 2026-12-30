//go:build !unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskservecli

import (
	"fmt"
	"runtime"

	"github.com/spf13/cobra"
)

func newServeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "forgectl-desk-serve",
		Short: "A local web page to answer the desk's asks (Unix only)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return WithExitCode(fmt.Errorf("forgectl desk is not supported on this OS (%s); it needs a Unix system", runtime.GOOS), deskExitUsage)
		},
	}
}

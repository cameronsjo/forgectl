// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !unix

package cli

import "github.com/spf13/cobra"

func runDeskImportLinear(*cobra.Command, string, string, deskImportOpts) error {
	return errDeskUnsupported()
}

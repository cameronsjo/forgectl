// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !unix

package cli

import osexec "os/exec"

// startRelayed starts cmd. Nothing gets this far off Unix: slots are refused
// there first.
func startRelayed(cmd *osexec.Cmd) (stop func(), err error) { return func() {}, cmd.Start() }

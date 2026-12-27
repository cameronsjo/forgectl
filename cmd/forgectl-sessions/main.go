// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Command forgectl-sessions is the standalone plugin binary for
// `forgectl sessions` (dispatched via forgectl's Rung B PATH extension lookup).
package main

import (
	"context"
	"os"

	"github.com/cameronsjo/forgectl/internal/sessionscli"
)

func main() {
	if err := sessionscli.Execute(context.Background()); err != nil {
		os.Exit(sessionscli.ExitCode(err))
	}
}

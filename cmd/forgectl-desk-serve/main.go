// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Command forgectl-desk-serve is the standalone companion binary for
// `forgectl desk serve`, keeping markdown/HTML rendering and embedded fonts
// out of the main forgectl binary's startup path.
package main

import (
	"context"
	"os"

	"github.com/cameronsjo/forgectl/internal/deskservecli"
)

func main() {
	if err := deskservecli.Execute(context.Background()); err != nil {
		os.Exit(deskservecli.ExitCode(err))
	}
}

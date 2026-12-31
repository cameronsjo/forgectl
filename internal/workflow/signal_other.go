//go:build !unix

package workflow

import "os"

// guardedSignals is empty off unix: forgectl's supported hosts are macOS and
// Linux, and this keeps `go build ./...` honest elsewhere.
var guardedSignals []os.Signal

func dieBySignal(os.Signal) { os.Exit(1) }

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !unix

package cli

import "io"

// reportUnexpectedSIGTERM does nothing where a process cannot be sent a
// SIGTERM; see sigterm_report_unix_test.go.
func reportUnexpectedSIGTERM(io.Writer) {}

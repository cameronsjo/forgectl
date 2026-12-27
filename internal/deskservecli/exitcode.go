// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskservecli

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	deskExitUsage = 2
	deskQuoteMax  = 120
)

type codedError struct {
	err  error
	code int
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }
func (e *codedError) ExitCode() int { return e.code }

// WithExitCode wraps err so ExitCode(err) reports code instead of 1.
func WithExitCode(err error, code int) error {
	if err == nil {
		return nil
	}
	return &codedError{err: err, code: code}
}

type silentCodedError struct {
	code int
}

func (e *silentCodedError) Error() string { return "" }
func (e *silentCodedError) ExitCode() int { return e.code }

func deskUsage(format string, args ...any) error {
	return WithExitCode(fmt.Errorf(format, args...), deskExitUsage)
}

// ExitCode walks err's chain for a codedError or silentCodedError and returns
// its code, or 1 when err carries none.
func ExitCode(err error) int {
	var coded *codedError
	if chainAs(err, &coded) {
		return coded.ExitCode()
	}
	var silent *silentCodedError
	if chainAs(err, &silent) {
		return silent.ExitCode()
	}
	return 1
}

func chainAs[T any](err error, target *T) (found bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("Error chain walk panicked; treating the target as absent.",
				"error_type", fmt.Sprintf("%T", err), "target_type", fmt.Sprintf("%T", target), "panic_type", fmt.Sprintf("%T", r))
			found = false
		}
	}()
	return errors.As(err, target)
}

func classifyUsageErrors(root *cobra.Command) {
	for _, c := range root.Commands() {
		classifyUsageErrors(c)
	}
	prevFlagErr := root.FlagErrorFunc()
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return asUsageError(prevFlagErr(c, err))
	})
	if prev := root.Args; prev != nil {
		root.Args = func(c *cobra.Command, args []string) error {
			return asUsageError(prev(c, args))
		}
	}
}

func asUsageError(err error) error {
	if err == nil || errors.Is(err, pflag.ErrHelp) {
		return err
	}
	var coded *codedError
	var silent *silentCodedError
	if chainAs(err, &coded) || chainAs(err, &silent) {
		return err
	}
	return WithExitCode(err, deskExitUsage)
}

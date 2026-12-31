// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package clihost provides the shared startup, exit-code, terminal-safety, and
// JSON-error harness for forgectl's standalone companion binaries
// (cmd/forgectl-docs, cmd/forgectl-sessions, cmd/forgectl-desk-serve).
package clihost

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	ExitOK     = 0
	ExitFailed = 1
	ExitUsage  = 2
)

// CodedError wraps an error with an explicit process exit code.
type CodedError struct {
	Err  error
	Code int
}

func (e *CodedError) Error() string { return e.Err.Error() }
func (e *CodedError) Unwrap() error { return e.Err }
func (e *CodedError) ExitCode() int { return e.Code }

// WithExitCode wraps err so ExitCode(err) reports code instead of 1.
func WithExitCode(err error, code int) error {
	if err == nil {
		return nil
	}
	return &CodedError{Err: err, Code: code}
}

// SilentCodedError marks an error whose diagnostic has already been written by
// the caller (for example a --json single-object failure on stderr), so the
// fang error handler renders nothing on top of it while ExitCode still
// resolves its exit status.
type SilentCodedError struct {
	Code int
}

func (e *SilentCodedError) Error() string { return "" }
func (e *SilentCodedError) ExitCode() int { return e.Code }

// NewSilentCodedError constructs a *SilentCodedError for code.
func NewSilentCodedError(code int) error {
	return &SilentCodedError{Code: code}
}

// ExitCode walks err's chain for a CodedError or SilentCodedError and returns
// its code, or ExitFailed (1) when err carries none.
func ExitCode(err error) int {
	var coded *CodedError
	if ChainAs(err, &coded) {
		return coded.ExitCode()
	}
	var silent *SilentCodedError
	if ChainAs(err, &silent) {
		return silent.ExitCode()
	}
	return ExitFailed
}

// ChainAs runs errors.As while recovering if an unwrapped error's Error or As
// method panics.
func ChainAs[T any](err error, target *T) (found bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("Error chain walk panicked; treating the target as absent.",
				"error_type", fmt.Sprintf("%T", err), "target_type", fmt.Sprintf("%T", target), "panic_type", fmt.Sprintf("%T", r))
			found = false
		}
	}()
	return errors.As(err, target)
}

// ChainIs runs errors.Is while recovering if an unwrapped error's Is method
// panics.
func ChainIs(err, target error) (found bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("Error chain walk panicked; treating the target as absent.",
				"error_type", fmt.Sprintf("%T", err), "target_type", fmt.Sprintf("%T", target), "panic_type", fmt.Sprintf("%T", r))
			found = false
		}
	}()
	return errors.Is(err, target)
}

// ClassifyUsageErrors recursively tags flag and positional-argument validation
// failures across root's command tree with ExitUsage (2).
func ClassifyUsageErrors(root *cobra.Command) {
	for _, c := range root.Commands() {
		ClassifyUsageErrors(c)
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
	var coded *CodedError
	var silent *SilentCodedError
	if ChainAs(err, &coded) || ChainAs(err, &silent) {
		return err
	}
	return WithExitCode(err, ExitUsage)
}

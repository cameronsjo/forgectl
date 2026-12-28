// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	osexec "os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/cameronsjo/forgectl/internal/sessions"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

const (
	jsonCodeUsage          = "usage_error"
	jsonCodeNotConfigured  = "not_configured"
	jsonCodeUnavailable    = "unavailable"
	jsonCodeFailed         = "failed"
	jsonCodeUnknownCommand = "unknown_command"
)

type jsonFailureObject struct {
	Error string `json:"error"`
	Code  string `json:"code"`
	Path  string `json:"path"`
}

type jsonCodedError struct {
	err  error
	code string
}

func (e *jsonCodedError) Error() string { return e.err.Error() }
func (e *jsonCodedError) Unwrap() error { return e.err }

func withJSONCode(err error, code string) error {
	if err == nil {
		return nil
	}
	return &jsonCodedError{err: err, code: code}
}

const jsonErrTextUnavailable = "error text unavailable: its Error method panicked"

func jsonErrorText(err error) (text string) {
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("Error method panicked; its text is withheld.",
				"error_type", fmt.Sprintf("%T", err), "panic_type", fmt.Sprintf("%T", r))
			text = jsonErrTextUnavailable
		}
	}()
	return err.Error()
}

func jsonFailure(cmd *cobra.Command, err error, asJSON bool, code string) error {
	if err == nil || !asJSON {
		return err
	}
	var silent *silentCodedError
	if chainAs(err, &silent) {
		return silent
	}
	var jsonCoded *jsonCodedError
	if chainAs(err, &jsonCoded) {
		code = jsonCoded.code
	}
	enc := termsafe.JSONEncoder(cmd.ErrOrStderr())
	if encErr := enc.Encode(jsonFailureObject{Error: jsonErrorText(err), Code: code, Path: ""}); encErr != nil {
		return err
	}
	return newSilentCodedError(ExitCode(err))
}

func runFailureCode(err error) string {
	switch {
	case chainIs(err, osexec.ErrNotFound):
		return jsonCodeNotConfigured
	case chainIs(err, sessions.ErrUnreachable):
		return jsonCodeUnavailable
	}
	if err != nil && ExitCode(err) == exitUsage {
		return jsonCodeUsage
	}
	return jsonCodeFailed
}

func jsonVerdict(err error, asJSON bool) error {
	if err == nil || !asJSON {
		return err
	}
	return newSilentCodedError(ExitCode(err))
}

func jsonFlagParsed(cmd *cobra.Command) bool {
	if cmd.Flags().Lookup("json") == nil {
		return false
	}
	v, err := cmd.Flags().GetBool("json")
	return err == nil && v
}

var jsonOSArgs = func() []string { return os.Args[1:] }

func argvWantsJSON(cmd *cobra.Command) bool {
	return argvWantsJSONIn(cmd, jsonOSArgs())
}

func argvWantsJSONIn(cmd *cobra.Command, args []string) bool {
	if cmd.Flags().Lookup("json") == nil {
		return false
	}
	seen, want := false, false
scan:
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			break scan
		case a == "--json":
			seen, want = true, true
		case strings.HasPrefix(a, "--json="):
			if v, err := strconv.ParseBool(strings.TrimPrefix(a, "--json=")); err == nil {
				seen, want = true, v
			}
		case takesSeparateValue(cmd, a):
			i++
		}
	}
	if seen {
		return want
	}
	return jsonFlagParsed(cmd)
}

func takesSeparateValue(cmd *cobra.Command, a string) bool {
	switch {
	case strings.HasPrefix(a, "--"):
		if len(a) == 2 || strings.Contains(a, "=") {
			return false
		}
		f := lookupFlag(cmd, a[2:])
		return f != nil && f.NoOptDefVal == ""
	case len(a) > 1 && a[0] == '-':
		return shorthandGroupTakesNext(cmd, a[1:])
	}
	return false
}

func shorthandGroupTakesNext(cmd *cobra.Command, group string) bool {
	for i := 0; i < len(group); i++ {
		f := lookupShorthand(cmd, group[i:i+1])
		switch {
		case f == nil:
			return false
		case f.NoOptDefVal != "":
			continue
		default:
			return i == len(group)-1
		}
	}
	return false
}

func lookupFlag(cmd *cobra.Command, name string) *pflag.Flag {
	if f := cmd.Flags().Lookup(name); f != nil {
		return f
	}
	return cmd.InheritedFlags().Lookup(name)
}

func lookupShorthand(cmd *cobra.Command, ch string) *pflag.Flag {
	if f := cmd.Flags().ShorthandLookup(ch); f != nil {
		return f
	}
	return cmd.InheritedFlags().ShorthandLookup(ch)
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
	return WithExitCode(err, exitUsage)
}

func installJSONErrorContract(root *cobra.Command) {
	for _, c := range root.Commands() {
		installJSONErrorContract(c)
	}
	f := root.Flags().Lookup("json")
	if f == nil || f.Value.Type() != "bool" {
		return
	}
	cmd := root

	prevFlagErr := cmd.FlagErrorFunc()
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return jsonFailure(c, prevFlagErr(c, err), argvWantsJSON(c), jsonCodeUsage)
	})

	if prevArgs := cmd.Args; prevArgs != nil {
		cmd.Args = func(c *cobra.Command, args []string) error {
			return jsonFailure(c, prevArgs(c, args), jsonFlagParsed(c), jsonCodeUsage)
		}
	}

	if prevRunE := cmd.RunE; prevRunE != nil {
		cmd.RunE = func(c *cobra.Command, args []string) error {
			err := prevRunE(c, args)
			return jsonFailure(c, err, jsonFlagParsed(c), runFailureCode(err))
		}
	}
}

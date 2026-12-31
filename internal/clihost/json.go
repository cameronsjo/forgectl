// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package clihost

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

const jsonErrTextUnavailable = "error text unavailable: its Error method panicked"

// JSONFailureObject is the standard single-object stderr payload emitted by
// companion --json verbs that share the core JSON error contract.
type JSONFailureObject struct {
	Error string `json:"error"`
	Code  string `json:"code"`
	Path  string `json:"path"`
}

// JSONCodedError attaches a symbolic JSON error code to an error chain.
type JSONCodedError struct {
	Err  error
	Code string
}

func (e *JSONCodedError) Error() string { return e.Err.Error() }
func (e *JSONCodedError) Unwrap() error { return e.Err }

// WithJSONCode wraps err with a symbolic JSON error code.
func WithJSONCode(err error, code string) error {
	if err == nil {
		return nil
	}
	return &JSONCodedError{Err: err, Code: code}
}

// JSONErrorText extracts err.Error() while recovering if Error() panics.
func JSONErrorText(err error) (text string) {
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("Error method panicked; its text is withheld.",
				"error_type", fmt.Sprintf("%T", err), "panic_type", fmt.Sprintf("%T", r))
			text = jsonErrTextUnavailable
		}
	}()
	return err.Error()
}

// JSONFailure writes one JSONFailureObject to cmd's stderr when asJSON is true
// and returns a SilentCodedError preserving ExitCode(err).
func JSONFailure(cmd *cobra.Command, err error, asJSON bool, code string) error {
	if err == nil || !asJSON {
		return err
	}
	var silent *SilentCodedError
	if ChainAs(err, &silent) {
		return silent
	}
	var jsonCoded *JSONCodedError
	if ChainAs(err, &jsonCoded) {
		code = jsonCoded.Code
	}
	enc := termsafe.JSONEncoder(cmd.ErrOrStderr())
	if encErr := enc.Encode(JSONFailureObject{Error: JSONErrorText(err), Code: code, Path: ""}); encErr != nil {
		return err
	}
	return NewSilentCodedError(ExitCode(err))
}

// JSONVerdict silences fang's human error frame when a --json verb has already
// emitted its structured JSON payload on stdout.
func JSONVerdict(err error, asJSON bool) error {
	if err == nil || !asJSON {
		return err
	}
	return NewSilentCodedError(ExitCode(err))
}

// JSONFlagParsed reports whether cmd declares a boolean --json flag that
// parsed as true.
func JSONFlagParsed(cmd *cobra.Command) bool {
	if cmd.Flags().Lookup("json") == nil {
		return false
	}
	v, err := cmd.Flags().GetBool("json")
	return err == nil && v
}

// ArgvWantsJSON reports whether argsFn() (or cmd's parsed flags) asks for
// --json output on cmd.
func ArgvWantsJSON(cmd *cobra.Command, argsFn func() []string) bool {
	return ArgvWantsJSONIn(cmd, argsFn())
}

// ArgvWantsJSONIn scans raw argv tokens up to "--" (skipping separate flag
// values) to detect --json even when flag parsing failed before reaching it.
func ArgvWantsJSONIn(cmd *cobra.Command, args []string) bool {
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
	return JSONFlagParsed(cmd)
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

// InstallJSONErrorContract wraps FlagErrorFunc, Args, and RunE on every
// command in root's tree that declares a boolean --json flag so failures write
// one JSONFailureObject to stderr instead of fang's human error frame.
func InstallJSONErrorContract(root *cobra.Command, argsFn func() []string, usageCode string, runCode func(error) string) {
	for _, c := range root.Commands() {
		InstallJSONErrorContract(c, argsFn, usageCode, runCode)
	}
	f := root.Flags().Lookup("json")
	if f == nil || f.Value.Type() != "bool" {
		return
	}
	cmd := root

	prevFlagErr := cmd.FlagErrorFunc()
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return JSONFailure(c, prevFlagErr(c, err), ArgvWantsJSON(c, argsFn), usageCode)
	})

	if prevArgs := cmd.Args; prevArgs != nil {
		cmd.Args = func(c *cobra.Command, args []string) error {
			return JSONFailure(c, prevArgs(c, args), JSONFlagParsed(c), usageCode)
		}
	}

	if prevRunE := cmd.RunE; prevRunE != nil {
		cmd.RunE = func(c *cobra.Command, args []string) error {
			err := prevRunE(c, args)
			return JSONFailure(c, err, JSONFlagParsed(c), runCode(err))
		}
	}
}

// UsageArgError rewrites Cobra's generic positional-argument count errors to
// name the missing or unexpected argument and include cmd.UseLine().
func UsageArgError(cmd *cobra.Command, args []string, err error) error {
	if err == nil || !isCountError(err) {
		return err
	}
	path := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
	required, optional := usageShape(cmd.Use)
	usage := "usage: " + cmd.UseLine()
	most := len(required) + len(optional)
	switch {
	case len(args) < len(required):
		return fmt.Errorf("%s: missing %s; %s", path, strings.Join(required[len(args):], " "), usage)
	case most == 0 && len(args) > 0:
		return fmt.Errorf("%s: takes no arguments, got %s; %s", path, termsafe.QuoteArgMax(args[0], termsafe.ArgEchoMaxRunes), usage)
	case len(args) > most && !usageVariadic(cmd.Use) && len(optional) > 0:
		return fmt.Errorf("%s: takes at most %s, got %d; %s", path, plural(most, "argument", "arguments"), len(args), usage)
	case len(args) > most && !usageVariadic(cmd.Use):
		return fmt.Errorf("%s: unexpected argument %s after %s; %s", path, termsafe.QuoteArgMax(args[most], termsafe.ArgEchoMaxRunes), strings.Join(required, " "), usage)
	}
	return fmt.Errorf("%s: wrong number of arguments (%d); %s", path, len(args), usage)
}

func isCountError(err error) bool {
	var coded *CodedError
	var silent *SilentCodedError
	if ChainAs(err, &coded) || ChainAs(err, &silent) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "arg(s)") || strings.HasPrefix(msg, "unknown command ")
}

func usageShape(use string) (required, optional []string) {
	fields := strings.Fields(use)
	if len(fields) == 0 {
		return nil, nil
	}
	prev := ""
	depth := 0
	for _, f := range fields[1:] {
		if f == "|" {
			break
		}
		opens := strings.Count(f, "[")
		switch {
		case depth == 0 && strings.HasPrefix(prev, "-"):
		case depth == 0 && opens == 0 && isPlaceholder(f):
			required = append(required, f)
		case depth == 0 && opens > 0 && strings.HasPrefix(f, "[") && !strings.HasPrefix(f, "[-"):
			optional = append(optional, f)
		}
		depth += opens - strings.Count(f, "]")
		prev = f
	}
	return required, optional
}

func usageVariadic(use string) bool { return strings.Contains(use, "...") }

func isPlaceholder(tok string) bool {
	if strings.HasPrefix(tok, "<") {
		return true
	}
	if len(tok) < 2 {
		return false
	}
	for _, r := range tok {
		if (r < 'A' || r > 'Z') && r != '_' {
			return false
		}
	}
	return true
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return strconv.Itoa(n) + " " + singular
	}
	return strconv.Itoa(n) + " " + pluralForm
}

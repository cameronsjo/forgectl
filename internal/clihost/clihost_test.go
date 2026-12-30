// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package clihost

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
)

func TestExitCode_AndPanicSafeChain(t *testing.T) {
	if got := ExitCode(nil); got != ExitFailed {
		t.Errorf("ExitCode(nil) = %d, want %d", got, ExitFailed)
	}
	if got := ExitCode(WithExitCode(errors.New("bad"), ExitUsage)); got != ExitUsage {
		t.Errorf("ExitCode(WithExitCode) = %d, want %d", got, ExitUsage)
	}
	if got := ExitCode(NewSilentCodedError(4)); got != 4 {
		t.Errorf("ExitCode(SilentCodedError) = %d, want 4", got)
	}
}

func TestEnvConfigPath_RefusesControlChars(t *testing.T) {
	if got := EnvConfigPath(config.EnvSnapshot{UserConfigHome: "/tmp/bad\x00dir"}); got != "" {
		t.Errorf("EnvConfigPath with control char = %q, want empty", got)
	}
	if got := EnvConfigPath(config.EnvSnapshot{UserConfigHome: "/tmp/cfg"}); got != "/tmp/cfg/forgectl/config.toml" {
		t.Errorf("EnvConfigPath = %q, want /tmp/cfg/forgectl/config.toml", got)
	}
}

func TestInstallJSONErrorContract_AndUsageClassification(t *testing.T) {
	root := &cobra.Command{Use: "test"}
	leaf := &cobra.Command{
		Use:  "sub <arg>",
		Args: cobra.ExactArgs(1),
		RunE: func(*cobra.Command, []string) error {
			return WithJSONCode(WithExitCode(errors.New("no dsn"), ExitUsage), "not_configured")
		},
	}
	leaf.Flags().Bool("json", false, "json output")
	root.AddCommand(leaf)
	ClassifyUsageErrors(root)
	var curArgs []string
	InstallJSONErrorContract(root, func() []string { return curArgs }, "usage_error", func(error) string { return "failed" })

	var out, errOut bytes.Buffer
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.SetOut(&out)
	root.SetErr(&errOut)
	curArgs = []string{"sub", "x", "--json"}
	root.SetArgs(curArgs)
	err := root.Execute()
	if err == nil || ExitCode(err) != ExitUsage {
		t.Fatalf("err = %v (exit %d), want exit %d", err, ExitCode(err), ExitUsage)
	}
	var payload map[string]any
	if decErr := json.Unmarshal(errOut.Bytes(), &payload); decErr != nil {
		t.Fatalf("stderr = %q, want JSON object: %v", errOut.String(), decErr)
	}
	if payload["code"] != "not_configured" {
		t.Errorf("code = %v, want not_configured", payload["code"])
	}
	if strings.TrimSpace(out.String()) != "" {
		t.Errorf("stdout = %q, want empty", out.String())
	}
}

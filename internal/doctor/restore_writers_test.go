// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package doctor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/resume/restore"
)

func TestCheckRestoreWriters(t *testing.T) {
	for name, tc := range map[string]struct {
		writers func(context.Context) ([]restore.WriterStatus, error)
		state   State
		detail  string
	}{
		"not wired": {func(context.Context) ([]restore.WriterStatus, error) {
			return []restore.WriterStatus{{Harness: "claude", Running: 2, Labeled: 2}, {Harness: "codex", Running: 1}}, nil
		}, StateFail, "writer not wired: codex"},
		"all wired": {func(context.Context) ([]restore.WriterStatus, error) {
			return []restore.WriterStatus{{Harness: "claude", Running: 2, Labeled: 1}, {Harness: "pi"}}, nil
		}, StateOK, "claude 1/2"},
		"nothing runs": {func(context.Context) ([]restore.WriterStatus, error) {
			return []restore.WriterStatus{{Harness: "claude"}}, nil
		}, StateOK, "no live agent sessions"},
		"no hc": {func(context.Context) ([]restore.WriterStatus, error) {
			return nil, errors.New("needs herdr-app and hc")
		}, StateSkip, "needs herdr-app and hc"},
		"unset": {nil, StateSkip, "not checked"},
	} {
		t.Run(name, func(t *testing.T) {
			c := checkRestoreWriters(context.Background(), Deps{RestoreWriters: tc.writers})
			if c.State != tc.state || !strings.Contains(c.Detail, tc.detail) {
				t.Errorf("check = %+v", c)
			}
			if c.State == StateFail && c.Hint == "" {
				t.Error("a failure names no fix")
			}
		})
	}
}

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package config

import (
	"slices"
	"testing"
)

func TestResumeRestoreRoots(t *testing.T) {
	for name, tc := range map[string]struct {
		toml string
		want []string
		ok   bool
	}{
		"default is home":    {"", []string{"/Users/x"}, true},
		"configured roots":   {"[resume]\nrestore_roots = [\"/Users/x/Projects\", \"/Volumes/work\"]\n", []string{"/Users/x/Projects", "/Volumes/work"}, true},
		"tilde not expanded": {"[resume]\nrestore_roots = [\"~/Projects\"]\n", nil, false},
		"relative refused":   {"[resume]\nrestore_roots = [\"Projects\"]\n", nil, false},
		"unclean refused":    {"[resume]\nrestore_roots = [\"/Users/x/../y\"]\n", nil, false},
		"misspelled key":     {"[resume]\nrestore_root = [\"/Users/x\"]\n", nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := DecodeStrict([]byte(tc.toml))
			if err != nil {
				t.Fatal(err)
			}
			got, err := cfg.ResumeRestoreRoots("/Users/x")
			if (err == nil) != tc.ok || !slices.Equal(got, tc.want) {
				t.Errorf("roots = %q, %v", got, err)
			}
		})
	}
}

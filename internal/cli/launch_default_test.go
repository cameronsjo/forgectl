package cli

import (
	"strings"
	"testing"
)

func TestSetLaunchDefaultKey(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		key   string
		value string
		want  string
	}{
		{
			name:  "no launch defaults section is appended",
			raw:   "log_level = \"off\"\n",
			key:   "model",
			value: "gpt-5-codex",
			want:  "log_level = \"off\"\n\n[launch.defaults]\nmodel = \"gpt-5-codex\"\n",
		},
		{
			name:  "empty file gets a section with no leading blank",
			raw:   "",
			key:   "harness",
			value: "agy",
			want:  "[launch.defaults]\nharness = \"agy\"\n",
		},
		{
			name:  "missing key is inserted under the header",
			raw:   "[launch.defaults]\nharness = \"claude\"\n",
			key:   "effort",
			value: "high",
			want:  "[launch.defaults]\neffort = \"high\"\nharness = \"claude\"\n",
		},
		{
			name:  "existing key is replaced in place preserving indentation",
			raw:   "[launch.defaults]\n  model = \"opus\"\n  effort = \"low\"\n",
			key:   "model",
			value: "sonnet",
			want:  "[launch.defaults]\n  model = \"sonnet\"\n  effort = \"low\"\n",
		},
		{
			name:  "a commented key is left and a live line added",
			raw:   "[launch.defaults]\n# model = \"opus\"\n",
			key:   "model",
			value: "sonnet",
			want:  "[launch.defaults]\nmodel = \"sonnet\"\n# model = \"opus\"\n",
		},
		{
			name:  "a later table is not touched",
			raw:   "[launch.defaults]\nharness = \"claude\"\n\n[[launch.project]]\nmatch = \"~/src\"\nmodel = \"opus\"\n",
			key:   "effort",
			value: "max",
			want:  "[launch.defaults]\neffort = \"max\"\nharness = \"claude\"\n\n[[launch.project]]\nmatch = \"~/src\"\nmodel = \"opus\"\n",
		},
		{
			name:  "value with a quote is escaped",
			raw:   "[launch.defaults]\n",
			key:   "model",
			value: `weird"id`,
			want:  "[launch.defaults]\nmodel = \"weird\\\"id\"\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := string(setLaunchDefaultKey([]byte(tc.raw), tc.key, tc.value))
			if got != tc.want {
				t.Fatalf("setLaunchDefaultKey mismatch:\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestValidateLaunchDefaults(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr string // substring; "" means expect success
	}{
		{
			name: "valid effort passes",
			raw:  "[launch.defaults]\nharness = \"claude\"\neffort = \"high\"\n",
		},
		{
			name:    "unknown effort is refused",
			raw:     "[launch.defaults]\nharness = \"claude\"\neffort = \"turbo\"\n",
			wantErr: "unsupported effort",
		},
		{
			name: "valid claude permission mode passes",
			raw:  "[launch.defaults]\nharness = \"claude\"\npermission_mode = \"acceptEdits\"\n",
		},
		{
			name:    "unknown permission mode is refused",
			raw:     "[launch.defaults]\nharness = \"claude\"\npermission_mode = \"nope\"\n",
			wantErr: "permission_mode",
		},
		{
			name:    "claude model under an agy default is refused",
			raw:     "[launch.defaults]\nharness = \"agy\"\nmodel = \"opus\"\n",
			wantErr: "Antigravity",
		},
		{
			name: "non-claude model under an agy default passes",
			raw:  "[launch.defaults]\nharness = \"agy\"\nmodel = \"Gemini Carbon (High)\"\n",
		},
		{
			name:    "dontAsk under an agy default is refused",
			raw:     "[launch.defaults]\nharness = \"agy\"\npermission_mode = \"dontAsk\"\n",
			wantErr: "dontAsk",
		},
		{
			name:    "claude model under a codex default is refused",
			raw:     "[launch.defaults]\nharness = \"codex\"\nmodel = \"opus\"\n",
			wantErr: "Codex",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateLaunchDefaults([]byte(tc.raw))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateLaunchDefaults: unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validateLaunchDefaults: expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateLaunchDefaults: error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

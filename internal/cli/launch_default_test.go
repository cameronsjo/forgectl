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
			got := string(setKeyInSection([]byte(tc.raw), "[launch.defaults]", tc.key, tc.value))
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

func TestSetKeyInSection_SubTable(t *testing.T) {
	// A new [launch.defaults.agy] block is appended at EOF, after the existing
	// [launch.defaults] plain keys (valid TOML: plain keys precede sub-tables).
	raw := "[launch.defaults]\nharness = \"claude\"\nmodel = \"opus\"\n"
	got := string(setKeyInSection([]byte(raw), "[launch.defaults.agy]", "model", "Gemini Carbon (High)"))
	want := raw + "\n[launch.defaults.agy]\nmodel = \"Gemini Carbon (High)\"\n"
	if got != want {
		t.Fatalf("sub-table append mismatch:\n got: %q\nwant: %q", got, want)
	}
	// A second key into the existing agy block lands under its header.
	got2 := string(setKeyInSection([]byte(got), "[launch.defaults.agy]", "effort", "high"))
	if !strings.Contains(got2, "[launch.defaults.agy]\neffort = \"high\"\nmodel = \"Gemini Carbon (High)\"\n") {
		t.Fatalf("second key not inserted under the agy header:\n%s", got2)
	}
}

func TestLaunchDefaultHarnessKey(t *testing.T) {
	cases := []struct {
		harness, field, wantKey, wantErr string
	}{
		{"claude", "model", "model", ""},
		{"claude", "permission", "permission_mode", ""},
		{"agy", "effort", "effort", ""},
		{"agy", "permission", "permission_mode", ""},
		{"codex", "permission", "approval_policy", ""},
		{"pi", "model", "model", ""},
		{"pi", "effort", "", "no effort"},
		{"pi", "permission", "", "own permission posture"},
		{"claude", "bogus", "", "unknown field"},
	}
	for _, c := range cases {
		key, err := launchDefaultHarnessKey(c.harness, c.field)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s/%s: err = %v, want containing %q", c.harness, c.field, err, c.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s/%s: unexpected err %v", c.harness, c.field, err)
		}
		if key != c.wantKey {
			t.Errorf("%s/%s: key = %q, want %q", c.harness, c.field, key, c.wantKey)
		}
	}
}

func TestValidateHarnessDefaults(t *testing.T) {
	// agy block with a Claude model id is refused (in agy's context), even
	// though the global default harness is claude.
	bad := "[launch.defaults]\nharness = \"claude\"\nmodel = \"opus\"\n\n[launch.defaults.agy]\nmodel = \"opus\"\n"
	if err := validateHarnessDefaults([]byte(bad), "agy"); err == nil || !strings.Contains(err.Error(), "Antigravity") {
		t.Errorf("agy block with a claude model: err = %v, want an Antigravity refusal", err)
	}
	// agy effort-only block is fine even with a global claude model present
	// (the global scalar must not leak into the agy validation).
	ok := "[launch.defaults]\nharness = \"claude\"\nmodel = \"opus\"\n\n[launch.defaults.agy]\neffort = \"high\"\n"
	if err := validateHarnessDefaults([]byte(ok), "agy"); err != nil {
		t.Errorf("agy effort-only block: unexpected err %v (global claude model leaked?)", err)
	}
}

package launch

import (
	"slices"
	"testing"
)

func TestAgyModeArgs(t *testing.T) {
	tests := []struct {
		mode string
		want []string
	}{
		{"plan", []string{"--sandbox", "--mode", "plan"}},
		{"default", []string{"--sandbox"}},
		{"manual", []string{"--sandbox"}},
		{"", []string{"--sandbox"}},
		{"acceptEdits", []string{"--sandbox", "--mode", "accept-edits"}},
		{"auto", []string{"--sandbox", "--mode", "auto"}},
		{"bypassPermissions", []string{"--dangerously-skip-permissions"}},
	}
	for _, tc := range tests {
		got := agyModeArgs(tc.mode)
		if !slices.Equal(got, tc.want) {
			t.Errorf("agyModeArgs(%q) = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func TestIsAgySubcommandAndHelp(t *testing.T) {
	for _, sub := range []string{"mcp", "models", "usage", "plugin", "plugins", "update", "conversations", "agentview", "server"} {
		if !IsAgySubcommandCall([]string{sub, "--help"}) {
			t.Errorf("IsAgySubcommandCall(%q) = false, want true", sub)
		}
		if !IsAgySubcommandCall([]string{"--", sub}) {
			t.Errorf("IsAgySubcommandCall(-- %q) = false, want true", sub)
		}
	}
	if IsAgySubcommandCall([]string{"fix", "mcp"}) {
		t.Error("subcommand in second slot must not match")
	}
	for _, tok := range []string{"-h", "--help", "-v", "--version"} {
		if !IsAgyHelpOrVersion([]string{tok}) {
			t.Errorf("IsAgyHelpOrVersion(%q) = false, want true", tok)
		}
	}
	if IsAgyHelpOrVersion([]string{"--model", "--help"}) {
		t.Error("help in value slot must not match")
	}
}

func TestIsAgyPrintMode(t *testing.T) {
	tests := []struct {
		args []string
		want bool
	}{
		{[]string{"-p", "hi"}, true},
		{[]string{"-p=hi"}, true},
		{[]string{"-print=hi"}, true},
		{[]string{"--print", "hi"}, true},
		{[]string{"--prompt=hi"}, true},
		{[]string{"--sandbox", "-p", "hi"}, true},
		{[]string{"--model", "--", "-p", "hi"}, true},
		{[]string{"--model", "-p", "task"}, false},
		{[]string{"--", "-p", "hi"}, false},
		{[]string{"--unknown", "-p", "hi"}, false},
		{[]string{"task"}, false},
	}
	for _, tc := range tests {
		if got := IsAgyPrintMode(tc.args); got != tc.want {
			t.Errorf("IsAgyPrintMode(%q) = %t, want %t", tc.args, got, tc.want)
		}
	}
}

func TestAgySessionAndPrintArgs(t *testing.T) {
	p := Profile{
		Harness:        "agy",
		PermissionMode: "auto",
		Model:          "Gemini Carbon (High)",
		Effort:         "high",
		AddDir:         []string{"/a", "/b"},
	}
	got := AgySessionArgs(p, []string{"--model", "override", "task"})
	want := []string{"--add-dir", "/a", "--add-dir", "/b", "--sandbox", "--mode", "auto", "--model", "Gemini Carbon (High)", "--effort", "high", "--model", "override", "task"}
	if !slices.Equal(got, want) {
		t.Errorf("AgySessionArgs:\n got %q\nwant %q", got, want)
	}
	gotPrint := AgyPrintArgs(p, []string{"-p", "hello"})
	wantPrint := []string{"--sandbox", "--mode", "auto", "-p", "hello"}
	if !slices.Equal(gotPrint, wantPrint) {
		t.Errorf("AgyPrintArgs:\n got %q\nwant %q", gotPrint, wantPrint)
	}
}

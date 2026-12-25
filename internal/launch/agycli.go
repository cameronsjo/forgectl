package launch

import "strings"

// agySubcommands is every command name (aliases included) listed under
// "Available subcommands:" in `agy --help` (v1.6.4). These start no
// interactive session and must reach agy byte-clean with no posture flags and
// no banner.
var agySubcommands = []string{
	"acp",
	"agent",
	"agents",
	"agentview",
	"changelog",
	"conversations",
	"help",
	"install",
	"login",
	"logout",
	"mcp",
	"mic-serve",
	"models",
	"plugin",
	"plugins",
	"remote-control",
	"server",
	"update",
	"usage",
}

func isAgySubcommand(tok string) bool {
	return oneOf(tok, agySubcommands...)
}

// IsAgySubcommandCall reports whether args runs a non-session Antigravity CLI
// subcommand (`mcp`, `models`, `usage`, ...). Only the first positional slot
// (or the slot right after a leading `--`) counts, because it can never be a
// preceding flag's value.
func IsAgySubcommandCall(args []string) bool {
	if len(args) == 0 {
		return false
	}
	sub := args[0]
	if sub == "--" && len(args) > 1 {
		sub = args[1]
	}
	return isAgySubcommand(sub)
}

// IsAgyHelpOrVersion reports whether args[0] is `-h`, `--help`, `-v`, or
// `--version`. Only args[0] counts so a later token sitting in a value slot
// cannot strip the posture from a session.
func IsAgyHelpOrVersion(args []string) bool {
	if len(args) == 0 {
		return false
	}
	return oneOf(args[0], "-h", "--help", "-v", "--version")
}

// agyNoValueFlags are top-level `agy` flags that take no required value
// (`agy --help`, v1.6.4). Any unknown flag is assumed to take a value so a
// print flag after it reads as a value rather than stripping session flags.
var agyNoValueFlags = map[string]bool{
	"-c":                             true,
	"--continue":                     true,
	"--dangerously-skip-permissions": true,
	"--disable-slash-commands":       true,
	"-h":                             true,
	"--help":                         true,
	"--hub":                          true,
	"--new-project":                  true,
	"--no-server":                    true,
	"--remote-agent":                 true,
	"--remote-control":               true,
	"--sandbox":                      true,
	"--server":                       true,
	"-v":                             true,
	"--version":                      true,
}

// agyValueFlags are top-level `agy` flags that require a value (`agy --help`,
// v1.6.4). A `--` immediately after one of these in flag position is consumed
// as that flag's value rather than ending option parsing.
var agyValueFlags = map[string]bool{
	"--add-dir":            true,
	"--agent":              true,
	"--conversation":       true,
	"--effort":             true,
	"--hub-port":           true,
	"-i":                   true,
	"--input-format":       true,
	"--json-schema":        true,
	"--log-file":           true,
	"--mode":               true,
	"--model":              true,
	"--output-format":      true,
	"-p":                   true,
	"--print":              true,
	"--print-timeout":      true,
	"--project":            true,
	"--prompt":             true,
	"--prompt-interactive": true,
	"-r":                   true,
	"--resume":             true,
	"--settings":           true,
}

// normAgyFlag normalizes Go flag spellings so both -flag and --flag match the
// single-canonical --flag maps above (`agy` 1.6.4 uses Go's flag package).
func normAgyFlag(a string) string {
	name, _, _ := strings.Cut(a, "=")
	if strings.HasPrefix(name, "-") && !strings.HasPrefix(name, "--") && len(name) > 2 {
		return "-" + a
	}
	return a
}

// IsAgyPrintMode reports whether args selects Antigravity print mode (`-p`,
// `--print`, or `--prompt`, single- or double-dash, or `<flag>=<value>`) in
// flag position before `--`.
func IsAgyPrintMode(args []string) bool {
	slot := slotFlag
	for _, a := range args {
		cur := slot
		na := normAgyFlag(a)
		if name, _, hasEq := strings.Cut(na, "="); hasEq {
			na = name + "="
		}
		switch {
		case a == "--" && cur == slotKnownValue:
			// The preceding flag's value, not the end of options.
		case a == "--":
			return false
		case cur == slotFlag && isAgyPrintFlag(a):
			return true
		}
		switch {
		case cur == slotKnownValue:
			slot = slotFlag
		case inFlagPosition(a, agyNoValueFlags) || inFlagPosition(na, agyNoValueFlags):
			slot = slotFlag
		case cur == slotFlag && (agyValueFlags[a] || agyValueFlags[normAgyFlag(a)]):
			slot = slotKnownValue
		default:
			slot = slotMaybeValue
		}
	}
	return false
}

func isAgyPrintFlag(a string) bool {
	na := normAgyFlag(a)
	for _, f := range []string{"-p", "--print", "--prompt"} {
		if na == f || strings.HasPrefix(na, f+"=") {
			return true
		}
	}
	return false
}

// agyModeArgs translates forgectl's permission_mode into agy CLI flags.
// bypassPermissions omits --sandbox so yolo launches have no terminal sandbox;
// all other modes keep --sandbox enabled.
func agyModeArgs(mode string) []string {
	switch mode {
	case bypassMode:
		return []string{"--dangerously-skip-permissions"}
	case "plan":
		return []string{"--sandbox", "--mode", "plan"}
	case "acceptEdits":
		return []string{"--sandbox", "--mode", "accept-edits"}
	case "auto":
		return []string{"--sandbox", "--mode", "auto"}
	default:
		// default, manual, or empty: keep sandbox enabled and let agy's own
		// default review mode govern.
		return []string{"--sandbox"}
	}
}

// AgySessionArgs builds the interactive/argument posture for agy.
// --add-dir precedes mode/model/effort so a trailing prompt cannot be consumed
// by a directory flag, and operator args sit last so explicit overrides win.
func AgySessionArgs(p Profile, userArgs []string) []string {
	var args []string
	for _, d := range p.AddDir {
		args = append(args, "--add-dir", d)
	}
	args = append(args, agyModeArgs(p.PermissionMode)...)
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	args = appendEffort(args, p)
	return append(args, userArgs...)
}

// AgyPrintArgs builds the print-mode posture for agy: mode flags and the
// operator's arguments only, keeping scripts' model, effort, and directories
// untouched.
func AgyPrintArgs(p Profile, userArgs []string) []string {
	return append(agyModeArgs(p.PermissionMode), userArgs...)
}

package launch

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A read-only worker (`surface launch --read-only`, forgectl#1438) runs in
// the repository's own checkout, so nothing contains a write it makes. What
// keeps it read-only is the set of tools it has, not its permission mode or a
// brief: it reads text from outside the repository, and an instruction in that
// text must find no tool that could carry it out.
//
// Three things do it, measured on Claude Code 2.1.357 against a stub API
// that asked for each tool:
//
//   - --tools with only readOnlyTools: Write and Bash answered "No such tool
//     available", under a user settings file whose allow rules named both.
//   - --strict-mcp-config with no --mcp-config: --tools does not cover MCP
//     tools, and an allowed user-scope MCP tool still ran and wrote a file
//     without this flag. With it, no user, local, project or plugin server
//     starts.
//   - the deny rule noMCPRule, and IDEAutoConnectEnv set to "false". An
//     interactive session still connects to an open editor's own MCP server
//     under --strict-mcp-config when auto-connect is on, and that server
//     offers executeCode. The rule takes every MCP tool away whatever
//     connected; the variable keeps it from connecting. The rule is the
//     control, since a user settings env block can set the variable back.

// readOnlyTools are the only tools a read-only worker may have. Each reads
// local files and nothing else. Bash is out because no rule makes a shell
// read-only, and WebFetch and WebSearch are out because their arguments leave
// the machine: outside text could have the worker send a file's content away.
var readOnlyTools = []string{"Read", "Grep", "Glob"}

// noMCPRule is the deny rule that removes every MCP tool from a read-only
// worker. A deny rule holds over any allow rule.
const noMCPRule = "mcp__*"

// IDEAutoConnectEnv is Claude Code's switch for connecting to a running
// editor. BuildInvocation sets it to "false" on a read-only worker.
const IDEAutoConnectEnv = "CLAUDE_CODE_AUTO_CONNECT_IDE"

// denyMCP returns file, or an empty file when it is nil, with noMCPRule added
// to its deny rules. file is not modified.
func denyMCP(file *workerSettingsFile) *workerSettingsFile {
	var out workerSettingsFile
	var deny []string
	if file != nil {
		out = *file
		if file.Permissions != nil {
			deny = file.Permissions.Deny
		}
	}
	out.Permissions = &struct {
		Deny []string `json:"deny"`
	}{Deny: append(slices.Clone(deny), noMCPRule)}
	return &out
}

// readOnlyMaxPermissionMode caps a read-only worker's mode. The tools are the
// control; the cap keeps the modes that approve edits (acceptEdits, auto) off
// a session that must make none.
const readOnlyMaxPermissionMode = "default"

// ErrReadOnly reports a launch that cannot be made read-only.
var ErrReadOnly = errors.New("launch: this launch cannot be read-only")

// checkReadOnlyRequest refuses a read-only launch forgectl cannot hold to
// reading. Codex's read-only sandbox does not cover its MCP servers, and pi
// has no posture flag at all, so only claude qualifies.
func checkReadOnlyRequest(worker bool, harness string) error {
	if !worker {
		return fmt.Errorf("%w: only a worker launch can be", ErrReadOnly)
	}
	if harness != "claude" {
		return fmt.Errorf("%w: harness %q; only claude has flags that remove every tool that writes", ErrReadOnly, harness)
	}
	return nil
}

// capReadOnly lowers a claude worker's permission mode to
// readOnlyMaxPermissionMode, and records the cap as the value's source. A
// stricter mode stays.
func capReadOnly(p Profile, values []PostureValue) (Profile, []PostureValue, error) {
	capped, err := claudePermissionRank.stricter(p.PermissionMode, readOnlyMaxPermissionMode)
	if err != nil {
		return Profile{}, nil, fmt.Errorf("%w: %w", ErrReadOnly, err)
	}
	if capped == p.PermissionMode {
		return p, values, nil
	}
	p.PermissionMode = capped
	values = slices.Clone(values)
	for i := range values {
		if values[i].Field == "permission_mode" {
			values[i].Value, values[i].Source = capped, PostureFromReadOnly
		}
	}
	return p, values, nil
}

// readOnlyArgs are the argv entries that make a claude worker read-only.
// configured is [launch.worker] tools, already checked by workerToolsArg: it
// can take one of readOnlyTools away and never add another tool.
func readOnlyArgs(configured []string) ([]string, error) {
	tools := readOnlyTools
	if configured != nil {
		tools = nil
		for _, t := range readOnlyTools {
			if slices.Contains(configured, t) {
				tools = append(tools, t)
			}
		}
		if len(tools) == 0 {
			return nil, fmt.Errorf("%w: [launch.worker] tools names none of %s, so the worker would have no tool at all",
				ErrReadOnly, strings.Join(readOnlyTools, ", "))
		}
	}
	return []string{"--tools", strings.Join(tools, ","), "--strict-mcp-config"}, nil
}

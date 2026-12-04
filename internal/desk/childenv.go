package desk

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// childEnvDrop names the variables [ChildEnv] removes. Each makes bash run
// code other than the approved bytes (BASH_ENV names a file it runs first;
// PS4 is expanded, command substitutions included, before each traced
// command), or changes how the script's own lines behave (POSIXLY_CORRECT
// turns on posix mode, BASH_COMPAT changes semantics, EXECIGNORE hides
// commands, TMOUT ends a read, BASH_XTRACEFD redirects tracing, FUNCNEST caps
// function depth, GLOBSORT reorders glob results). The list covers the known
// cases and is not an environment sandbox (ADR-0012). ENV is kept: bash reads
// it only when interactive, and tools use it as ordinary config.
var childEnvDrop = map[string]bool{
	"BASH_ENV": true, "SHELLOPTS": true, "BASHOPTS": true,
	"CDPATH": true, "GLOBIGNORE": true, "PS4": true,
	"POSIXLY_CORRECT": true, "BASH_COMPAT": true, "EXECIGNORE": true,
	"TMOUT": true, "BASH_XTRACEFD": true, "FUNCNEST": true, "GLOBSORT": true,
}

// ChildEnv is the environment an approved item runs with: the operator's own,
// minus bash's startup hooks. That is os.Environ() without the childEnvDrop
// names and every exported function (BASH_FUNC_*), which would replace a
// command the script calls. Everything else, credentials included, passes
// through: the item is the operator's own command.
func ChildEnv() []string { return scrubEnv(os.Environ()) }

func scrubEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if childEnvDrop[key] || strings.HasPrefix(key, "BASH_FUNC_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// HomeDir is the working directory an approved item starts in: the
// operator's home, so an item never inherits the desk's own cwd.
func HomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("desk: an item starts in the home directory, and there is none: %w", err)
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("desk: an item starts in the home directory, and $HOME (%s) is not absolute", describe(home))
	}
	return home, nil
}

// ApplyItemEnv sets where and with what environment an approved item's
// process starts: cmd.Dir is [HomeDir] and cmd.Env is [ChildEnv] with any
// inherited [EnvItem] replaced by EnvItem=name, the item's own name. Every
// path that launches an item (the supervisor, a script, a batch step, a TTY
// item) goes through it, so none can inherit the desk's own cwd or bash's
// startup hooks, and every one carries the marker that keeps `desk run` from
// starting another item from inside it. It returns HomeDir's error and leaves
// cmd unchanged then. A caller that adds variables appends them to cmd.Env
// afterwards.
func ApplyItemEnv(cmd *exec.Cmd, name string) error {
	home, err := HomeDir()
	if err != nil {
		return err
	}
	env := ChildEnv()
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, EnvItem+"=") })
	cmd.Dir, cmd.Env = home, append(env, EnvItem+"="+name)
	return nil
}

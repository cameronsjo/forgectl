package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/env"
	"github.com/cameronsjo/forgectl/internal/launch"
)

// maxEnvFileBytes bounds --env-file. The worker's whole invocation has to fit
// one trampoline frame, and credentials are short.
const maxEnvFileBytes = 64 << 10

// errEnvFileNeedsWorktree refuses --env-file on every launch but a worker with
// its own worktree. A read-only worker has no shell to use a credential in.
var errEnvFileNeedsWorktree = errors.New("--env-file needs --worktree; only a worker with its own worktree takes task credentials")

// readCredentialEnv reads --env-file: KEY=value lines in .env syntax, from a
// regular file only its owner can read. "" is no file. No error carries any of
// the file's text but the name of a refused variable: a line that does not
// parse is named by number, because it may be a bare secret.
func readCredentialEnv(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	f, err := openPrivateFile(path)
	if err != nil {
		return nil, fmt.Errorf("--env-file %s: %w", safePath(path), err)
	}
	defer func() { _ = f.Close() }()
	vars, err := parseCredentialEnv(f)
	if err != nil {
		return nil, fmt.Errorf("--env-file %s: %w", safePath(path), err)
	}
	return vars, nil
}

func parseCredentialEnv(r io.Reader) (map[string]string, error) {
	limited := &io.LimitedReader{R: r, N: maxEnvFileBytes + 1}
	doc, err := env.Parse(limited)
	if err != nil {
		return nil, err
	}
	if limited.N == 0 {
		return nil, fmt.Errorf("larger than %d bytes", maxEnvFileBytes)
	}
	vars := make(map[string]string)
	line := 1
	for _, l := range doc.Lines {
		at := line
		line += len(l.Raw)
		switch l.Kind {
		case env.KindBlank, env.KindComment:
			continue
		case env.KindPair:
		default:
			return nil, fmt.Errorf("line %d is not a KEY=value line", at)
		}
		if err := launch.CheckCredentialEnvName(l.Key); err != nil {
			return nil, fmt.Errorf("line %d: %w", at, err)
		}
		if _, dup := vars[l.Key]; dup {
			return nil, fmt.Errorf("line %d sets %s again", at, l.Key)
		}
		// The launch frame is JSON, which would replace an invalid byte and
		// hand the worker a different credential.
		if strings.ContainsRune(l.Value, 0) || !utf8.ValidString(l.Value) {
			return nil, fmt.Errorf("line %d: the value holds a NUL byte or is not UTF-8", at)
		}
		vars[l.Key] = l.Value
	}
	if len(vars) == 0 {
		return nil, errors.New("sets no variable")
	}
	return vars, nil
}

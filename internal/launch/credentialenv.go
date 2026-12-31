package launch

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// CredentialEnv is the task credentials `surface launch --env-file` gives one
// worker: variables the environment allowlist (workerEnvKeys) would drop, such
// as a scheduler's API URL and a short-lived run token (forgectl#1239). The
// owner's decision of 2026-10-14 opens the allowlist for these and nothing
// else, so a variable that decides how the harness, its shell or its loader
// runs is refused (ADR-0010, 2026-12-24 amendment).

// ErrCredentialEnv reports a variable a worker may not be given as a
// credential.
var ErrCredentialEnv = errors.New("launch: this variable cannot be given to a worker as a credential")

// credentialEnvRefusedPrefixes and credentialEnvRefusedNames list what
// CheckCredentialEnvName refuses besides the allowlist's own names. They cover
// the known cases, against a wrong file rather than a hostile one: whoever can
// name the file already runs as the operator. credentialEnvAllowedNames are
// credentials a prefix would catch.
var (
	credentialEnvRefusedPrefixes = []string{
		// forgectl's own, the harnesses' (their account, endpoint and
		// switches) and the guard hooks'.
		"FORGECTL_", "CADENCE_", "FAMILIAR_", "CLAUDE", "ANTHROPIC_", "CODEX_", "OPENAI_", "PI_", "MCP_", "OTEL_", "DISABLE_",
		// The terminal managers' ids and sockets.
		"HC_TERMINAL_", "HERDR", "CMUX", "TMUX", "REX_",
		// What loads code or config into the programs a worker runs.
		"LD_", "DYLD_", "BASH_", "GIT_", "SSH_", "NPM_CONFIG_", "XDG_",
		"LC_",
	}
	credentialEnvRefusedNames = []string{
		"HC_SCOPE", "HC_SESSION", "HC_SOCKET",
		// Claude Code settings with no common prefix.
		"MAX_THINKING_TOKENS", "FORCE_AUTOUPDATE_PLUGINS", "ENABLE_CLAUDEAI_MCP_SERVERS", "ENABLE_TOOL_SEARCH", "API_TIMEOUT_MS", "USE_BUILTIN_RIPGREP",
		"NODE_OPTIONS", "NODE_PATH", "NODE_TLS_REJECT_UNAUTHORIZED",
		"PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP", "PYTHONINSPECT", "PYTHONUSERBASE",
		"PERL5LIB", "PERL5OPT", "PERL5DB", "RUBYOPT", "RUBYLIB",
		"JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS", "RUSTC_WRAPPER", "OPENSSL_CONF",
		"ENV", "SHELLOPTS", "BASHOPTS", "PROMPT_COMMAND", "PS4", "IFS", "CDPATH", "GLOBIGNORE", "ZDOTDIR",
		"EDITOR", "VISUAL", "PAGER", "BROWSER", "PWD",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "SSL_CERT_DIR", "CURL_CA_BUNDLE",
		// Where gh acts, and whose login it reads.
		"GH_CONFIG_DIR", "GH_HOST", "GH_REPO",
	}
	credentialEnvAllowedNames = []string{"GIT_TOKEN", "GIT_USERNAME", "GIT_PASSWORD"}
)

// CheckCredentialEnvName refuses a variable name a worker may not be given as
// a credential. Case is ignored, because curl and others read http_proxy as
// HTTP_PROXY.
func CheckCredentialEnvName(name string) error {
	up := strings.ToUpper(name)
	refused := name == "" || strings.ContainsAny(name, "=\x00") ||
		slices.Contains(workerEnvKeys, up) || slices.Contains(credentialEnvRefusedNames, up) ||
		!slices.Contains(credentialEnvAllowedNames, up) &&
			slices.ContainsFunc(credentialEnvRefusedPrefixes, func(p string) bool { return strings.HasPrefix(up, p) })
	if refused {
		return fmt.Errorf("%w: %s sets how the worker itself runs, or is not a name", ErrCredentialEnv, termsafe.QuoteArgMax(name, 64))
	}
	return nil
}

// checkCredentialEnv refuses credentials for anything but a worker with a
// shell to use them in, and any refused name. No error carries a value.
func checkCredentialEnv(req InvocationRequest) error {
	if len(req.CredentialEnv) == 0 {
		return nil
	}
	if !req.Worker || req.ReadOnly {
		return fmt.Errorf("%w: only a worker with its own worktree takes one", ErrCredentialEnv)
	}
	for name := range req.CredentialEnv {
		if err := CheckCredentialEnvName(name); err != nil {
			return err
		}
	}
	return nil
}

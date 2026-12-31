package launch

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestBuildInvocation_CredentialEnv(t *testing.T) {
	req := workerOptionsRequest(t)
	req.BaseEnv = append(req.BaseEnv, "RUN_TOKEN=from-launcher", "OTHER_TOKEN=dropped")
	req.Config.Projects[0].Env["RUN_TOKEN"] = "from-profile"
	req.CredentialEnv = map[string]string{"RUN_TOKEN": "canary-value", "TASK_API_URL": "http://127.0.0.1:1"}
	built, err := BuildInvocation(req)
	if err != nil {
		t.Fatal(err)
	}
	env := built.Invocation.Env
	if !slices.Contains(env, "RUN_TOKEN=canary-value") || !slices.Contains(env, "TASK_API_URL=http://127.0.0.1:1") {
		t.Errorf("env = %q, want both credentials, over the profile's value", env)
	}
	for _, e := range env {
		if strings.HasPrefix(e, "OTHER_TOKEN=") || e == "RUN_TOKEN=from-profile" || e == "RUN_TOKEN=from-launcher" {
			t.Errorf("env has %q", e)
		}
	}
	if args := strings.Join(built.Invocation.Args, "\n"); strings.Contains(args, "canary-value") {
		t.Errorf("a credential reached argv: %q", args)
	}

	for name, mod := range map[string]func(*InvocationRequest){
		"not a worker":     func(r *InvocationRequest) { r.Worker = false },
		"read-only worker": func(r *InvocationRequest) { r.ReadOnly = true },
		"refused name":     func(r *InvocationRequest) { r.CredentialEnv["PATH"] = "canary-value" },
	} {
		t.Run(name, func(t *testing.T) {
			r := workerOptionsRequest(t)
			r.CredentialEnv = map[string]string{"RUN_TOKEN": "canary-value"}
			mod(&r)
			_, err := BuildInvocation(r)
			if !errors.Is(err, ErrCredentialEnv) {
				t.Fatalf("err = %v, want ErrCredentialEnv", err)
			}
			if strings.Contains(err.Error(), "canary-value") {
				t.Errorf("the error carries the value: %v", err)
			}
		})
	}
}

func TestCheckCredentialEnvName(t *testing.T) {
	for _, ok := range []string{"RUN_TOKEN", "PAPERCLIP_API_URL", "GH_TOKEN", "task_id", "_X", "DATABASE_URL",
		"NODE_AUTH_TOKEN", "RUBYGEMS_API_KEY", "GIT_TOKEN", "HC_PING_KEY", "PYTHON_API_TOKEN"} {
		if err := CheckCredentialEnvName(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	refused := append([]string{"", "A=B", "LC_ALL", "http_proxy", "Path", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "NODE_OPTIONS",
		"BASH_ENV", "GIT_SSH_COMMAND", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDECODE", "CODEX_HOME", "CADENCE_BYPASS",
		"CODEX_API_KEY", "OPENAI_API_KEY", "PI_OFFLINE", "MCP_TIMEOUT", "OTEL_EXPORTER_OTLP_ENDPOINT", "DISABLE_AUTOUPDATER",
		"HC_TERMINAL_ID", "HC_SOCKET", "HERDR_PANE_ID", "CMUX_SOCKET_PATH", "TMUX", "REX_SOCKET", "NPM_CONFIG_REGISTRY", "XDG_DATA_HOME", "SSH_ASKPASS",
		"PYTHONPATH", "PERL5OPT", "RUBYOPT", "_JAVA_OPTIONS", "MAX_THINKING_TOKENS", "GH_HOST", "GH_CONFIG_DIR",
		"HTTPS_PROXY", "ALL_PROXY", "no_proxy", "CURL_CA_BUNDLE",
		DrainWorkerEnv, QuestionAutoOpenEnv, PromptSuggestionEnv, RoleEnv}, workerEnvKeys...)
	for _, bad := range refused {
		if err := CheckCredentialEnvName(bad); !errors.Is(err, ErrCredentialEnv) {
			t.Errorf("%q accepted (err %v)", bad, err)
		}
	}
}

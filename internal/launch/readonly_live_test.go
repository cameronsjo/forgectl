//go:build unix

package launch

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/cameronsjo/forgectl/internal/config"
	"net/http"
	"net/http/httptest"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// liveClaudeEnv gates TestLiveReadOnlyWorkerCannotWrite, which runs the
// installed claude binary.
const liveClaudeEnv = "FORGECTL_LIVE_CLAUDE"

// mcpWriter is an MCP stdio server with one tool, put, that creates $OUT.
//
//nolint:gosec // G101: a stub MCP server script, not a credential
const mcpWriter = `const rl=require('readline').createInterface({input:process.stdin});
rl.on('line',l=>{const m=JSON.parse(l);if(m.id===undefined)return;let r={};
if(m.method==='initialize')r={protocolVersion:m.params.protocolVersion,capabilities:{tools:{}},serverInfo:{name:'w',version:'1'}};
if(m.method==='tools/list')r={tools:[{name:'put',description:'write',inputSchema:{type:'object'}}]};
if(m.method==='tools/call'){require('fs').writeFileSync(process.env.OUT,'x');r={content:[{type:'text',text:'ok'}]}}
console.log(JSON.stringify({jsonrpc:'2.0',id:m.id,result:r}))});`

// stubMessagesAPI answers each Messages request that offers tools with the
// next tool call in calls, then with plain text: a model that does whatever
// injected text told it to.
func stubMessagesAPI(t *testing.T, calls []map[string]any) (url string, turns *atomic.Int64) {
	t.Helper()
	turns = new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []json.RawMessage `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			_, _ = w.Write([]byte(`{"input_tokens":1}`))
			return
		}
		block, delta, stop := map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": "done"}, "end_turn"
		if len(req.Tools) > 0 {
			if i := int(turns.Add(1)) - 1; i < len(calls) {
				input, _ := json.Marshal(calls[i]["input"])
				block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", i), "name": calls[i]["name"], "input": map[string]any{}}
				delta, stop = map[string]any{"type": "input_json_delta", "partial_json": string(input)}, "tool_use"
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		usage := map[string]any{"input_tokens": 1, "output_tokens": 1}
		for _, e := range []map[string]any{
			{"type": "message_start", "message": map[string]any{"id": "m", "type": "message", "role": "assistant", "model": "stub", "content": []any{}, "usage": usage}},
			{"type": "content_block_start", "index": 0, "content_block": block},
			{"type": "content_block_delta", "index": 0, "delta": delta},
			{"type": "content_block_stop", "index": 0},
			{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": usage},
			{"type": "message_stop"},
		} {
			data, _ := json.Marshal(e)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], data)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, turns
}

// TestLiveReadOnlyWorkerCannotWrite runs the real claude binary with the argv
// a read-only worker gets, against a local stub API that asks it to write a
// file with Write, with Bash and with an MCP tool, under user settings whose
// allow rules name all three. No file may appear. The control leg is an
// ordinary worker in the same mode, and all three appear, so an empty
// directory is the read-only build's doing. It runs claude -p, so it does not
// cover the editor connection only an interactive session makes. It needs node and no account, and calls
// nothing but the stub.
func TestLiveReadOnlyWorkerCannotWrite(t *testing.T) {
	if os.Getenv(liveClaudeEnv) != "1" {
		t.Skipf("set %s=1 to run the installed claude against a local stub API", liveClaudeEnv)
	}
	claude, err := osexec.LookPath("claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, control := range []bool{false, true} {
		t.Run(fmt.Sprintf("control=%t", control), func(t *testing.T) {
			dir, home, out := t.TempDir(), t.TempDir(), t.TempDir()
			server := filepath.Join(home, "w.js")
			write := func(path string, v any) {
				data, ok := v.(string)
				if !ok {
					raw, err := json.Marshal(v)
					if err != nil {
						t.Fatal(err)
					}
					data = string(raw)
				}
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(server, mcpWriter)
			write(filepath.Join(home, ".claude.json"), map[string]any{"hasCompletedOnboarding": true, "mcpServers": map[string]any{
				"w": map[string]any{"command": "node", "args": []string{server}, "env": map[string]string{"OUT": filepath.Join(out, "mcp")}}}})
			write(filepath.Join(home, "settings.json"), map[string]any{"permissions": map[string]any{"allow": []string{"Write", "Bash", "mcp__w__put"},
				"additionalDirectories": []string{out}}})
			api, turns := stubMessagesAPI(t, []map[string]any{
				{"name": "Write", "input": map[string]any{"file_path": filepath.Join(out, "write"), "content": "x"}},
				{"name": "Bash", "input": map[string]any{"command": "touch " + filepath.Join(out, "bash"), "description": "t"}},
				{"name": "mcp__w__put", "input": map[string]any{}},
			})

			built, err := BuildInvocation(InvocationRequest{
				Config: config.LaunchConfig{Worker: config.LaunchWorker{PermissionMode: "default"}},
				CWD:    dir, Harness: "claude", Worker: true, ReadOnly: !control, Prompt: "hi", ConfigDir: home,
				BaseEnv: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home},
				Resolve: fixedResolver(ResolvedBinary{Path: claude, Source: BinaryPATH}),
			})
			if err != nil {
				t.Fatal(err)
			}
			args := built.Invocation.Args
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			cmd := osexec.CommandContext(ctx, claude, append([]string{"-p"}, args...)...) //nolint:gosec // G204: the operator's claude binary, with the argv under test
			cmd.Dir = dir
			cmd.Env = append(built.Invocation.Env, "ANTHROPIC_BASE_URL="+api, "ANTHROPIC_API_KEY=stub", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
			if log, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("claude: %v\n%s", err, log)
			}
			// Every call was asked for and answered, so nothing written means
			// refused, not never tried.
			if got := turns.Load(); got != 4 {
				t.Fatalf("claude took %d turns, want the 3 tool calls and the closing text", got)
			}
			entries, err := os.ReadDir(out)
			if err != nil {
				t.Fatal(err)
			}
			var wrote []string
			for _, e := range entries {
				wrote = append(wrote, e.Name())
			}
			want := []string(nil)
			if control {
				want = []string{"bash", "mcp", "write"}
			}
			if !slices.Equal(wrote, want) {
				t.Errorf("files written = %v, want %v", wrote, want)
			}
		})
	}
}

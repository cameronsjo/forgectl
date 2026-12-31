//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
)

func menuRun(t *testing.T, args ...string) string {
	t.Helper()
	root := newRoot(module.Deps{Runner: &exec.FakeRunner{}})
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"menu"}, args...))
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("menu %v: %v\n%s", args, err, errOut.String())
	}
	return out.String()
}

// menuHeaderOf runs `menu --json` and returns its header's raw fields.
func menuHeaderOf(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	var doc struct {
		Header map[string]json.RawMessage `json:"header"`
	}
	if err := json.Unmarshal([]byte(menuRun(t, "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Header
}

// TestMenuLeadsWithTheDesk pins forgectl#1151: menu opens with what waits on
// the desk and the command that opens it, and reading it writes nothing.
func TestMenuLeadsWithTheDesk(t *testing.T) {
	isolateJSONContractEnv(t)
	e := newAttnEnv(t)
	// A config file, so the first-run init row does not come first.
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "forgectl", "config.toml"), "")
	queueDeskItem(t, e, "01-fix", "")

	before := deskSnapshot(t, e.desk)
	got := menuRun(t)
	if after := deskSnapshot(t, e.desk); after != before {
		t.Errorf("menu changed the desk:\nbefore\n%s\nafter\n%s", before, after)
	}
	if first, _, _ := strings.Cut(got, "\n"); !strings.HasPrefix(first, "forgectl · desk: 1 waiting → forgectl desk") || strings.Contains(first, "desk ui") {
		t.Errorf("first line = %q, want it to lead with the desk", first)
	}

	clock := time.Now().UTC().Add(-time.Hour)
	addAsks(t, e, &clock, "one", "two")
	if first, _, _ := strings.Cut(menuRun(t), "\n"); !strings.HasPrefix(first, "forgectl · desk: 1 waiting, 2 asks → forgectl desk ui") {
		t.Errorf("first line = %q, want both counts and desk ui", first)
	}
	h := menuHeaderOf(t)
	if string(h["desk"]) != `{"waiting":1}` || string(h["asks"]) != `{"open":2}` {
		t.Errorf("header desk = %s, asks = %s", h["desk"], h["asks"])
	}

	// Asks held on another host are not read, so they are null, not zero.
	t.Setenv("DESK_DIR", "")
	t.Setenv(attentionAsksHostEnv, "desk-host")
	if h := menuHeaderOf(t); string(h["asks"]) != "null" {
		t.Errorf("remote asks = %s, want null", h["asks"])
	}
}

// TestMenuWithNoDesk: no desk is unknown, not zero, and menu creates none.
func TestMenuWithNoDesk(t *testing.T) {
	isolateJSONContractEnv(t)
	e := newAttnEnv(t)
	h := menuHeaderOf(t)
	for _, k := range []string{"desk", "asks"} {
		if v, ok := h[k]; !ok || string(v) != "null" {
			t.Errorf("header.%s = %s (present %v), want null", k, v, ok)
		}
	}
	if _, err := os.Lstat(e.desk); err == nil {
		t.Error("menu created the desk directory")
	}
}

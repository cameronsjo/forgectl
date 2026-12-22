// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package hcadapter

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// hc 0.1.23 keeps its socket at <state>/herdr-core/<session>/<session>.sock.
func TestCoreSocketExistsFindsThePerSessionLayout(t *testing.T) {
	state, err := os.MkdirTemp("", "hcs") // short: macOS caps socket paths near 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	env := func(k string) string {
		switch k {
		case "XDG_STATE_HOME":
			return state
		case "HC_SESSION":
			return "s1"
		}
		return ""
	}
	if CoreSocketExists(env) {
		t.Fatal("a socket found before one exists")
	}
	dir := filepath.Join(state, "herdr-core", "s1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", filepath.Join(dir, "s1.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if !CoreSocketExists(env) {
		t.Error("the per-session socket was not found")
	}
}

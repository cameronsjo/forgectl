//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskservecli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/clihost"
	"github.com/cameronsjo/forgectl/internal/desk/deskweb"
	"github.com/cameronsjo/forgectl/internal/fangsafe/fangsafetest"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func TestDeskServe_RefusesNonLoopbackBind(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8765", ":8765", "192.168.1.5:80", "example.com:80"} {
		dir := t.TempDir()
		cmd := newServeCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		clihost.ClassifyUsageErrors(cmd)
		cmd.SetArgs([]string{"--dir", dir, "--addr", addr})
		err := cmd.ExecuteContext(t.Context())
		if err == nil || ExitCode(err) != deskExitUsage {
			t.Errorf("--addr %s: err %v (exit %d), want usage exit %d", addr, err, ExitCode(err), deskExitUsage)
		}
	}
}

func TestDeskServe_RefusesBadAllowHost(t *testing.T) {
	for _, host := range []string{"", "a..b", "evil.com:80", "x/y", ".lead"} {
		dir := t.TempDir()
		cmd := newServeCmd()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		clihost.ClassifyUsageErrors(cmd)
		cmd.SetArgs([]string{"--dir", dir, "--allow-host", host})
		err := cmd.ExecuteContext(t.Context())
		if err == nil || ExitCode(err) != deskExitUsage {
			t.Errorf("--allow-host %q: err %v (exit %d), want usage exit %d", host, err, ExitCode(err), deskExitUsage)
		}
	}
}

func TestDeskServe_HandlerServesLoopbackAndRotatesToken(t *testing.T) {
	dir := t.TempDir()
	store, deskDir, err := openAskStore(dir)
	if err != nil {
		t.Fatalf("openAskStore: %v", err)
	}
	tok1, err := deskweb.LoadToken(deskDir, false)
	if err != nil {
		t.Fatalf("LoadToken: %v", err)
	}
	tok2, err := deskweb.LoadToken(deskDir, true)
	if err != nil {
		t.Fatalf("LoadToken rotate: %v", err)
	}
	if tok1 == tok2 || len(tok2) != 64 {
		t.Fatalf("rotated token = %q (prev %q), want distinct 64-hex token", tok2, tok1)
	}
	fi, err := os.Stat(filepath.Join(deskDir, "asks", deskweb.TokenName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file stat = (%v, %v), want mode 0600", fi, err)
	}
	srv, err := deskweb.New(deskweb.Options{
		Store:      store,
		DeskDir:    deskDir,
		Token:      tok2,
		AllowHosts: []string{"mymac.tail1234.ts.net"},
		Port:       8765,
	})
	if err != nil {
		t.Fatalf("deskweb.New: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:8765/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated GET / status = %d, want 401 login page", rec.Code)
	}
}

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestDeskServe_ServesLoopbackAndStopsOnCancel(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out syncBuf
	cmd := newServeCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--dir", dir, "--addr", "127.0.0.1:0"})

	done := make(chan error, 1)
	go func() {
		done <- cmd.ExecuteContext(ctx)
	}()

	var openURL, token string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(out.String(), "\n") {
			if rest, ok := strings.CutPrefix(line, "open: "); ok {
				var hasFrag bool
				openURL, token, hasFrag = strings.Cut(rest, "#k=")
				if !hasFrag {
					openURL = ""
				}
				break
			}
		}
		if openURL != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if openURL == "" || len(token) != 64 {
		cancel()
		t.Fatalf("did not print valid open URL and 64-hex key in time; output:\n%s", out.String())
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, openURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		t.Fatalf("GET %s: %v", openURL, err)
	}
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("unauthenticated GET %s status = %d, want 401 login page", openURL, resp.StatusCode)
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("server exit err = %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop on context cancellation")
	}
}

func runWithProbe(t *testing.T, unsafe bool, args ...string) (string, string, int) {
	t.Helper()
	th := theme.Default()
	var asked []theme.Mode
	prev := serveProbeUnsafe
	serveProbeUnsafe = func(m theme.Mode) bool { asked = append(asked, m); return unsafe }
	t.Cleanup(func() { serveProbeUnsafe = prev })

	root := newServeCmd()
	root.Version = "test"
	root.SilenceUsage = true
	root.SilenceErrors = true
	clihost.ClassifyUsageErrors(root)
	root.AddCommand(
		&cobra.Command{Use: "fail", RunE: func(*cobra.Command, []string) error { return errors.New("it broke") }},
		&cobra.Command{Use: "silent", RunE: func(*cobra.Command, []string) error { return clihost.NewSilentCodedError(3) }},
	)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	code := 0
	if err := runRoot(context.Background(), root, th); err != nil {
		code = ExitCode(err)
	}
	if len(asked) != 1 || asked[0] != th.Mode() {
		t.Errorf("%v: probe policy asked %v; want once, for %v", args, asked, th.Mode())
	}
	return out.String(), errOut.String(), code
}

func TestRunRoot_ProbeFreePathMatchesFang(t *testing.T) {
	fangsafetest.AssertProbeFreePathMatchesFang(t, runWithProbe)
}

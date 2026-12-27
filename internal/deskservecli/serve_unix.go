//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskservecli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	osexec "os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/desk/deskweb"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/httpsrv"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

type deskServeOpts struct {
	dir         string
	addr        string
	allowHosts  []string
	rotateToken bool
}

var (
	deskGetenv   = os.Getenv
	deskUserHome = os.UserHomeDir
	deskNow      = time.Now
)

var errHcNotOnPath = errors.New("hc (herdr-core) is not on PATH")

type hcNotifier struct{}

func (hcNotifier) Notify(ctx context.Context, addr, text string) error {
	path, err := osexec.LookPath("hc")
	if err != nil {
		return fmt.Errorf("%w: %w", errHcNotOnPath, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve hc path: %w", termsafe.Error(err))
	}
	a, err := hcadapter.New(exec.NewOSSensitiveRunner(), abs, os.Getenv)
	if err != nil {
		return err
	}
	return a.SendLine(ctx, addr, text)
}

var deskAskNotifier ask.Notifier = hcNotifier{}

func newServeCmd() *cobra.Command {
	var o deskServeOpts
	cmd := &cobra.Command{
		Use:   "forgectl-desk-serve",
		Short: "A local web page to answer the desk's asks (phone-friendly)",
		Long: `serve runs a small web page over the desk: open asks by bucket, snoozed asks,
the queued scripts (read-only, with their sha256), and the recently answered
asks. Each ask takes the responses it allows: done, a reply, a link, or a
snooze. The page reloads itself when the desk changes.

It binds loopback only (127.0.0.1, a free port unless --addr names one) and
prints the address to open, with a per-install key after the #. The key lives
in <desk>/asks/web.token (mode 0600); --rotate-token replaces it and signs out
every browser.

A browser stays signed in for 7 days. Browsers send the page's cookie to every
port on its host, so another server on 127.0.0.1 or the same ts.net name can
see it. The page's Sign out button ends that browser's session on the server,
and any copy of its cookie stops working too, also after a restart.

From a phone, publish the port on your tailnet:

  tailscale serve --bg http://127.0.0.1:PORT

then open https://<machine>.<tailnet>.ts.net/#k=KEY on the phone once, and
pass that host name with --allow-host so the page accepts it.`,
		Example: `  forgectl desk serve
  forgectl desk serve --addr 127.0.0.1:8765 --allow-host mymac.example.ts.net`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDeskServe(cmd, o)
		},
	}
	cmd.Flags().StringVar(&o.dir, "dir", "", "desk directory (default: $DESK_DIR, $CLAUDE_DESK_DIR, then the XDG state dir)")
	cmd.Flags().StringVar(&o.addr, "addr", httpsrv.LoopbackAddr, "loopback address to bind (127.0.0.1:PORT or [::1]:PORT)")
	cmd.Flags().StringArrayVar(&o.allowHosts, "allow-host", nil, "extra Host name to accept, such as the tailscale serve name (repeatable)")
	cmd.Flags().BoolVar(&o.rotateToken, "rotate-token", false, "replace the page's key, signing out every browser")
	return cmd
}

func runDeskServe(cmd *cobra.Command, o deskServeOpts) error {
	if !httpsrv.IsLoopbackAddr(o.addr) {
		return deskUsage("desk serve: --addr %q is not a loopback address; use tailscale serve for remote access", termsafe.SafeLineMax(o.addr, deskQuoteMax))
	}
	for _, h := range o.allowHosts {
		if !validHostName(h) {
			return deskUsage("desk serve: --allow-host %q is not a host name", termsafe.SafeLineMax(h, deskQuoteMax))
		}
	}
	store, deskDir, err := openAskStore(o.dir)
	if err != nil {
		return err
	}
	token, err := deskweb.LoadToken(deskDir, o.rotateToken)
	if err != nil {
		return err
	}
	ln, err := httpsrv.Listen(o.addr)
	if err != nil {
		return fmt.Errorf("desk serve: listen on %s: %w", termsafe.SafeLineMax(o.addr, deskQuoteMax), err)
	}
	port := 0
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		port = ta.Port
	}
	srv, err := deskweb.New(deskweb.Options{Store: store, DeskDir: deskDir, Token: token, AllowHosts: o.allowHosts, Port: port})
	if err != nil {
		_ = ln.Close()
		return err
	}
	banner := fmt.Sprintf("desk: %s\nopen: http://%s/#k=%s\nThe key after # is a password for this page; do not share the address. Ctrl+C stops.\n", termsafe.QuotePath(deskDir), ln.Addr().String(), token)
	if _, err := io.WriteString(cmd.OutOrStdout(), banner); err != nil {
		_ = ln.Close()
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return deskweb.Serve(ctx, ln, srv.Handler())
}

func resolveDeskDir(flag string) (string, error) {
	if flag != "" {
		abs, err := filepath.Abs(flag)
		if err != nil {
			return "", fmt.Errorf("desk: --dir: %w", err)
		}
		return abs, nil
	}
	home, homeErr := deskUserHome()
	dir, err := desk.ResolveDir(deskGetenv, home)
	if err != nil {
		return "", errors.Join(err, homeErr)
	}
	return dir, nil
}

func openAskStore(dirFlag string) (*ask.Store, string, error) {
	dir, err := resolveDeskDir(dirFlag)
	if err != nil {
		return nil, "", err
	}
	s, err := ask.Open(dir, ask.WithNotifier(deskAskNotifier), ask.WithClock(deskNow))
	if err != nil {
		return nil, dir, err
	}
	return s, dir, nil
}

// validHostName accepts a DNS name: labels of letters, digits and hyphens.
func validHostName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	label := 0
	for i := 0; i < len(h); i++ {
		c := h[i]
		switch {
		case c == '.':
			if label == 0 {
				return false
			}
			label = 0
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
			label++
			if label > 63 {
				return false
			}
		default:
			return false
		}
	}
	return label > 0
}

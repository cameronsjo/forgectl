//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/httpsrv"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

const deskServeBinaryName = "forgectl-desk-serve"

// deskServeOpts are `desk serve`'s flags.
type deskServeOpts struct {
	addr        string
	allowHosts  []string
	rotateToken bool
}

// deskServeRuntime is the process boundary for exec'ing forgectl-desk-serve.
// Tests replace it so syscall.Exec never replaces the test binary.
type deskServeRuntime struct {
	executable   func() (string, error)
	evalSymlinks func(string) (string, error)
	lookPath     func(string) (string, error)
	exec         func(string, []string, []string) error
	environ      func() []string
}

var currentDeskServeRuntime = func() deskServeRuntime {
	return deskServeRuntime{
		executable:   os.Executable,
		evalSymlinks: filepath.EvalSymlinks,
		lookPath:     osexec.LookPath,
		exec:         syscall.Exec,
		environ:      os.Environ,
	}
}

func newDeskServeCmd(dir *string, _ module.Deps) *cobra.Command {
	var o deskServeOpts
	cmd := &cobra.Command{
		Use:   "serve",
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
		RunE: func(_ *cobra.Command, _ []string) error {
			return runDeskServe(*dir, o)
		},
	}
	cmd.Flags().StringVar(&o.addr, "addr", httpsrv.LoopbackAddr, "loopback address to bind (127.0.0.1:PORT or [::1]:PORT)")
	cmd.Flags().StringArrayVar(&o.allowHosts, "allow-host", nil, "extra Host name to accept, such as the tailscale serve name (repeatable)")
	cmd.Flags().BoolVar(&o.rotateToken, "rotate-token", false, "replace the page's key, signing out every browser")
	return cmd
}

func runDeskServe(dirFlag string, o deskServeOpts) error {
	if !httpsrv.IsLoopbackAddr(o.addr) {
		return deskUsage("desk serve: --addr %q is not a loopback address; use tailscale serve for remote access", termsafe.SafeLineMax(o.addr, deskQuoteMax))
	}
	for _, h := range o.allowHosts {
		if !validHostName(h) {
			return deskUsage("desk serve: --allow-host %q is not a host name", termsafe.SafeLineMax(h, deskQuoteMax))
		}
	}

	rt := currentDeskServeRuntime()
	binPath, err := resolveDeskServeBinary(rt)
	if err != nil {
		return err
	}

	argv := []string{binPath, "--addr", o.addr}
	if dirFlag != "" {
		argv = append(argv, "--dir", dirFlag)
	}
	for _, h := range o.allowHosts {
		argv = append(argv, "--allow-host", h)
	}
	if o.rotateToken {
		argv = append(argv, "--rotate-token")
	}

	environ := append([]string(nil), rt.environ()...)
	if err := rt.exec(binPath, argv, environ); err != nil {
		return fmt.Errorf("desk serve: exec %s: %w", termsafe.QuotePath(binPath), termsafe.Error(err))
	}
	return nil
}

func resolveDeskServeBinary(rt deskServeRuntime) (string, error) {
	if self, err := rt.executable(); err == nil && filepath.IsAbs(self) {
		if cand := filepath.Join(filepath.Dir(self), deskServeBinaryName); isExecutableFile(cand) {
			return cand, nil
		}
		if rt.evalSymlinks != nil {
			if realSelf, err := rt.evalSymlinks(self); err == nil && filepath.IsAbs(realSelf) {
				if cand := filepath.Join(filepath.Dir(realSelf), deskServeBinaryName); isExecutableFile(cand) {
					return cand, nil
				}
			}
		}
	}
	if path, err := rt.lookPath(deskServeBinaryName); err == nil && filepath.IsAbs(path) && isExecutableFile(path) {
		return path, nil
	}
	return "", fmt.Errorf("desk serve: %s is not installed alongside forgectl or on PATH (install the full forgectl archive/cask, or build ./cmd/%s)", deskServeBinaryName, deskServeBinaryName)
}

func isExecutableFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	fi, err := os.Stat(path) //nolint:gosec // G703: path comes from os.Executable sibling or LookPath
	return err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0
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

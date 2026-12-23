package pr

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// credentialHome is the home directory the `~/` credential paths are read
// against, a seam for tests.
var credentialHome = os.UserHomeDir

// Bounds on one search for links, vars so a test can lower them. Past either
// the review is refused: a link beyond it would go undenied without a word.
var (
	// credentialScanMax is how many directory entries the search reads.
	credentialScanMax = 200_000
	// credentialTargetMax is how many link targets it lists. On Linux each
	// one is a bubblewrap mount for every command: with sandbox-runtime
	// 0.0.84, 1,000 file denies took about a second a command, and 3,000 went
	// past bubblewrap's argument limit, so no command ran.
	credentialTargetMax = 1000
)

// publicCertBundles are the system CA bundles gh verifies TLS with. They hold
// no secret, and a store may link to one (~/.docker/certs.d), so a link to
// exactly one of these files adds no deny. A var for tests.
var publicCertBundles = []string{
	"/etc/ssl/cert.pem",
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
}

// reviewDeniedReads are every path a review denies reads of:
// reviewCredentialPaths as spelled, then what the symlinks in them lead to
// (credentialLinkTargets). held names paths the review itself uses, "" for
// none; a PR review's gh config and CA bundles are always among them.
func reviewDeniedReads(ghHost string, held ...string) ([]credentialPath, error) {
	paths := reviewCredentialPaths(ghHost)
	home, err := credentialHome()
	if err != nil {
		return nil, fmt.Errorf("refusing to build the review's credential denies: find the home directory: %w", err)
	}
	targets, err := credentialLinkTargets(home, paths)
	if err != nil {
		return nil, fmt.Errorf("refusing to build the review's credential denies: %w", err)
	}
	if ghHost != "" {
		held = append(append([]string{}, held...), ghReadPaths(home)...)
	}
	if err := refuseHeldPaths(targets, held); err != nil {
		return nil, err
	}
	return append(paths, targets...), nil
}

// ghReadPaths are the files a PR review's gh reads need: its config dir,
// wherever a variable puts it, the token file in it, which may be a link of
// its own, and the CA bundles TLS is verified with.
func ghReadPaths(home string) []string {
	var out []string
	dirs := []string{filepath.Join(home, ".config", "gh")}
	if v, ok := credentialEnv("XDG_CONFIG_HOME"); ok && filepath.IsAbs(v) {
		dirs = append(dirs, filepath.Join(v, "gh"))
	}
	if v, ok := credentialEnv("GH_CONFIG_DIR"); ok && filepath.IsAbs(v) {
		dirs = append(dirs, v)
	}
	for _, dir := range dirs {
		out = append(out, dir, filepath.Join(dir, "hosts.yml"))
	}
	bundles := publicCertBundles
	for _, name := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := credentialEnv(name); ok && filepath.IsAbs(v) {
			bundles = append(bundles[:len(bundles):len(bundles)], v)
		}
	}
	for _, path := range bundles {
		if _, err := os.Stat(path); err == nil {
			out = append(out, path)
		}
	}
	return out
}

// credentialLinkTargets are the real files and directories that paths reach
// through a symlink and that denying paths as spelled may leave readable
// where they really are (forgectl#1769).
//
// Measured on Linux with Claude Code 2.1.284 and 2.1.357: both the permission
// rules and the sandbox follow a link that is the store itself or a directory
// above it (~/.aws linked from a dotfiles folder), and neither follows a link
// inside a store (~/.kube/config linked from one), whose real file the Read
// tool and a sandboxed `cat` both read. Both kinds are listed, so the first
// does not rest on Claude Code resolving it, on this platform or another.
//
// The answer is a snapshot. A link made after dispatch is not in it, nor is a
// target that appears later, such as one on a volume not mounted yet. The
// reviewer can make neither: the stores are outside what its sandbox may
// write.
func credentialLinkTargets(home string, paths []credentialPath) ([]credentialPath, error) {
	s := &linkScan{seen: map[string]bool{}}
	for _, p := range paths {
		path := p.path
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			path = filepath.Join(home, rest)
		}
		if err := s.add(path, filepath.Clean(path)); err != nil {
			return nil, err
		}
	}
	return s.targets, nil
}

// linkScan collects what symlinks lead to. seen holds the real path of every
// file and directory already covered, so a link cycle ends.
type linkScan struct {
	targets []credentialPath
	seen    map[string]bool
	entries int
}

// add covers whatever is at path, listing its real location when that is not
// spelled, the spelling already denied ("" when there is none). A directory
// is then searched for links of its own.
//
// Something that is missing or that this user may not reach is skipped: the
// reviewer runs as this user and cannot reach it either. A device is skipped
// too, since a store linked to /dev/null holds nothing and denying /dev/null
// would break git (reviewGitEnv points core.hooksPath at it), and so is a
// public CA bundle (publicCertBundles).
func (s *linkScan) add(path, spelled string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return skipUnresolvable(path, err)
	}
	if s.seen[resolved] {
		return nil
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return skipUnresolvable(path, err)
	}
	if info.Mode()&fs.ModeDevice != 0 {
		return nil
	}
	s.seen[resolved] = true
	if resolved != spelled && isPublicCertBundle(resolved) {
		return nil
	}
	if resolved != spelled {
		if len(s.targets) >= credentialTargetMax {
			return fmt.Errorf("the credential stores link to more than %d files and folders, more than the sandbox can deny (stopped at %q); link whole folders instead of single files", credentialTargetMax, path)
		}
		if strings.ContainsAny(resolved, permissionPathMeta) {
			return fmt.Errorf("the credential path %q leads to %q, which holds a character a deny rule reads as a pattern, so it cannot be denied; rename it or remove the link", path, resolved)
		}
		s.targets = append(s.targets, credentialPath{resolved, info.IsDir()})
	}
	if !info.IsDir() {
		return nil
	}
	return s.addLinksIn(resolved)
}

// addLinksIn covers what each symlink under dir, a real path already denied
// with its whole subtree, leads to.
func (s *linkScan) addLinksIn(dir string) error {
	var links []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return skipUnlistable(path, err)
		}
		if s.entries++; s.entries > credentialScanMax {
			return fmt.Errorf("the credential stores hold more than %d files, too many to search for links (stopped in %q)", credentialScanMax, dir)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			links = append(links, path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("search a credential store for links: %w", err)
	}
	for _, link := range links {
		resolved, err := filepath.EvalSymlinks(link)
		if err != nil {
			if err := skipUnresolvable(link, err); err != nil {
				return err
			}
			continue
		}
		if pathWithin(resolved, dir) {
			continue // the deny on dir already covers it
		}
		if err := s.add(link, ""); err != nil {
			return err
		}
	}
	return nil
}

// skipUnlistable decides what an error listing path, a store's directory or
// an entry of one, means. One that is gone is skipped. One this user may not
// list hides which links it holds: when it can still be searched, a link in
// it works for the reviewer too, so the review is refused; otherwise it is
// skipped with a warning, since a directory another user owns, such as one
// `sudo docker` left behind, is on ordinary machines. Anything else refuses.
func skipUnlistable(path string, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.Is(err, fs.ErrPermission):
		if _, statErr := os.Stat(path + string(filepath.Separator) + "."); statErr == nil {
			return fmt.Errorf("%q cannot be listed, so the links in it cannot be denied; make it readable: %w", path, err)
		}
		slog.Warn("Could not look for links in a credential directory; a file one leads to is not denied to the reviewer.", "path", path)
		return nil
	default:
		return err
	}
}

// skipUnresolvable is nil when the system cannot follow path either, as with a
// dangling link or a link loop: then nothing is there for the reviewer to
// read. Any other failure is err, which refuses the review.
func skipUnresolvable(path string, err error) error {
	_, statErr := os.Stat(path)
	for _, gone := range []error{fs.ErrNotExist, fs.ErrPermission, syscall.ENOTDIR, syscall.ELOOP} {
		if errors.Is(statErr, gone) {
			return nil
		}
	}
	return fmt.Errorf("resolve the credential path %q: %w", path, err)
}

// isPublicCertBundle reports whether resolved, a resolved path, is one of
// publicCertBundles.
func isPublicCertBundle(resolved string) bool {
	return slices.ContainsFunc(publicCertBundles, func(bundle string) bool { return resolvedOrSelf(bundle) == resolved })
}

// refuseHeldPaths refuses a review when a link target it must deny is, or
// holds, a path the review itself uses: denying it would break the review
// without a word, and leaving it out would leave the store readable.
func refuseHeldPaths(targets []credentialPath, held []string) error {
	for _, t := range targets {
		for _, h := range held {
			if h != "" && (pathWithin(filepath.Clean(h), t.path) || pathWithin(resolvedViaParent(h), t.path)) {
				return fmt.Errorf("refusing to build the review's credential denies: a credential store links to %q, which is or holds %q, a path the review needs; remove the link or move one of them", t.path, h)
			}
		}
	}
	return nil
}

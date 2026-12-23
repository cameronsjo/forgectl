package pr

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// credentialHome is the home directory the `~/` credential paths are read
// against, a seam for tests.
var credentialHome = os.UserHomeDir

// credentialScanMax bounds how many directory entries one search for links
// reads. A store holding more refuses the review: past the bound a link would
// go undenied without a word. A var so a test can lower it.
var credentialScanMax = 200_000

// reviewDeniedReads are every path a review denies reads of:
// reviewCredentialPaths as spelled, then what the symlinks in them lead to
// (credentialLinkTargets).
func reviewDeniedReads(ghHost string) ([]credentialPath, error) {
	paths := reviewCredentialPaths(ghHost)
	targets, err := credentialLinkTargets(paths)
	if err != nil {
		return nil, fmt.Errorf("refusing to build the review's credential denies: %w", err)
	}
	return append(paths, targets...), nil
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
// The answer is a snapshot. A link made after dispatch is not in it; the
// reviewer cannot make one, since its sandbox denies writes to the stores.
func credentialLinkTargets(paths []credentialPath) ([]credentialPath, error) {
	home, err := credentialHome()
	if err != nil {
		return nil, fmt.Errorf("find the home directory: %w", err)
	}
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
// Something that is missing or that this user may not read is skipped: the
// reviewer runs as this user and cannot read it either. A device is skipped
// too, since a store linked to /dev/null holds nothing and denying /dev/null
// would break git (reviewGitEnv points core.hooksPath at it).
func (s *linkScan) add(path, spelled string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return skipUnresolvable(path, err)
	}
	if s.seen[real] {
		return nil
	}
	info, err := os.Stat(real)
	if err != nil {
		return skipUnresolvable(path, err)
	}
	if info.Mode()&fs.ModeDevice != 0 {
		return nil
	}
	s.seen[real] = true
	if real != spelled {
		if strings.ContainsAny(real, permissionPathMeta) {
			return fmt.Errorf("the credential path %q leads to %q, which holds a character a deny rule reads as a pattern, so it cannot be denied; rename it or remove the link", path, real)
		}
		s.targets = append(s.targets, credentialPath{real, info.IsDir()})
	}
	if !info.IsDir() {
		return nil
	}
	return s.addLinksIn(real)
}

// addLinksIn covers what each symlink under dir, a real path already denied
// with its whole subtree, leads to.
func (s *linkScan) addLinksIn(dir string) error {
	var links []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return nil
			}
			return err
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
		real, err := filepath.EvalSymlinks(link)
		if err != nil {
			if err := skipUnresolvable(link, err); err != nil {
				return err
			}
			continue
		}
		if pathWithin(real, dir) {
			continue // the deny on dir already covers it
		}
		if err := s.add(link, ""); err != nil {
			return err
		}
	}
	return nil
}

// skipUnresolvable is nil when the system cannot follow path either, as with a
// dangling link or a link loop: then nothing is there for the reviewer to
// read. When only the resolution here failed, it is err, which refuses the
// review.
func skipUnresolvable(path string, err error) error {
	if _, statErr := os.Stat(path); statErr != nil {
		return nil //nolint:nilerr // see above: nothing readable is at path
	}
	return fmt.Errorf("resolve the credential path %q: %w", path, err)
}

// refuseHeldPaths refuses a review when a link target it must deny holds a
// directory the review itself works in: denying it would break every command
// the reviewer runs, and leaving it out would leave the store readable.
func refuseHeldPaths(targets []credentialPath, held ...string) error {
	for _, t := range targets {
		for _, h := range held {
			if h != "" && (pathWithin(filepath.Clean(h), t.path) || pathWithin(resolvedViaParent(h), t.path)) {
				return fmt.Errorf("refusing to build the review sandbox: a credential store links to %q, which holds %q, a directory the review needs; remove the link or move one of them", t.path, h)
			}
		}
	}
	return nil
}

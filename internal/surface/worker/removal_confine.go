package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/gitenv"
)

// `git worktree remove` runs a child `git status --ignore-submodules=none` in
// the worktree, with GIT_DIR=<worktree>/.git, and neither is forgectl's to
// change. A process that outlives the workspace can populate a submodule, or
// swap the .git file, after every check and before that child starts; the
// child then runs in a repository whose filter drivers nobody blanked
// (#1340). So the config the remove carries, which git hands down to every
// child, makes git refuse to run in any repository but the ones named here.
//
// confineKey is a boolean every git that reads an index looks up before it
// reads the index, so before any filter can run. It is set to a value that is
// no boolean, on which git dies, and the git dirs listed get a valid value
// back through includeIf "gitdir:", which git evaluates in each process for
// the repository that process runs in. false is git's default for the key.
//
// This decides by git dir. It does not stop a process that can write inside
// the main repository's own .git, which holds the worktree's git dir: that
// process can change the config or the commondir file git reads there.
const (
	confineKey    = "feature.experimental"
	confinePoison = "forgectl-refuses-this-repository"
)

// confineArgs returns the -c options that keep git, and every git it runs, to
// the repositories whose git dirs are gitDirs, each absolute with its
// symbolic links resolved. cleanup removes the config files they name.
//
// git obeys whatever those files hold, so they are in forgectl's private
// state directory, beside the ledger close already trusts, and never in
// TMPDIR, which a sandboxed worker can often write.
//
// It fails closed: a git dir that matches no pattern, or an include file that
// is gone, leaves the key without a valid value.
func confineArgs(gitDirs ...string) (args []string, cleanup func(), err error) {
	base, err := config.LaunchUsageBase()
	if err != nil {
		return nil, nil, err
	}
	parent, err := confineDir(base)
	if err != nil {
		return nil, nil, fmt.Errorf("git config directory: %w", err)
	}
	dir, err := os.MkdirTemp(parent, "remove-")
	if err != nil {
		return nil, nil, err
	}
	remove := func() { _ = os.RemoveAll(dir) }
	defer func() {
		if err != nil {
			remove()
		}
	}()
	section, key, _ := strings.Cut(confineKey, ".")
	const allowed = "allowed"
	if err := os.WriteFile(filepath.Join(dir, allowed), []byte("["+section+"]\n\t"+key+" = false\n"), 0o600); err != nil {
		return nil, nil, err
	}
	// The conditions are in a file, not in -c options: git ends a -c key at
	// its first '=', which a path may hold.
	var conds strings.Builder
	for _, d := range gitDirs {
		if !filepath.IsAbs(d) || strings.ContainsAny(d, "\n\x00") {
			return nil, nil, fmt.Errorf("%w: git dir %q cannot be named in git config", ErrUnsafeWorktreeRoot, d)
		}
		fmt.Fprintf(&conds, "[includeIf \"gitdir:%s\"]\n\tpath = %s\n", configSubsection(globLiteral(d)), allowed)
	}
	confine := filepath.Join(dir, "confine")
	if err := os.WriteFile(confine, []byte(conds.String()), 0o600); err != nil {
		return nil, nil, err
	}
	return []string{"-c", confineKey + "=" + confinePoison, "-c", "include.path=" + confine}, remove, nil
}

// globLiteral escapes what git's wildmatch would read as a pattern in p.
func globLiteral(p string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(p)
}

// configSubsection escapes s for a quoted git config subsection name.
func configSubsection(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

// removalGitDirs returns the git dirs `git worktree remove` of the worktree
// at path has reason to run in: top's own, and the worktree's when it is on
// disk. The worktree's gitfile is checked as InspectWorktree checks it. With
// nothing at path git runs no child there and only prunes its record.
func removalGitDirs(ctx context.Context, run GitRunner, top, path string) ([]string, error) {
	revParse := func(args ...string) (string, error) {
		out, err := gitenv.Run(ctx, run, gitenv.Local, append([]string{"-C", top, "rev-parse"}, args...)...)
		if err != nil {
			return "", fmt.Errorf("worker: read the git dir of %s: %w", top, err)
		}
		// Only the newline git added: a directory's name may end in a space.
		return strings.TrimSuffix(out, "\n"), nil
	}
	own, err := revParse("--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	if own, err = filepath.EvalSymlinks(own); err != nil {
		return nil, fmt.Errorf("worker: resolve the git dir of %s: %w", top, err)
	}
	dirs := []string{own}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return dirs, nil
	} else if err != nil {
		return nil, fmt.Errorf("worker: check %s: %w", path, err)
	}
	common, err := revParse("--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	gitDir, err := checkGitFile(common, path)
	if err != nil {
		return nil, err
	}
	return append(dirs, gitDir), nil
}

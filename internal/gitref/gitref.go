// Package gitref checks out a git revision into a temporary worktree.
package gitref

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Checkout creates a detached worktree of ref for the repository containing
// dir. It returns the directory inside the worktree that corresponds to dir,
// and a cleanup function that removes the worktree.
func Checkout(dir, ref string) (string, func(), error) {
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", nil, fmt.Errorf("%s is not inside a git repository: %w", dir, err)
	}
	prefix, err := git(dir, "rev-parse", "--show-prefix")
	if err != nil {
		return "", nil, err
	}
	if _, err := git(top, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return "", nil, fmt.Errorf("unknown git revision %q", ref)
	}

	parent, err := os.MkdirTemp("", "wirecheck-")
	if err != nil {
		return "", nil, err
	}
	wt := filepath.Join(parent, "src")
	if _, err := git(top, "worktree", "add", "--detach", wt, ref); err != nil {
		os.RemoveAll(parent)
		return "", nil, err
	}
	cleanup := func() {
		git(top, "worktree", "remove", "--force", wt)
		os.RemoveAll(parent)
		git(top, "worktree", "prune")
	}
	return filepath.Join(wt, filepath.FromSlash(prefix)), cleanup, nil
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

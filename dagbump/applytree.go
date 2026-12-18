package dagbump

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// apply releases each unit from a worktree of origin's default branch,
// beside the user's clone, so nothing in the clone can reach a release.
// Say agni's clone is in dev mode: its go.work points at local clones, and
// its pre-push hook refuses a push until dev push pins them. The worktree
// has neither, so the tests build against the go.mod requires and the push
// goes through. Uncommitted files in the clone don't block, and a failed
// unit's edits land in the worktree instead of the clone (issue 143).

// applyTreeDir puts the worktree beside the clone, at the same depth, so a
// relative replace in a go.mod still finds its folder. In a <repo>/<branch>
// layout, such as agni/main, it is agni/dagbump-apply.
func applyTreeDir(clone, project string) string {
	parent := filepath.Dir(clone)
	if strings.EqualFold(filepath.Base(parent), project) {
		return filepath.Join(parent, "dagbump-apply")
	}
	return filepath.Join(parent, project+"-dagbump-apply")
}

// openApplyTree returns the worktree for a unit of project, detached at
// origin's default branch. fresh makes a new one, removing any left from an
// earlier run. Otherwise it reuses the one a failed run kept, which holds
// that run's update commit or unpushed release.
func openApplyTree(clone, project string, fresh bool, out io.Writer) (string, error) {
	dir := applyTreeDir(clone, project)
	def := defaultBranch(clone)
	if isDir(dir) {
		if !isWorktreeOf(clone, dir) {
			return "", fmt.Errorf("%s exists and isn't a worktree of %s; move it away so apply can release from a clean tree there", CompactPath(dir), CompactPath(clone))
		}
		if !fresh {
			fmt.Fprintf(out, "  # going on in %s, kept from the failed run\n", CompactPath(dir))
			return dir, nil
		}
		if _, err := git(clone, "worktree", "remove", "--force", dir); err != nil {
			return "", err
		}
	}
	if _, err := git(clone, "fetch", "--quiet", "origin", def); err != nil {
		return "", err
	}
	git(clone, "worktree", "prune")
	if _, err := git(clone, "worktree", "add", "--detach", dir, "origin/"+def); err != nil {
		return "", err
	}
	fmt.Fprintf(out, "  # releasing from %s, a clean worktree of origin/%s\n", CompactPath(dir), def)
	return dir, nil
}

// closeApplyTree removes the worktree after a unit succeeds. Then it
// fast-forwards the clone to origin's default branch, so the user's
// checkout has the release commit, when the clone is on that branch with
// no uncommitted changes to tracked files.
func closeApplyTree(clone, dir string, out io.Writer) {
	if _, err := git(clone, "worktree", "remove", "--force", dir); err != nil {
		fmt.Fprintf(out, "  # warning: %v\n", err)
	}
	def := defaultBranch(clone)
	if b, _ := git(clone, "branch", "--show-current"); b != def {
		return
	}
	if st, err := git(clone, "status", "--porcelain", "--untracked-files=no"); err != nil || st != "" {
		fmt.Fprintf(out, "  # %s has uncommitted changes, so it stays behind origin/%s\n", CompactPath(clone), def)
		return
	}
	if _, err := git(clone, "fetch", "--quiet", "origin", def); err != nil {
		return
	}
	if _, err := git(clone, "merge", "--ff-only", "--quiet", "origin/"+def); err != nil {
		fmt.Fprintf(out, "  # %s can't fast-forward to origin/%s: %v\n", CompactPath(clone), def, err)
	}
}

func isWorktreeOf(clone, dir string) bool {
	list, err := git(clone, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	real := realDir(dir)
	for _, line := range strings.Split(list, "\n") {
		if wt, ok := strings.CutPrefix(line, "worktree "); ok && realDir(wt) == real {
			return true
		}
	}
	return false
}

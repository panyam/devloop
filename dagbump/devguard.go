package dagbump

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DevGuardMarker starts the guard block in a pre-push hook. InstallDevGuard
// looks for it, and panyam/ci-actions's local-ci shim writes the same block.
const DevGuardMarker = "# dagbump dev guard (panyam/devloop#131)"

// DevGuardBlock is the shell the pre-push hook runs. Outside dev mode it does
// nothing. In dev mode it runs dagbump dev check, with git's hook variables
// unset, since the check runs git in the linked clones too.
const DevGuardBlock = DevGuardMarker + `
if [ -f "$(git rev-parse --git-path dagbump-dev.json)" ]; then
  command -v dagbump >/dev/null || { echo "dagbump dev guard: this worktree is in dev mode, but dagbump isn't on PATH. git push --no-verify skips the guard." >&2; exit 1; }
  (unset $(git rev-parse --local-env-vars); dagbump dev check </dev/null) || exit 1
fi
`

// InstallDevGuard makes the pre-push hook of the repo at dir run the guard
// block. With no hook, it runs scripts/local-ci install-hook when the repo
// has one, and otherwise writes a hook holding just the block. It adds the
// block after the shebang of a shell hook that lacks it. It refuses a tracked
// hook, which every clone shares, and a hook that isn't a shell script. It returns a note on what it did, or "" when the hook already
// ran the guard.
func InstallDevGuard(dir string, r *Runner) (string, error) {
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	// git rev-parse --git-path ignores core.hooksPath, which git resolves
	// against the top of the work tree.
	hook, _ := git(dir, "config", "core.hooksPath")
	if hook != "" {
		hook = filepath.Join(ExpandPath(hook), "pre-push")
	} else if hook, err = git(dir, "rev-parse", "--git-path", "hooks/pre-push"); err != nil {
		return "", err
	}
	if !filepath.IsAbs(hook) {
		hook = filepath.Join(top, hook)
	}
	show := relOrAbs(top, hook)
	installed := false
	data, err := os.ReadFile(hook)
	if os.IsNotExist(err) {
		if _, serr := os.Stat(filepath.Join(top, "scripts", "local-ci")); serr == nil {
			if err := r.Step(top, "scripts/local-ci install-hook"); err != nil {
				return "", err
			}
			if r.DryRun {
				return "install the local-ci pre-push hook, then add the dev guard to it", nil
			}
			installed = true
			data, err = os.ReadFile(hook)
		}
	}
	if os.IsNotExist(err) {
		if r.DryRun {
			return "write a pre-push hook that runs the dev guard", nil
		}
		if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+DevGuardBlock), 0o755); err != nil {
			return "", err
		}
		return "wrote " + show + " to run the dev guard", nil
	} else if err != nil {
		return "", err
	}
	text := string(data)
	if strings.Contains(text, DevGuardMarker) {
		if installed {
			return "installed local-ci's hook at " + show + "; it runs the dev guard", nil
		}
		return "", nil
	}
	refuse := func(why string) error {
		return fmt.Errorf("%s %s, so add the dev guard to it by hand:\n%s", CompactPath(hook), why, DevGuardBlock)
	}
	if _, err := git(top, "ls-files", "--error-unmatch", hook); err == nil {
		return "", refuse("is tracked")
	}
	first, rest, _ := strings.Cut(text, "\n")
	if !isShellShebang(first) {
		return "", refuse("isn't a shell script")
	}
	if r.DryRun {
		return "add the dev guard to " + CompactPath(hook), nil
	}
	if err := os.WriteFile(hook, []byte(first+"\n"+DevGuardBlock+rest), 0o755); err != nil {
		return "", err
	}
	if installed {
		return "installed local-ci's hook at " + show + " and added the dev guard", nil
	}
	return "added the dev guard to " + show, nil
}

func isShellShebang(line string) bool {
	switch strings.TrimSpace(line) {
	case "#!/bin/sh", "#!/bin/bash", "#!/usr/bin/env sh", "#!/usr/bin/env bash":
		return true
	}
	return false
}

package forgemirror

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// git runs git in dir. extra goes before the subcommand (such as -c
// options), env is added to the environment. Lines the remote prints
// ("remote: ...") are dropped from the error.
func git(dir string, extra, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append(append([]string{}, extra...), args...)...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		var keep []string
		for _, line := range strings.Split(errb.String(), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "remote:") {
				keep = append(keep, line)
			}
		}
		return out.String(), fmt.Errorf("git %s: %v: %s", args[0], err, strings.Join(keep, "; "))
	}
	return out.String(), nil
}

// mirrorGit runs git in dir with t's token offered by a credential helper.
// The token travels in the environment, so it never shows in ps.
func mirrorGit(t *Target, dir string, args ...string) (string, error) {
	extra := []string{"-c", "credential.helper=", "-c",
		`credential.helper=!f() { echo "username=$MIRROR_USER"; echo "password=$MIRROR_TOKEN"; }; f`}
	return git(dir, extra, []string{"MIRROR_USER=" + t.User, "MIRROR_TOKEN=" + t.token}, args...)
}

// fetch brings the bare copy of owner/name up to date with url's branches
// and tags, creating it on first use.
func fetch(dir, url string) error {
	if _, err := os.Stat(dir); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for _, args := range [][]string{
			{"init", "-q", "--bare"},
			{"remote", "add", "origin", url},
			{"config", "--replace-all", "remote.origin.fetch", "+refs/heads/*:refs/heads/*"},
			{"config", "--add", "remote.origin.fetch", "+refs/tags/*:refs/tags/*"},
		} {
			if _, err := git(dir, nil, nil, args...); err != nil {
				os.RemoveAll(dir)
				return err
			}
		}
	}
	_, err := git(dir, nil, nil, "fetch", "-q", "--prune", "origin")
	return err
}

// localRefs reads the bare copy's branches and tags.
func localRefs(dir string) (map[string]string, error) {
	out, err := git(dir, nil, nil, "for-each-ref", "--format=%(objectname)%09%(refname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, err
	}
	return parseRefs(out), nil
}

// remoteRefs reads the mirror's branches and tags.
func remoteRefs(t *Target, dir, url string) (map[string]string, error) {
	out, err := mirrorGit(t, dir, "ls-remote", url, "refs/heads/*", "refs/tags/*")
	if err != nil {
		return nil, err
	}
	return parseRefs(out), nil
}

func hasCommit(dir, sha string) bool {
	_, err := git(dir, nil, nil, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

func isAncestor(dir, a, b string) bool {
	_, err := git(dir, nil, nil, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

func countCommits(dir, from, to string) int {
	out, err := git(dir, nil, nil, "rev-list", "--count", from+".."+to)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

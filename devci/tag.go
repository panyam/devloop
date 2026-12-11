package devci

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// TagResult is what happened after a main job passed: the version tags make tag-next made, or
// why it didn't run.
type TagResult struct {
	Tags   []string `json:"tags,omitempty"`   // the version tags at Commit after tag-next
	Commit string   `json:"commit,omitempty"` // the version commit tag-next pushed
	Note   string   `json:"note,omitempty"`   // why nothing was tagged, or how tag-next failed
	Log    string   `json:"log,omitempty"`
}

// tagNextWait bounds make tag-next. A release with npm publishing can take minutes.
const tagNextWait = 15 * time.Minute

// tagNext runs after a main job passes. When the job's commit is still the branch head on
// origin and no version tag points at it, it runs the commit's make tag-next in a fresh
// worktree, with LOCAL_CI_BRANCH naming the branch to push. tag-next makes the version commit
// and its tags; the next Scan sees that commit and records it as skipped.
func (q *Queue) tagNext(ctx context.Context, j *Job) {
	res := q.tagNextResult(ctx, j)
	q.mu.Lock()
	j.Tagged = &res
	q.saveLocked()
	q.mu.Unlock()
}

func (q *Queue) tagNextResult(ctx context.Context, j *Job) TagResult {
	// The run's folder can be a worktree that's gone, such as the one a branch was pushed from.
	dir := q.cloneFor(j.Repo, j.Dir)
	if dir == "" {
		return TagResult{Note: "no clone of " + j.Repo + " here any more"}
	}
	head, err := remoteHead(dir, j.Branch)
	if err != nil {
		return TagResult{Note: "couldn't read origin's " + j.Branch + ": " + err.Error()}
	}
	if head != j.SHA {
		return TagResult{Note: fmt.Sprintf("%s moved on to %s, which gets its own run", j.Branch, short(head))}
	}
	git(dir, "fetch", "-q", "--tags", "origin")
	for _, t := range tagsAt(dir, j.SHA) {
		if versionTag.MatchString(t) {
			return TagResult{Note: "already tagged " + t}
		}
	}

	wt := filepath.Join(q.opts.Root, "wt", strings.ReplaceAll(j.Repo, "/", "_"), fmt.Sprintf("%d-%s-tag", j.ID, short(j.SHA)))
	_ = os.RemoveAll(wt)
	if out, err := git(dir, "worktree", "add", "-q", "--detach", wt, j.SHA); err != nil {
		return TagResult{Note: "couldn't check out " + short(j.SHA) + ": " + strings.TrimSpace(out)}
	}
	defer git(dir, "worktree", "remove", "--force", wt)
	if exec.Command("make", "-C", wt, "-n", "tag-next").Run() != nil {
		return TagResult{Note: "no make tag-next at " + short(j.SHA)}
	}

	res := TagResult{Log: filepath.Join(j.Artifacts, "tag-next.log")}
	os.MkdirAll(j.Artifacts, 0o755)
	logf, err := os.Create(res.Log)
	if err != nil {
		return TagResult{Note: err.Error()}
	}
	defer logf.Close()
	tctx, cancel := context.WithTimeout(ctx, tagNextWait)
	defer cancel()
	cmd := exec.CommandContext(tctx, "make", "tag-next")
	cmd.Dir = wt
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.Env = append(cleanEnv(), "LOCAL_CI_BRANCH="+j.Branch, "LOCAL_CI_SHA="+j.SHA)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		res.Note = "make tag-next failed: " + err.Error()
		return res
	}

	newHead, err := remoteHead(dir, j.Branch)
	if err != nil {
		res.Note = "couldn't read origin's " + j.Branch + " after make tag-next: " + err.Error()
		return res
	}
	git(dir, "fetch", "-q", "--tags", "origin", j.Branch)
	// The tag can be on the green commit itself, in a repo with no version file, or below the new
	// head: oneauth's release pushes a second commit that restores in-repo replaces. The checks
	// above returned if the green commit had a version tag already, so any there now is new.
	commits := []string{j.SHA}
	if newHead != j.SHA {
		pushed, _ := git(dir, "rev-list", j.SHA+".."+newHead)
		commits = append(commits, strings.Fields(pushed)...)
	}
	for _, c := range commits {
		for _, t := range tagsAt(dir, c) {
			if versionTag.MatchString(t) {
				res.Tags = append(res.Tags, t)
			}
		}
	}
	res.Commit = newHead
	switch {
	case len(res.Tags) > 0:
	case newHead == j.SHA:
		res.Commit, res.Note = "", "make tag-next tagged nothing; its log says why"
	default:
		res.Note = "make tag-next pushed " + short(newHead) + " without a version tag"
	}
	return res
}

func remoteHead(dir, branch string) (string, error) {
	out, err := git(dir, "ls-remote", "origin", "refs/heads/"+branch)
	if err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(out))
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return "", fmt.Errorf("no branch %s on origin", branch)
	}
	return f[0], nil
}

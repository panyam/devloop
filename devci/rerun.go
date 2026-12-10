package serve

import (
	"errors"
	"fmt"
)

// Rerun queues a fresh run of finished run id: the same commit, branch and kind. It's for a
// run that failed for a reason outside the commit, such as Docker not running. When the run's
// folder is gone, as after a worktree is removed, it uses another clone of the repo. A push
// run's runner must still pass the allowlist, and on a branch other than the default it's
// refused when a newer commit there has a run.
func (q *Queue) Rerun(id int) (Job, error) {
	j, ok := q.Job(id)
	if !ok {
		return Job{}, fmt.Errorf("no run %d", id)
	}
	if !j.Done() {
		return Job{}, errors.New("the run hasn't finished")
	}
	req := j.Request
	// On a branch other than the default, this run would cancel a newer commit's, so it's
	// refused. The default branch's runs never cancel each other.
	if j.Kind == KindPush && j.Branch != "" && j.Branch != defaultBranch(j.Dir) {
		for _, o := range q.Jobs() {
			if o.ID > j.ID && o.Repo == j.Repo && o.Branch == j.Branch && o.Kind == KindPush && o.SHA != j.SHA {
				return Job{}, fmt.Errorf("%s has a newer commit, in run #%d", j.Branch, o.ID)
			}
		}
	}
	if defaultBranch(req.Dir) == "" {
		dir := ""
		for _, w := range q.candidates() {
			if w.Repo == req.Repo {
				dir = w.Dir
			}
		}
		if dir == "" {
			return Job{}, fmt.Errorf("%s has no clone here any more", req.Repo)
		}
		req.Dir = dir
	}
	if req.Kind == KindPush {
		if err := q.checkRunner(req.Runner); err != nil {
			return Job{}, err
		}
	}
	n := q.add(req)
	got, _ := q.Job(n.ID)
	return got, nil
}

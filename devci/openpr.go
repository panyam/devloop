package devci

import (
	"errors"
	"fmt"
	"strings"
)

// OpenPR opens a pull request for push run id's branch into the repo's default branch, with the
// commit's subject as its title and the rest of its message as the body. It's for a branch
// pushed without a PR. A run on the default branch, a heavy or main run, or a commit GitHub
// already has in a PR is refused.
func (q *Queue) OpenPR(id int) (PR, error) {
	j, ok := q.Job(id)
	if !ok {
		return PR{}, fmt.Errorf("no run %d", id)
	}
	if j.Kind != KindPush || j.Branch == "" {
		return PR{}, errors.New("only a pushed branch's run can open a PR")
	}
	dir := q.cloneFor(j.Repo, j.Dir)
	if dir == "" {
		return PR{}, fmt.Errorf("%s has no clone here any more", j.Repo)
	}
	base := defaultBranch(dir)
	if base == "" || j.Branch == base {
		return PR{}, fmt.Errorf("%s is the default branch", j.Branch)
	}
	// The page may be stale: ask GitHub before opening a second PR.
	if info, err := q.gh.Commit(j.Repo, j.SHA); err == nil && len(info.PRs) > 0 {
		return PR{}, fmt.Errorf("%s is already in #%d", short(j.SHA), info.PRs[0].Number)
	}
	msg, err := git(dir, "log", "-1", "--format=%B", j.SHA)
	if err != nil {
		return PR{}, fmt.Errorf("reading %s's message: %s", short(j.SHA), strings.TrimSpace(msg))
	}
	title, body, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	pr, err := q.gh.CreatePR(j.Repo, j.Branch, base, title, strings.TrimSpace(body))
	if err != nil {
		return PR{}, err
	}
	q.mu.Lock()
	var p *Job
	for _, x := range q.jobs {
		if x.ID == id {
			p = x
		}
	}
	q.mu.Unlock()
	if p != nil {
		q.link(p)
	}
	return pr, nil
}

// canOpenPR reports whether a run's row offers Open PR: a push run on a branch other than its
// repo's default, linked to GitHub, and in no PR.
func canOpenPR(j Job, defaultBranch string) bool {
	return j.Kind == KindPush && j.Branch != "" && defaultBranch != "" && j.Branch != defaultBranch &&
		!j.Linked.IsZero() && len(j.PRs) == 0
}

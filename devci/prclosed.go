package devci

import "fmt"

// dropClosedPRRuns supersedes the unfinished runs of branches whose newest PR has merged or
// closed. A merge doesn't push to the PR's branch, so Enqueue never supersedes them, and their
// result can no longer gate anything. A run counts when its commit is the PR's head, or when it
// was queued before the PR merged. A push after that, before a new PR, keeps its run.
//
// It asks GitHub only when the repo has an unfinished run off its default branch.
func (q *Queue) dropClosedPRRuns(repo string) {
	q.mu.Lock()
	dirs := map[string]bool{}
	for _, j := range q.jobs {
		if j.Repo == repo && !j.Done() && j.Kind != KindHeavy && j.Branch != "" {
			dirs[j.Dir] = true
		}
	}
	q.mu.Unlock()
	if len(dirs) == 0 {
		return
	}
	defaults := map[string]string{}
	for dir := range dirs {
		defaults[dir] = defaultBranch(dir)
	}
	prs, err := q.gh.PRs(repo)
	if err != nil {
		return
	}
	newest := map[string]PRInfo{} // PRs come most recently updated first
	for _, pr := range prs {
		if _, ok := newest[pr.Branch]; !ok {
			newest[pr.Branch] = pr
		}
	}

	q.mu.Lock()
	var dropped []*Job
	for _, j := range q.jobs {
		if j.Repo != repo || j.Done() || j.Kind == KindHeavy || j.Branch == "" || j.Branch == defaults[j.Dir] {
			continue
		}
		pr, ok := newest[j.Branch]
		if !ok || pr.State == "open" {
			continue
		}
		if j.SHA != pr.Head && !(pr.State == "merged" && j.Enqueued.Before(pr.MergedAt)) {
			continue
		}
		by := pr.Merge
		if by == "" {
			by = pr.Head
		}
		q.supersedeLocked(j, by, fmt.Sprintf("PR #%d %s", pr.Number, pr.State))
		dropped = append(dropped, j)
	}
	if len(dropped) > 0 {
		q.saveLocked()
	}
	q.mu.Unlock()
	for _, j := range dropped {
		q.post(j, "error", j.Err)
		q.finishCheck(j)
	}
}

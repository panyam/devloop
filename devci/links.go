package serve

import (
	"strings"
	"time"
)

// PR is a pull request that contains a job's commit: its head, or merged with it.
type PR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"` // open, closed or merged
	URL    string `json:"url"`
}

// Check is one of GitHub's own results for a commit: a check run, such as CodeQL or a workflow
// job, or a commit status other than ci/local. A release's heavy jobs run on its tag, so they
// show up here on the release commit.
type Check struct {
	Name  string `json:"name"`
	State string `json:"state"` // queued, in_progress, success, failure, skipped, ...
	URL   string `json:"url,omitempty"`
}

// CommitInfo is what GitHub knows about a commit beyond ci/local.
type CommitInfo struct {
	PRs    []PR
	Checks []Check
}

// linkEvery bounds how often a run page asks GitHub again.
const linkEvery = 30 * time.Second

// link fetches the job's PRs, checks and tags, and saves them. Errors leave the last values.
func (q *Queue) link(j *Job) {
	info, err := q.gh.Commit(j.Repo, j.SHA)
	tags := tagsAt(q.cloneFor(j.Repo, j.Dir), j.SHA)
	q.mu.Lock()
	defer q.mu.Unlock()
	if err == nil {
		j.PRs, j.Checks = info.PRs, info.Checks
	}
	if tags != nil {
		j.Tags = tags
	}
	j.Linked = time.Now()
	q.saveLocked()
}

// Relink refreshes a job's links when they're older than linkEvery, and returns the job.
func (q *Queue) Relink(id int) (Job, bool) {
	j, ok := q.Job(id)
	if !ok || time.Since(j.Linked) < linkEvery {
		return j, ok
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
	return q.Job(id)
}

// backfillLinks links finished runs that never were, such as runs from before the daemon linked
// runs, newest first. It runs in the background from Start, one run at a time.
func (q *Queue) backfillLinks() {
	for _, j := range q.Jobs() {
		if !j.Done() || !j.Linked.IsZero() {
			continue
		}
		q.mu.Lock()
		var p *Job
		for _, x := range q.jobs {
			if x.ID == j.ID {
				p = x
			}
		}
		q.mu.Unlock()
		if p != nil {
			q.link(p)
		}
	}
}

// tagsAt lists the clone's tags at sha. A release pushes its tags after the commit, so a run on a
// release commit usually finds them by the time it ends.
func tagsAt(dir, sha string) []string {
	out, err := git(dir, "tag", "--points-at", sha)
	if err != nil {
		return nil
	}
	tags := []string{}
	for _, t := range strings.Fields(out) {
		tags = append(tags, t)
	}
	return tags
}

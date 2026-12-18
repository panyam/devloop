package devci

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"
)

// overflowGuard is the clause a guarded job adds so a dispatched run runs in local mode:
//
//	if: vars.CI_MODE != 'local' || github.event.pull_request.head.repo.fork || github.event_name == 'workflow_dispatch'
const overflowGuard = "github.event_name == 'workflow_dispatch'"

// overflowWorkflow reports whether devci can send a run to the workflow file: it runs on pull
// requests or pushes, a dispatch can start it, it isn't a release workflow, and its local-mode
// guard lets a dispatched run through.
func overflowWorkflow(file, body string) bool {
	_, on := workflowOn(file, body)
	return on["workflow_dispatch"] && (on["pull_request"] || on["push"]) && !on["release"] &&
		strings.Contains(body, "vars.CI_MODE != 'local'") && strings.Contains(body, overflowGuard)
}

// overflowLoop sends runs that waited past OverflowAfter to GitHub, and follows the runs it
// sent, every OverflowEvery. It also follows sent runs when OverflowAfter is zero, so a run
// sent before a restart still gets its status.
func (q *Queue) overflowLoop(ctx context.Context) {
	defer q.wg.Done()
	t := time.NewTicker(q.opts.OverflowEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if q.opts.OverflowAfter > 0 {
			for _, j := range q.overflowDue() {
				q.send(j)
			}
		}
		q.followSent()
	}
}

// overflowDue lists the push runs queued longer than OverflowAfter that devci hasn't ruled out.
// Main runs stay local, since a passing one tags the next release, and heavy runs have their
// own worker.
func (q *Queue) overflowDue() []*Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	var due []*Job
	for _, j := range q.jobs {
		if j.State == Queued && j.Kind == KindPush && j.Branch != "" && j.StayLocal == "" &&
			!j.QueuedAt.IsZero() && time.Since(j.QueuedAt) >= q.opts.OverflowAfter {
			due = append(due, j)
		}
	}
	return due
}

// send dispatches j's workflows on its branch, when its repo is public, a workflow at its
// commit opts in, and the branch on GitHub is still at its commit. Otherwise it records why
// the run stays local.
func (q *Queue) send(j *Job) {
	stay := func(why string) {
		q.mu.Lock()
		j.StayLocal = why
		q.saveLocked()
		q.mu.Unlock()
	}
	if public, err := q.gh.Public(j.Repo); err != nil {
		stay("couldn't read the repo's visibility: " + err.Error())
		return
	} else if !public {
		stay("private repo; GitHub bills its Actions minutes")
		return
	}
	files := q.overflowFiles(j)
	if len(files) == 0 {
		stay("no workflow opts in to overflow")
		return
	}
	if head, err := q.gh.BranchHead(j.Repo, j.Branch); err != nil || head != j.SHA {
		stay("the branch moved on GitHub")
		return
	}
	q.mu.Lock()
	if j.State != Queued {
		q.mu.Unlock()
		return
	}
	j.State, j.Sent, j.GitHub = OnGitHub, time.Now(), files
	q.saveLocked()
	q.mu.Unlock()
	for _, f := range files {
		if err := q.gh.Dispatch(j.Repo, f, j.Branch); err != nil {
			q.mu.Lock()
			j.State, j.StayLocal = Queued, fmt.Sprintf("dispatching %s: %v", f, err)
			q.saveLocked()
			q.mu.Unlock()
			q.wakeWorker(j)
			return
		}
	}
	q.post(j, "pending", "running on GitHub Actions; "+q.opts.Host+"'s queue was full")
}

// overflowFiles lists the workflows at j's commit that a run can go to.
func (q *Queue) overflowFiles(j *Job) []string {
	dir := q.cloneFor(j.Repo, j.Dir)
	out, err := git(dir, "ls-tree", "--name-only", j.SHA, ".github/workflows/")
	if err != nil {
		return nil
	}
	var files []string
	for _, p := range strings.Fields(out) {
		if ext := path.Ext(p); ext != ".yml" && ext != ".yaml" {
			continue
		}
		body, err := git(dir, "show", j.SHA+":"+p)
		if err == nil && overflowWorkflow(path.Base(p), body) {
			files = append(files, path.Base(p))
		}
	}
	return files
}

// sentStartWait is how long GitHub may take to start a dispatched workflow before devci takes
// the run back.
const sentStartWait = 5 * time.Minute

// followSent reads the GitHub runs of each sent run. Once every dispatched workflow has
// finished, the run passes when all of them did, and ci/local says so. A workflow GitHub never
// started sends the run back to the local queue. A superseded run's GitHub runs get cancelled.
func (q *Queue) followSent() {
	q.mu.Lock()
	var sent []*Job
	for _, j := range q.jobs {
		if j.State == OnGitHub || (j.State == Superseded && len(j.GitHub) > 0 && !j.Cancelled) {
			sent = append(sent, j)
		}
	}
	q.mu.Unlock()
	for _, j := range sent {
		all, err := q.gh.WorkflowRuns(j.Repo, j.SHA)
		if err != nil {
			continue
		}
		runs := latestRuns(all, j.GitHub, j.Sent)
		q.mu.Lock()
		j.GitHubRuns = runs
		superseded := j.State == Superseded
		q.mu.Unlock()
		if superseded {
			for _, r := range runs {
				if !runFinished(r.State) {
					q.gh.CancelRun(j.Repo, r.ID)
				}
			}
			q.mu.Lock()
			j.Cancelled = true
			q.saveLocked()
			q.mu.Unlock()
			continue
		}
		if len(runs) < len(j.GitHub) {
			if time.Since(j.Sent) > sentStartWait {
				q.mu.Lock()
				if j.State == OnGitHub {
					j.State, j.StayLocal = Queued, "GitHub didn't start every dispatched workflow"
					q.saveLocked()
				}
				q.mu.Unlock()
				q.wakeWorker(j)
			}
			continue
		}
		passed, done := true, true
		var failed []string
		for _, r := range runs {
			switch {
			case !runFinished(r.State):
				done = false
			case r.State != "success" && r.State != "skipped" && r.State != "neutral":
				passed = false
				failed = append(failed, r.File)
			}
		}
		if !done {
			continue
		}
		if passed {
			q.finish(j, Passed, "passed on GitHub Actions")
			q.post(j, "success", "passed on GitHub Actions")
		} else {
			why := "failed on GitHub Actions: " + strings.Join(failed, ", ")
			q.finish(j, Failed, why)
			q.post(j, "failure", why)
		}
		q.finishCheck(j)
		q.link(j)
	}
}

// latestRuns keeps the newest run of each file in files that GitHub created after sent, less a
// minute for clock skew.
func latestRuns(all []WorkflowRun, files []string, sent time.Time) []WorkflowRun {
	want := map[string]bool{}
	for _, f := range files {
		want[f] = true
	}
	newest := map[string]WorkflowRun{}
	for _, r := range all {
		if want[r.File] && r.Created.After(sent.Add(-time.Minute)) && r.Created.After(newest[r.File].Created) {
			newest[r.File] = r
		}
	}
	var out []WorkflowRun
	for _, f := range files {
		if r, ok := newest[f]; ok {
			out = append(out, r)
		}
	}
	return out
}

// runFinished reports whether a workflow run's state is a conclusion.
func runFinished(state string) bool {
	switch state {
	case "queued", "in_progress", "waiting", "requested", "pending", "":
		return false
	}
	return true
}

// wakeWorker hands a run that came back from GitHub to the light workers again. A worker skips
// a copy of it that's no longer queued.
func (q *Queue) wakeWorker(j *Job) {
	q.ready <- j
}

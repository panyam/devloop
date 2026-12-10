package serve

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// RunHeavyHere queues make ci-heavy on this machine for the commit of run id. The heavy job
// posts ci/local-heavy, and runs in a lane of its own, one at a time. A commit with a heavy job
// still queued or running gets that job back, not a second one.
func (q *Queue) RunHeavyHere(id int) (Job, error) {
	j, ok := q.Job(id)
	if !ok {
		return Job{}, fmt.Errorf("no run %d", id)
	}
	if j.Kind == KindHeavy {
		return Job{}, errors.New("this is a heavy run already")
	}
	for _, o := range q.Jobs() {
		if o.Kind == KindHeavy && o.Repo == j.Repo && o.SHA == j.SHA && !o.Done() {
			return o, nil
		}
	}
	dir := q.cloneFor(j.Repo, j.Dir)
	if dir == "" {
		return Job{}, fmt.Errorf("%s has no clone here any more", j.Repo)
	}
	h := q.add(Request{Dir: dir, Repo: j.Repo, SHA: j.SHA, Branch: j.Branch, Kind: KindHeavy})
	got, _ := q.Job(h.ID)
	return got, nil
}

// uploadSARIF sends every .sarif file in a finished heavy job's artifacts to code scanning, on
// the run's branch, so alerts from a local CodeQL run land in the Security tab as GitHub's do.
func (q *Queue) uploadSARIF(j *Job) {
	var sent, errs []string
	filepath.WalkDir(j.Artifacts, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".sarif" {
			return nil
		}
		rel, _ := filepath.Rel(j.Artifacts, p)
		if err := q.gh.UploadSARIF(j.Repo, j.SHA, "refs/heads/"+j.Branch, p); err != nil {
			errs = append(errs, rel+": "+err.Error())
		} else {
			sent = append(sent, rel)
		}
		return nil
	})
	if len(sent)+len(errs) == 0 {
		return
	}
	q.mu.Lock()
	j.SARIF, j.SARIFErr = sent, strings.Join(errs, "; ")
	q.saveLocked()
	q.mu.Unlock()
}

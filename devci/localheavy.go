package serve

import (
	"errors"
	"fmt"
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
	h := q.add(Request{Dir: j.Dir, Repo: j.Repo, SHA: j.SHA, Branch: j.Branch, Kind: KindHeavy})
	got, _ := q.Job(h.ID)
	return got, nil
}

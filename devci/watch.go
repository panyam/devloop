package devci

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// modeEvery is how long a repo's CI_MODE is trusted before Watch asks GitHub again.
const modeEvery = 10 * time.Minute

// versionTag matches a release tag, such as v0.8.25 or storage/v0.8.25.
var versionTag = regexp.MustCompile(`^(.*/)?v\d+\.\d+\.\d+$`)

// watchState is what Watch remembers between scans.
type watchState struct {
	mu    sync.Mutex
	modes map[string]watchedMode // repo -> its CI_MODE, and when it was read
	last  []Watched              // what the last Scan checked
	at    time.Time
}

type watchedMode struct {
	mode string
	at   time.Time
}

// Watched is a repo Watch checks: it has had a job here, and its CI_MODE is local.
type Watched struct {
	Repo   string `json:"repo"`
	Dir    string `json:"dir"`
	Branch string `json:"branch"`
	Head   string `json:"head,omitempty"`
}

// Watch checks each watched repo's default branch every interval until ctx is done. A head with
// no job yet gets a main job. GitHub makes merge commits, so no pre-push hook sees them; this is
// how they get a run. A head that moved while the daemon was stopped gets one run, not one per
// commit it missed.
func (q *Queue) Watch(ctx context.Context, every time.Duration) {
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		for {
			q.Scan()
			select {
			case <-ctx.Done():
				return
			case <-time.After(every):
			}
		}
	}()
}

// Scan checks every watched repo once, and returns what it checked.
func (q *Queue) Scan() []Watched {
	var out []Watched
	for _, w := range q.candidates() {
		if !q.isLocal(w.Repo) {
			continue
		}
		// git ls-remote costs no API call; this runs for every watched repo every minute.
		head, err := remoteHead(w.Dir, w.Branch)
		if err != nil || head == "" {
			continue
		}
		w.Head = head
		out = append(out, w)
		if q.hasJob(w.Repo, head) {
			continue
		}
		if _, err := git(w.Dir, "fetch", "-q", "origin", w.Branch); err != nil {
			continue
		}
		req := Request{Dir: w.Dir, Repo: w.Repo, SHA: head, Branch: w.Branch, Kind: KindMain}
		if parent, ok := q.versionCommitOf(w, head); ok {
			q.skip(req, fmt.Sprintf("version commit; its parent passed in run #%d", parent.ID))
			continue
		}
		if base, ok := q.releaseOnly(w.Repo, w.Dir, head, w.Branch); ok {
			q.skip(req, releaseOnlyWhy(base))
			continue
		}
		q.add(req)
	}
	q.watch.mu.Lock()
	q.watch.last, q.watch.at = out, time.Now()
	q.watch.mu.Unlock()
	for _, w := range out {
		q.updateComments(w.Repo)
	}
	return out
}

// LastScan returns what the last Scan checked and when, without asking GitHub.
func (q *Queue) LastScan() ([]Watched, time.Time) {
	q.watch.mu.Lock()
	defer q.watch.mu.Unlock()
	return append([]Watched(nil), q.watch.last...), q.watch.at
}

// candidates lists each repo with a job here, with a clone and its default branch. It takes the
// newest job whose folder still reads as a clone: a push from a worktree that's since been
// removed leaves a job pointing at nothing.
func (q *Queue) candidates() []Watched {
	found := map[string]bool{}
	var out []Watched
	for _, j := range q.Jobs() {
		if found[j.Repo] {
			continue
		}
		if b := defaultBranch(j.Dir); b != "" {
			found[j.Repo] = true
			out = append(out, Watched{Repo: j.Repo, Dir: j.Dir, Branch: b})
		}
	}
	return out
}

// cloneFor returns dir while it's still a clone, else another clone of repo here, else "". A
// run pushed from a worktree keeps that worktree's path after it's removed.
func (q *Queue) cloneFor(repo, dir string) string {
	if defaultBranch(dir) != "" {
		return dir
	}
	for _, w := range q.candidates() {
		if w.Repo == repo {
			return w.Dir
		}
	}
	return ""
}

// isLocal reports whether the repo's CI_MODE is local. In any other mode GitHub runs its CI.
func (q *Queue) isLocal(repo string) bool {
	q.watch.mu.Lock()
	defer q.watch.mu.Unlock()
	if q.watch.modes == nil {
		q.watch.modes = map[string]watchedMode{}
	}
	m, ok := q.watch.modes[repo]
	if !ok || time.Since(m.at) > modeEvery {
		mode, err := q.gh.Mode(repo)
		if err != nil && ok {
			mode = m.mode // keep the last answer through a GitHub hiccup
		}
		m = watchedMode{mode: mode, at: time.Now()}
		q.watch.modes[repo] = m
	}
	return m.mode == "local"
}

func (q *Queue) hasJob(repo, sha string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, j := range q.jobs {
		if j.Repo == repo && j.SHA == sha && j.Kind != KindHeavy {
			return true
		}
	}
	return false
}

// versionCommitOf returns the passed run of head's parent when head carries a version tag. That
// head is the commit make tag-next pushed, which changes only version numbers.
func (q *Queue) versionCommitOf(w Watched, head string) (Job, bool) {
	tagged := false
	for _, t := range tagsAt(w.Dir, head) {
		if versionTag.MatchString(t) {
			tagged = true
		}
	}
	if !tagged {
		return Job{}, false
	}
	out, err := git(w.Dir, "rev-parse", head+"^")
	if err != nil {
		return Job{}, false
	}
	parent := strings.TrimSpace(out)
	for _, j := range q.Jobs() {
		if j.Repo == w.Repo && j.SHA == parent && j.State == Passed {
			return j, true
		}
	}
	return Job{}, false
}

// releaseOnly returns the passed run that sha builds on, when every commit since that run is a
// "release: " commit on the default branch. make tag-next pushes those: dagbump's version commit,
// and for a repo with in-repo replaces, a second commit that restores them. They change only
// versions, so they need no run of their own. It looks back at most 5 commits.
func (q *Queue) releaseOnly(repo, dir, sha, branch string) (Job, bool) {
	if branch == "" || branch != defaultBranch(dir) {
		return Job{}, false
	}
	passed := map[string]Job{}
	for _, j := range q.Jobs() {
		if j.Repo == repo && j.State == Passed && j.Kind != KindHeavy {
			passed[j.SHA] = j
		}
	}
	c := sha
	for i := 0; i < 5; i++ {
		subject, err := git(dir, "log", "-1", "--format=%s", c)
		if err != nil || !strings.HasPrefix(strings.TrimSpace(subject), "release: ") {
			return Job{}, false
		}
		parent, err := git(dir, "rev-parse", c+"^")
		if err != nil {
			return Job{}, false
		}
		c = strings.TrimSpace(parent)
		if j, ok := passed[c]; ok {
			return j, true
		}
	}
	return Job{}, false
}

func releaseOnlyWhy(base Job) string {
	return fmt.Sprintf("release commit; run #%d passed the commit it builds on", base.ID)
}

// skip records a job that won't run, and posts ci/local as passed with the reason.
func (q *Queue) skip(req Request, why string) {
	q.mu.Lock()
	q.nextID++
	now := time.Now()
	j := &Job{Request: req, ID: q.nextID, State: Skipped, Err: why, Enqueued: now, Finished: now}
	q.jobs = append(q.jobs, j)
	q.saveLocked()
	q.mu.Unlock()
	q.post(j, "success", why)
	q.finishCheck(j)
	q.link(j)
}

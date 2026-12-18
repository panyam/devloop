package devci

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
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
	vars  map[string]watchedMode // "<repo> <name>" -> another Actions variable, such as CI_QUEUE
	last  []Watched              // what the last Scan checked
	repos []RepoStatus           // every repo the last Scan looked at
	at    time.Time
}

type watchedMode struct {
	mode string
	err  error // set when GitHub never answered, so the next read waits modeEvery too
	at   time.Time
}

// Watched is a repo Watch checks: it has had a job here, and its CI_MODE is local.
type Watched struct {
	Repo   string `json:"repo"`
	Dir    string `json:"dir"`
	Branch string `json:"branch"`
	Head   string `json:"head,omitempty"`
}

// RepoStatus is what the last Scan found for one repo with a run here or a clone (#112).
type RepoStatus struct {
	Repo      string      `json:"repo"`
	Dir       string      `json:"dir,omitempty"`    // devci's clone, "" when the repo isn't onboarded
	Branch    string      `json:"branch,omitempty"` // the clone's default branch
	Mode      string      `json:"mode"`             // GitHub's CI_MODE, "" when unset or not read
	LastRun   int         `json:"last_run"`
	LastState string      `json:"last_state"`
	LastAt    time.Time   `json:"last_at"`
	Watched   bool        `json:"watched"`
	Why       string      `json:"why,omitempty"` // why it isn't watched
	Queue     QueueConfig `json:"queue"`

	modeRead  bool
	queueRead bool
	pushed    bool // it has a run the pre-push hook sent
}

// ModeText is the CI_MODE to show: the value, "unset", or "" when the scan didn't read it.
func (r RepoStatus) ModeText() string {
	if r.Mode != "" || !r.modeRead {
		return r.Mode
	}
	return "unset"
}

// QueueText is the merge queue setting to show: "off", "on, max N", or "" when the scan didn't
// read it.
func (r RepoStatus) QueueText() string {
	switch {
	case !r.queueRead:
		return ""
	case !r.Queue.On:
		return "off"
	}
	return fmt.Sprintf("on, max %d", r.Queue.Max)
}

// Watch checks each watched repo's default branch every interval until ctx is done. A head with
// no job yet gets a main job. GitHub makes merge commits, so no pre-push hook sees them; this is
// how they get a run. A head that moved while the daemon was stopped gets one run, not one per
// commit it missed.
func (q *Queue) Watch(ctx context.Context, every time.Duration) {
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		q.adopt()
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
	repos := q.known()
	for i := range repos {
		r := &repos[i]
		if r.Dir == "" {
			r.Why = "devci has no clone of it yet. The next push with CI_MODE local makes one, and so does `devci add " + r.Repo + "`."
			continue
		}
		if r.Branch == "" {
			r.Why = fmt.Sprintf("devci's clone at %s is gone or has no origin/HEAD. The next run clones it again.", r.Dir)
			continue
		}
		// A merged or closed PR's runs go in either mode, since a push run may predate a mode change.
		q.dropClosedPRRuns(r.Repo)
		// The queue works in either mode (#122), so it's read before the mode check.
		if qc, err := q.queueConfig(r.Repo); err == nil {
			r.Queue, r.queueRead = qc, true
		}
		mode, err := q.mode(r.Repo)
		r.Mode, r.modeRead = mode, err == nil
		if err != nil {
			r.Why = "couldn't read CI_MODE: " + err.Error()
			continue
		}
		if r.Queue.On {
			q.stepQueue(r.Repo, r.Dir, r.Branch, mode, r.Queue.Max)
		}
		if mode != "local" {
			r.Why = notLocalWhy(mode, r.pushed)
			continue
		}
		// A fetch costs no API call; this runs for every watched repo every minute.
		head, err := q.refresh(r.Repo, r.Dir, r.Branch)
		if err != nil {
			r.Why = fmt.Sprintf("couldn't fetch origin's %s: %v", r.Branch, err)
			continue
		}
		r.Watched = true
		w := Watched{Repo: r.Repo, Dir: r.Dir, Branch: r.Branch, Head: head}
		out = append(out, w)
		if q.hasJob(w.Repo, head) {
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
	q.watch.last, q.watch.repos, q.watch.at = out, repos, time.Now()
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

// Repos returns what the last Scan found for each repo with a run here, newest run first.
func (q *Queue) Repos() ([]RepoStatus, time.Time) {
	q.watch.mu.Lock()
	defer q.watch.mu.Unlock()
	return append([]RepoStatus(nil), q.watch.repos...), q.watch.at
}

func notLocalWhy(mode string, pushed bool) string {
	why := "CI_MODE isn't set on GitHub, so GitHub Actions runs its CI."
	if mode != "" {
		why = fmt.Sprintf("CI_MODE on GitHub is %s, so GitHub Actions runs its CI.", mode)
	}
	if pushed {
		why += " A push with CI_MODE=local in the shell still runs here, but its merges don't get a run."
	}
	return why
}

// known lists each repo with a run here, newest run first, then each onboarded repo with no run
// here. Dir is devci's clone, "" when the repo isn't onboarded.
func (q *Queue) known() []RepoStatus {
	at := map[string]int{}
	var out []RepoStatus
	for _, j := range q.Jobs() {
		i, ok := at[j.Repo]
		if !ok {
			i = len(out)
			at[j.Repo] = i
			out = append(out, RepoStatus{Repo: j.Repo, LastRun: j.ID, LastState: j.State, LastAt: j.Enqueued})
		}
		out[i].pushed = out[i].pushed || j.Kind == KindPush
	}
	for _, c := range q.Clones() {
		i, ok := at[c.Repo]
		if !ok {
			i = len(out)
			at[c.Repo] = i
			out = append(out, RepoStatus{Repo: c.Repo})
		}
		out[i].Dir, out[i].Branch = c.Dir, defaultBranch(c.Dir)
	}
	return out
}

// candidates lists each onboarded repo whose clone has a default branch.
func (q *Queue) candidates() []Watched {
	var out []Watched
	for _, c := range q.Clones() {
		if b := defaultBranch(c.Dir); b != "" {
			out = append(out, Watched{Repo: c.Repo, Dir: c.Dir, Branch: b})
		}
	}
	return out
}

// cloneFor returns devci's clone of repo. A run from before #114, of a repo that isn't onboarded,
// falls back to its own folder while that's still a clone.
func (q *Queue) cloneFor(repo, dir string) string {
	if c, ok := q.cloneOf(repo); ok {
		return c.Dir
	}
	if defaultBranch(dir) != "" {
		return dir
	}
	return ""
}

// mode returns the repo's CI_MODE. In any mode but local, GitHub runs its CI. An answer is
// trusted for modeEvery, and a failed read keeps the last answer.
func (q *Queue) mode(repo string) (string, error) {
	q.watch.mu.Lock()
	defer q.watch.mu.Unlock()
	if q.watch.modes == nil {
		q.watch.modes = map[string]watchedMode{}
	}
	m, ok := q.watch.modes[repo]
	if !ok || time.Since(m.at) > modeEvery {
		mode, err := q.gh.Variable(repo, "CI_MODE")
		if err != nil && ok && m.err == nil {
			mode, err = m.mode, nil // keep the last answer through a GitHub hiccup
		}
		m = watchedMode{mode: mode, err: err, at: time.Now()}
		q.watch.modes[repo] = m
	}
	return m.mode, m.err
}

// QueueConfig is a repo's merge queue settings (#122), from its Actions variables. CI_QUEUE=on
// turns the queue on. CI_QUEUE_MAX caps how many PRs a batch takes, DefaultQueueMax when it's
// unset or not a positive number.
type QueueConfig struct {
	On  bool `json:"on"`
	Max int  `json:"max"`
}

// DefaultQueueMax is a batch's size when CI_QUEUE_MAX is unset.
const DefaultQueueMax = 4

func (q *Queue) queueConfig(repo string) (QueueConfig, error) {
	on, err := q.variable(repo, "CI_QUEUE")
	if err != nil {
		return QueueConfig{}, err
	}
	qc := QueueConfig{On: strings.EqualFold(strings.TrimSpace(on), "on"), Max: DefaultQueueMax}
	if !qc.On {
		return qc, nil
	}
	max, err := q.variable(repo, "CI_QUEUE_MAX")
	if err != nil {
		return QueueConfig{}, err
	}
	if n, err := strconv.Atoi(strings.TrimSpace(max)); err == nil && n > 0 {
		qc.Max = n
	}
	return qc, nil
}

// variable returns one of the repo's Actions variables, trusted for modeEvery like CI_MODE. A
// failed read keeps the last answer.
func (q *Queue) variable(repo, name string) (string, error) {
	key := repo + " " + name
	q.watch.mu.Lock()
	defer q.watch.mu.Unlock()
	if q.watch.vars == nil {
		q.watch.vars = map[string]watchedMode{}
	}
	m, ok := q.watch.vars[key]
	if !ok || time.Since(m.at) > modeEvery {
		v, err := q.gh.Variable(repo, name)
		if err != nil && ok && m.err == nil {
			v, err = m.mode, nil
		}
		m = watchedMode{mode: v, err: err, at: time.Now()}
		q.watch.vars[key] = m
	}
	return m.mode, m.err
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

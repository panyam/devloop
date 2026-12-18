// Package serve runs local-ci in the background (panyam/ci-actions#39). The pre-push hook hands
// it a pushed commit and returns. The queue waits for GitHub to have the commit, posts a pending
// ci/local status, and runs the hook's own local-ci.sh in a detached worktree of devci's clone of
// the repo. local-ci.sh posts the final status, the report and the PR comment as it does inline.
package devci

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Job states. Queued, Waiting and Running are unfinished, and a restart runs them again.
const (
	Waiting    = "waiting" // for GitHub to have the commit
	Queued     = "queued"  // for a free worker
	Running    = "running"
	OnGitHub   = "github" // sent to GitHub Actions while the queue was full; see overflow.go
	Passed     = "passed"
	Failed     = "failed"
	Superseded = "superseded" // a newer push to the same branch replaced it
	Errored    = "error"      // it couldn't run; Err says why
	Skipped    = "skipped"    // it didn't need to run; Err says why
)

// Context is the commit status context the queue posts, the same one local-ci.sh posts.
const Context = "ci/local"

// Job kinds. A push job runs the runner its request names. The daemon starts main jobs itself
// (see Watch), so they run the scripts/local-ci that the commit pins, as the pre-push hook does.
const (
	KindPush  = ""
	KindMain  = "main"
	KindHeavy = "heavy" // make ci-heavy on a run's commit, from the run page's button
)

// HeavyContext is the commit status a heavy job posts. A release workflow's local-heavy-gate job
// reads it to skip GitHub's heavy jobs.
const HeavyContext = "ci/local-heavy"

// contextOf is the status a job posts under.
func contextOf(j *Job) string {
	if j.Kind == KindHeavy {
		return HeavyContext
	}
	return Context
}

// Request is what the pre-push hook sends for one pushed commit.
type Request struct {
	Dir    string `json:"dir"`    // the clone that pushed, which has the commit
	Repo   string `json:"repo"`   // owner/repo on GitHub
	SHA    string `json:"sha"`    // the full commit hash
	Branch string `json:"branch"` // the branch pushed, empty for none
	Runner string `json:"runner"` // the hook's local-ci.sh, so a run uses the repo's pinned ci-actions
	Kind   string `json:"kind,omitempty"`
}

// Job is one commit's run.
type Job struct {
	Request
	ID           int       `json:"id"`
	State        string    `json:"state"`
	Err          string    `json:"err,omitempty"`
	Log          string    `json:"log"`
	Enqueued     time.Time `json:"enqueued"`
	Started      time.Time `json:"started,omitzero"`
	Finished     time.Time `json:"finished,omitzero"`
	SupersededBy string    `json:"superseded_by,omitempty"`
	// Artifacts is the folder local-ci.sh gets as LOCAL_CI_ARTIFACTS, for step logs and reports.
	Artifacts   string `json:"artifacts,omitempty"`
	StepsPassed int    `json:"steps_passed"`
	StepsFailed int    `json:"steps_failed"`
	// PRs, Tags and Checks link the run to GitHub, refreshed at most every linkEvery (see link).
	PRs    []PR      `json:"prs,omitempty"`
	Tags   []string  `json:"tags,omitempty"`
	Checks []Check   `json:"checks,omitempty"`
	Linked time.Time `json:"linked,omitzero"`
	// Tagged is what make tag-next did after a main job passed (see tagNext).
	Tagged *TagResult `json:"tagged,omitempty"`
	// CheckRun is the job's check run on GitHub, when an App is set (see startCheck).
	CheckRun int64  `json:"check_run,omitempty"`
	CheckErr string `json:"check_err,omitempty"`
	// QueuedAt is when the run last became queued, for the overflow wait.
	QueuedAt time.Time `json:"queued_at,omitzero"`
	// Sent is when devci sent the run to GitHub Actions, and GitHub the workflow files it
	// dispatched. GitHubRuns are the runs GitHub started for them (see overflow.go).
	Sent       time.Time     `json:"sent,omitzero"`
	GitHub     []string      `json:"github,omitempty"`
	GitHubRuns []WorkflowRun `json:"github_runs,omitempty"`
	// StayLocal says why devci kept a run that waited past the overflow wait, such as a
	// private repo. devci doesn't try that run again.
	StayLocal string `json:"stay_local,omitempty"`
	// Cancelled is set once devci cancelled a superseded run's GitHub runs.
	Cancelled bool `json:"cancelled,omitempty"`
	// SARIF lists the code-scanning results a heavy job uploaded (see uploadSARIF).
	SARIF    []string `json:"sarif,omitempty"`
	SARIFErr string   `json:"sarif_err,omitempty"`
}

// WorkflowRun is one GitHub Actions run of a workflow.
type WorkflowRun struct {
	ID   int64  `json:"id"`
	File string `json:"file"` // the workflow's file name under .github/workflows
	// State is queued or in_progress while it runs, then its conclusion, such as success.
	State   string    `json:"state"`
	URL     string    `json:"url"`
	Created time.Time `json:"created"`
}

// Done reports whether the job has finished, one way or another.
func (j *Job) Done() bool {
	return j.State != Waiting && j.State != Queued && j.State != Running && j.State != OnGitHub
}

// GitHub is the part of GitHub the queue talks to. GH implements it with the gh CLI.
type GitHub interface {
	// HasCommit reports whether repo has sha, which it won't until the push lands.
	HasCommit(repo, sha string) bool
	// Status posts a commit status under context, such as Context or HeavyContext.
	Status(repo, sha, context, state, description string) error
	// Commit returns the PRs that contain sha and GitHub's other checks on it.
	Commit(repo, sha string) (CommitInfo, error)
	// BranchHead returns the branch's commit on GitHub.
	BranchHead(repo, branch string) (string, error)
	// Dispatch starts a workflow_dispatch run of the workflow file on ref.
	Dispatch(repo, workflow, ref string) error
	// Public reports whether the repo is public. GitHub bills only a private repo's Actions
	// minutes.
	Public(repo string) (bool, error)
	// WorkflowRuns returns the workflow_dispatch runs GitHub has for sha, newest first.
	WorkflowRuns(repo, sha string) ([]WorkflowRun, error)
	// CancelRun cancels a workflow run.
	CancelRun(repo string, id int64) error
	// Variable returns the repo's Actions variable name, such as CI_MODE, empty when it's unset.
	Variable(repo, name string) (string, error)
	// UploadSARIF sends a SARIF file to code scanning for sha on ref.
	UploadSARIF(repo, sha, ref, path string) error
	// PRs returns the repo's most recently updated pull requests, newest first.
	PRs(repo string) ([]PRInfo, error)
	// QueuedPRs returns the repo's open pull requests that carry label, lowest number first.
	QueuedPRs(repo, label string) ([]PRInfo, error)
	// RequiredChecks returns the check and status names branch protection requires on branch,
	// none when the branch has no protection or requires none.
	RequiredChecks(repo, branch string) ([]string, error)
	// RemoveLabel takes label off the PR. A label it doesn't have is no error.
	RemoveLabel(repo string, pr int, label string) error
	// Releases returns the repo's newest GitHub Releases, newest first.
	Releases(repo string) ([]ReleaseInfo, error)
	// CreatePR opens a pull request from head into base.
	CreatePR(repo, head, base, title, body string) (PR, error)
	// FindComment returns the ID and body of the PR's comment that starts with marker, or 0.
	FindComment(repo string, pr int, marker string) (int64, string, error)
	// PutComment edits comment id on the PR, or creates one when id is 0.
	PutComment(repo string, pr int, id int64, body string) error
}

// PRInfo is a pull request as the pipeline sees it.
type PRInfo struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"` // open, closed or merged
	URL    string `json:"url"`
	Head   string `json:"head"`   // the head commit
	Branch string `json:"branch"` // the head branch
	Merge  string `json:"merge"`  // the merge commit, once merged
	Auto   bool   `json:"auto"`   // auto-merge is on
	// MergedAt is when it merged, zero while open.
	MergedAt time.Time `json:"merged_at,omitzero"`
}

// ReleaseInfo is a GitHub Release. Drafts aren't published, so they don't count as released.
type ReleaseInfo struct {
	Tag        string `json:"tag"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	URL        string `json:"url"`
}

// Options configure a Queue. Zero values take the defaults.
type Options struct {
	Root    string // holds state.json, logs/ and wt/; required
	Workers int    // runs at once; default 3
	// PerRepo is how many of those one repo may hold, so one repo's runs can't fill every
	// worker. The default is half of Workers, rounded up.
	PerRepo  int
	LandWait time.Duration // how long a commit may take to reach GitHub; default 10m
	Poll     time.Duration // how often to ask GitHub for it; default 5s
	Host     string        // named in status descriptions; default the hostname
	// RunnerRoots are the folders a Request's Runner may live under, as local-ci.sh. The
	// default is ${XDG_CACHE_HOME:-~/.cache}/ci-actions, where scripts/local-ci downloads
	// ci-actions. Anything that reaches /enqueue picks the runner, so it can't be any program.
	RunnerRoots []string
	// Keep is how many finished runs to keep, with their logs and artifacts; default 500.
	Keep int
	// KeepDays is how long runs.db keeps a finished run's record; default 180.
	KeepDays int
	// App, when set, makes each run post a check run as well (see startCheck). SetApp
	// replaces it.
	App *App
	// URL is where the dashboard answers, for check runs' details links; default
	// http://localci:7317.
	URL string
	// OverflowAfter is how long a push run may wait for a worker before devci sends it to
	// GitHub Actions. Zero keeps every run local.
	OverflowAfter time.Duration
	// OverflowEvery is how often devci looks for runs to send and follows sent ones; default 30s.
	OverflowEvery time.Duration
	// GitHubAPI is GitHub's REST API root for the App setup; default https://api.github.com.
	GitHubAPI string
}

// Queue holds the jobs and runs them.
type Queue struct {
	opts   Options
	gh     GitHub
	wake   chan struct{} // a run was queued or a worker came free; see next
	heavy  chan *Job     // heavy jobs, one at a time, so light runs never wait behind them
	mq     mqState       // each repo's merge queue (#122)
	mu     sync.Mutex
	jobs   []*Job
	nextID int
	cancel map[int]context.CancelFunc // running and waiting jobs
	wg     sync.WaitGroup
	base   context.Context // Start's, which jobs enqueued over HTTP run under
	watch  watchState
	app    *App
	// history is runs.db, or nil when it couldn't open; the daemon runs without it then.
	history  *History
	pipes    pipelineCache
	comments commentState
	clones   cloneStore
}

// App returns the GitHub App runs post check runs as, or nil.
func (q *Queue) App() *App {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.app
}

// SetApp makes later runs post check runs as app, as after the setup page saves one.
func (q *Queue) SetApp(app *App) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.app = app
}

// New makes a queue and loads the jobs from Root's state.json. Call Start to run them.
func New(opts Options, gh GitHub) (*Queue, error) {
	if opts.Root == "" {
		return nil, errors.New("serve: Options.Root is required")
	}
	if opts.Workers <= 0 {
		opts.Workers = 3
	}
	if opts.PerRepo <= 0 || opts.PerRepo > opts.Workers {
		opts.PerRepo = (opts.Workers + 1) / 2
	}
	if opts.LandWait <= 0 {
		opts.LandWait = 10 * time.Minute
	}
	if opts.Poll <= 0 {
		opts.Poll = 5 * time.Second
	}
	if opts.OverflowEvery <= 0 {
		opts.OverflowEvery = 30 * time.Second
	}
	if len(opts.RunnerRoots) == 0 {
		cache := os.Getenv("XDG_CACHE_HOME")
		if cache == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			cache = filepath.Join(home, ".cache")
		}
		opts.RunnerRoots = []string{filepath.Join(cache, "ci-actions")}
	}
	if opts.GitHubAPI == "" {
		opts.GitHubAPI = "https://api.github.com"
	}
	if opts.URL == "" {
		opts.URL = "http://localci:7317"
	}
	if opts.Host == "" {
		opts.Host, _ = os.Hostname()
		opts.Host, _, _ = strings.Cut(opts.Host, ".")
	}
	q := &Queue{opts: opts, gh: gh, wake: make(chan struct{}, 1), heavy: make(chan *Job, 1024), cancel: map[int]context.CancelFunc{}, app: opts.App}
	if err := q.load(); err != nil {
		return nil, err
	}
	if opts.KeepDays <= 0 {
		q.opts.KeepDays = 180
	}
	var seed []Job
	for _, j := range q.jobs {
		seed = append(seed, *j)
	}
	if h, err := openHistory(filepath.Join(opts.Root, "runs.db"), seed); err != nil {
		log.Printf("local-ci serve: no run history: %v", err)
	} else {
		q.history = h
		if id, err := h.MaxID(); err == nil {
			q.nextID = max(q.nextID, id)
		}
	}
	if err := q.loadClones(); err != nil {
		return nil, err
	}
	return q, nil
}

// Start runs the workers, and starts again every job a previous daemon left unfinished.
func (q *Queue) Start(ctx context.Context) {
	q.mu.Lock()
	q.base = ctx
	q.mu.Unlock()
	for range q.opts.Workers {
		q.wg.Add(1)
		go q.lightWorker(ctx)
	}
	q.wg.Add(1)
	go q.worker(ctx, q.heavy)
	q.mu.Lock()
	var again []*Job
	for _, j := range q.jobs {
		// A run on GitHub stays there, and the overflow loop follows it.
		if !j.Done() && j.State != OnGitHub {
			j.State, j.Started = Waiting, time.Time{}
			again = append(again, j)
		}
	}
	q.mu.Unlock()
	for _, j := range again {
		q.land(ctx, j)
	}
	q.wg.Add(1)
	go q.overflowLoop(ctx)
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		q.backfillLinks()
	}()
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		logAPIUsage(ctx, 10*time.Minute)
	}()
}

func (q *Queue) ctx() context.Context {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.base == nil {
		return context.Background()
	}
	return q.base
}

// Wait blocks until the workers and the jobs waiting for GitHub stop, after ctx passed to Start
// is done.
func (q *Queue) Wait() { q.wg.Wait() }

// Enqueue adds a run for req. Unfinished runs of the same repo and branch are superseded,
// unless the branch is the clone's default branch, where every merge commit needs a status.
// The job runs under the context passed to Start, not the caller's, so it outlives a request.
func (q *Queue) Enqueue(req Request) (*Job, error) {
	if req.Dir == "" || req.Repo == "" || req.SHA == "" || req.Runner == "" {
		return nil, errors.New("dir, repo, sha and runner are required")
	}
	if req.Kind != KindPush {
		return nil, errors.New("a request can only start a push run")
	}
	if err := q.checkRunner(req.Runner); err != nil {
		return nil, err
	}
	return q.add(req), nil
}

// add queues a job for req, which the caller has checked.
func (q *Queue) add(req Request) *Job {
	q.mu.Lock()
	q.nextID++
	j := &Job{Request: req, ID: q.nextID, State: Waiting, Enqueued: time.Now()}
	j.Log = filepath.Join(q.opts.Root, "logs", strings.ReplaceAll(req.Repo, "/", "_"), fmt.Sprintf("%d-%s.log", j.ID, short(req.SHA)))
	j.Artifacts = filepath.Join(q.opts.Root, "artifacts", strings.ReplaceAll(req.Repo, "/", "_"), fmt.Sprintf("%d-%s", j.ID, short(req.SHA)))
	var old []*Job
	if req.Kind != KindHeavy && req.Branch != "" && req.Branch != defaultBranch(req.Dir) {
		for _, o := range q.jobs {
			if !o.Done() && o.Repo == req.Repo && o.Branch == req.Branch && o.SHA != req.SHA && o.Kind != KindHeavy {
				q.supersedeLocked(o, req.SHA, "")
				old = append(old, o)
			}
		}
	}
	q.jobs = append(q.jobs, j)
	q.saveLocked()
	q.mu.Unlock()
	for _, o := range old {
		q.post(o, "error", "superseded by "+short(req.SHA))
		q.finishCheck(o)
	}
	q.land(q.ctx(), j)
	return j
}

// Jobs returns a copy of every job, newest first.
func (q *Queue) Jobs() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Job, 0, len(q.jobs))
	for i := len(q.jobs) - 1; i >= 0; i-- {
		out = append(out, *q.jobs[i])
	}
	return out
}

// Job returns a copy of the job with id.
func (q *Queue) Job(id int) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, j := range q.jobs {
		if j.ID == id {
			return *j, true
		}
	}
	return Job{}, false
}

// checkRunner accepts only a local-ci.sh under one of RunnerRoots, after resolving symlinks, so
// a request can't name another program or climb out with "..".
func (q *Queue) checkRunner(runner string) error {
	real, err := filepath.EvalSymlinks(runner)
	if err != nil {
		return fmt.Errorf("runner %s: %w", runner, err)
	}
	if filepath.Base(real) == "local-ci.sh" {
		for _, root := range q.opts.RunnerRoots {
			r, err := filepath.EvalSymlinks(root)
			if err != nil {
				continue
			}
			if rel, err := filepath.Rel(r, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil
			}
		}
	}
	return fmt.Errorf("runner %s isn't a local-ci.sh under %s", runner, strings.Join(q.opts.RunnerRoots, " or "))
}

// land waits in the background for GitHub to have the commit, posts pending, and queues the job.
// A pending status has to appear quickly: dagbump's PR wait treats a PR with no checks after a
// minute as passing.
func (q *Queue) land(ctx context.Context, j *Job) {
	jctx, cancel := context.WithCancel(ctx)
	q.mu.Lock()
	q.cancel[j.ID] = cancel
	q.mu.Unlock()
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		deadline := time.Now().Add(q.opts.LandWait)
		for !q.gh.HasCommit(j.Repo, j.SHA) {
			if time.Now().After(deadline) {
				q.finish(j, Errored, fmt.Sprintf("%s never reached %s", short(j.SHA), j.Repo))
				return
			}
			select {
			case <-jctx.Done():
				return
			case <-time.After(q.opts.Poll):
			}
		}
		// make tag-next's push reaches here through the pre-push hook, before the watcher sees it.
		if j.Kind != KindHeavy {
			// tag-next pushes from devci's own worktree, which is gone by now. A clone that can't
			// get the commit fails the run in execute, which says why.
			dir, _ := q.cloneWith(j)
			if base, ok := q.releaseOnly(j.Repo, dir, j.SHA, j.Branch); ok {
				why := releaseOnlyWhy(base)
				q.finish(j, Skipped, why)
				q.post(j, "success", why)
				q.finishCheck(j)
				q.link(j)
				return
			}
		}
		if !q.setState(j, Waiting, Queued) {
			return
		}
		q.mu.Lock()
		j.QueuedAt = time.Now()
		q.mu.Unlock()
		q.post(j, "pending", "queued on "+q.opts.Host)
		q.link(j)
		if j.Kind == KindHeavy {
			q.heavy <- j
		} else {
			q.signal()
		}
	}()
}

// signal wakes a light worker to look for a run.
func (q *Queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// lightWorker runs light jobs, taking each from next.
func (q *Queue) lightWorker(ctx context.Context) {
	defer q.wg.Done()
	for {
		if j := q.next(); j != nil {
			q.run(ctx, j)
			// A finished run frees its repo's slot, so a capped repo's next run can start.
			q.signal()
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		}
	}
}

// next claims the oldest queued light job whose repo holds fewer than PerRepo running jobs,
// or returns nil.
func (q *Queue) next() *Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	running := map[string]int{}
	for _, j := range q.jobs {
		if j.State == Running && j.Kind != KindHeavy {
			running[j.Repo]++
		}
	}
	var pick *Job
	for _, j := range q.jobs {
		if j.State == Queued && j.Kind != KindHeavy && running[j.Repo] < q.opts.PerRepo && (pick == nil || j.ID < pick.ID) {
			pick = j
		}
	}
	if pick == nil {
		return nil
	}
	// Running before run starts it, so the next call counts it against its repo and no other
	// worker takes it.
	pick.State = Running
	// More runs may be waiting for another worker.
	q.signal()
	return pick
}

func (q *Queue) worker(ctx context.Context, jobs <-chan *Job) {
	defer q.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-jobs:
			q.run(ctx, j)
		}
	}
}

// run checks the commit out in a fresh worktree of devci's clone of the repo, and runs local-ci.sh
// there. local-ci.sh posts the final status. Exit 2 means it couldn't start, and posts nothing,
// so the queue posts the error.
func (q *Queue) run(ctx context.Context, j *Job) {
	q.mu.Lock()
	if j.State != Queued && j.State != Running {
		q.mu.Unlock()
		return
	}
	if c := q.cancel[j.ID]; c != nil {
		c() // the land goroutine's, which is done
	}
	jctx, cancel := context.WithCancel(ctx)
	q.cancel[j.ID] = cancel
	j.State, j.Started = Running, time.Now()
	q.saveLocked()
	q.mu.Unlock()
	defer cancel()
	q.startCheck(j)

	state, msg := q.execute(jctx, j)
	stopped := jctx.Err() != nil
	if !stopped && j.Kind == KindHeavy {
		// Before finish, so a heavy run counts as done once its results are uploaded.
		q.uploadSARIF(j)
	}
	switch {
	case stopped:
		// Superseded, or the daemon is stopping. A stopping daemon leaves the job running in
		// state.json, so the next start runs it again.
	case state == Errored && msg != "":
		q.finish(j, state, msg)
		q.post(j, "error", "local-ci couldn't run on "+q.opts.Host)
	default:
		q.finish(j, state, msg)
	}
	if !stopped {
		q.finishCheck(j)
	}
	if !stopped && j.Kind == KindMain && state == Passed {
		q.tagNext(ctx, j)
	}
	if !stopped {
		// A PR opened after the push, or a release's tags, exist by now.
		q.link(j)
	}
}

// execute runs local-ci.sh for j in a worktree, and removes the worktree before it returns.
func (q *Queue) execute(ctx context.Context, j *Job) (state, msg string) {
	if err := os.MkdirAll(filepath.Dir(j.Log), 0o755); err != nil {
		return Errored, err.Error()
	}
	logf, err := os.Create(j.Log)
	if err != nil {
		return Errored, err.Error()
	}
	defer logf.Close()
	// A run queued again after a restart starts a new log, so the old attempt's times go too.
	_ = os.Remove(timesPath(j.Log))

	wt := filepath.Join(q.opts.Root, "wt", strings.ReplaceAll(j.Repo, "/", "_"), fmt.Sprintf("%d-%s", j.ID, short(j.SHA)))
	_ = os.RemoveAll(wt)
	clone, err := q.cloneWith(j)
	if err != nil {
		fmt.Fprintf(logf, "local-ci serve: %v\n", err)
		return Errored, err.Error()
	}
	// A daemon killed mid-run leaves its worktree registered, and RemoveAll above took only the
	// folder. Prune drops entries whose folder is gone, so the add below can reuse the path.
	_, _ = git(clone, "worktree", "prune")
	if out, err := git(clone, "worktree", "add", "-q", "--detach", wt, j.SHA); err != nil {
		fmt.Fprintf(logf, "local-ci serve: couldn't add a worktree at %s: %s\n", j.SHA, out)
		return Errored, "couldn't check out " + short(j.SHA) + ": " + strings.TrimSpace(out)
	}
	defer func() {
		if out, err := git(clone, "worktree", "remove", "--force", wt); err != nil {
			fmt.Fprintf(logf, "local-ci serve: couldn't remove the worktree: %s\n", out)
		}
	}()

	args := []string{"--sha", j.SHA}
	if j.Branch != "" {
		args = append(args, "--branch", j.Branch)
	}
	runner := j.Runner
	env := append(cleanEnv(), "LOCAL_CI_ARTIFACTS="+j.Artifacts)
	if j.Kind == KindHeavy {
		if exec.Command("make", "-C", wt, "-n", "ci-heavy").Run() != nil {
			fmt.Fprintf(logf, "local-ci serve: %s has no make ci-heavy\n", short(j.SHA))
			return Errored, short(j.SHA) + " has no make ci-heavy"
		}
		// The light run's PR comment and ci-reports report stay as they are.
		args = append(args, "--target", "ci-heavy", "--context", HeavyContext)
		env = append(env, "LOCAL_CI_NO_COMMENT=1", "LOCAL_CI_NO_REPORT=1")
	}
	if j.Kind == KindMain || j.Kind == KindHeavy || j.Kind == KindBatch {
		// The commit's own pin, run as the hook runs it: scripts/local-ci local-ci <args>.
		if _, err := os.Stat(filepath.Join(wt, "scripts", "local-ci")); err != nil {
			fmt.Fprintf(logf, "local-ci serve: %s has no scripts/local-ci\n", short(j.SHA))
			return Errored, short(j.SHA) + " has no scripts/local-ci"
		}
		runner = "bash"
		args = append([]string{"scripts/local-ci", "local-ci"}, args...)
	}
	cmd := exec.CommandContext(ctx, runner, args...)
	cmd.Dir = wt
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := os.RemoveAll(j.Artifacts); err != nil {
		return Errored, err.Error()
	}
	if err := os.MkdirAll(j.Artifacts, 0o755); err != nil {
		return Errored, err.Error()
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// make starts children of its own. Kill the whole group, so a superseded run stops.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	stop := make(chan struct{})
	stamped := stampSteps(j.Log, stop)
	err = cmd.Run()
	close(stop)
	<-stamped

	var ee *exec.ExitError
	switch {
	case err == nil:
		return Passed, ""
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return Failed, ""
	case errors.As(err, &ee):
		return Errored, fmt.Sprintf("local-ci couldn't run (exit %d); see %s", ee.ExitCode(), j.Log)
	default:
		return Errored, err.Error()
	}
}

// setState moves j from one state to another, and reports whether it was in from.
func (q *Queue) setState(j *Job, from, to string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if j.State != from {
		return false
	}
	j.State = to
	q.saveLocked()
	return true
}

// supersedeLocked ends o as superseded by the commit by, with why as its reason when it isn't
// a newer push, and stops it if it's running.
func (q *Queue) supersedeLocked(o *Job, by, why string) {
	o.State, o.SupersededBy, o.Err, o.Finished = Superseded, by, why, time.Now()
	q.recordLocked(o)
	if c := q.cancel[o.ID]; c != nil {
		c()
		delete(q.cancel, o.ID)
	}
}

// finish ends an unfinished job. A job already done, such as a superseded one, keeps its state.
func (q *Queue) finish(j *Job, state, msg string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if c := q.cancel[j.ID]; c != nil {
		c()
		delete(q.cancel, j.ID)
	}
	if j.Done() {
		return
	}
	j.State, j.Err, j.Finished = state, msg, time.Now()
	j.StepsPassed, j.StepsFailed = countSteps(Steps(*j))
	q.recordLocked(j)
	q.saveLocked()
}

// recordLocked writes a finished job to the history and drops records past KeepDays. The
// caller holds q.mu. A failure is logged: state.json still has the run.
func (q *Queue) recordLocked(j *Job) {
	if q.history == nil {
		return
	}
	if err := q.history.Record(*j, Steps(*j)); err != nil {
		log.Printf("local-ci serve: run %d's history: %v", j.ID, err)
	}
	if err := q.history.Prune(time.Now().AddDate(0, 0, -q.opts.KeepDays)); err != nil {
		log.Printf("local-ci serve: pruning the history: %v", err)
	}
}

func (q *Queue) post(j *Job, state, desc string) {
	if err := q.gh.Status(j.Repo, j.SHA, contextOf(j), state, desc); err != nil {
		q.mu.Lock()
		if j.Err == "" {
			j.Err = "couldn't post " + state + ": " + err.Error()
		}
		q.mu.Unlock()
	}
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = cleanEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// defaultBranch reads the clone's origin/HEAD, empty when it isn't set.
func defaultBranch(dir string) string {
	out, err := git(dir, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "origin/")
}

// cleanEnv drops git's hook variables, which a daemon started from a hook could inherit.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_PREFIX":
			continue
		}
		env = append(env, kv)
	}
	return env
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

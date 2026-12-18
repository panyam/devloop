package devci

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeGH struct {
	mu         sync.Mutex
	missing    map[string]bool   // commits GitHub doesn't have yet
	statuses   []string          // "<sha12> <state> <description>"
	heads      map[string]string // branch -> its commit on GitHub
	dispatched []string          // "<workflow> <ref>"
	modes      map[string]string // repo -> CI_MODE
	modeErr    error             // Variable fails with it when set
	vars       map[string]string // "<repo> <name>" -> any other variable
	sarifs     []string          // "<sha12> <ref> <file>"
	prs        []PRInfo
	queued     []PRInfo           // what QueuedPRs returns
	required   []string           // what RequiredChecks returns
	checks     map[string][]Check // sha -> what Commit returns for it, in place of the default
	unlabelled []int              // PRs RemoveLabel was called on
	releases   []ReleaseInfo
	comments   map[int]string // PR -> its pipeline comment
	noPRs      bool           // Commit finds no PR
	opened     []string       // "<head> -> <base>: <title> | <body>"
	created    int
	edited     int
	private    map[string]bool          // repos Public answers false for
	runs       map[string][]WorkflowRun // sha -> what WorkflowRuns returns
	cancelled  []int64                  // runs CancelRun was called on
}

func (f *fakeGH) Public(repo string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.private[repo], nil
}

func (f *fakeGH) WorkflowRuns(_, sha string) ([]WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WorkflowRun{}, f.runs[sha]...), nil
}

func (f *fakeGH) CancelRun(_ string, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, id)
	return nil
}

func (f *fakeGH) UploadSARIF(_, sha, ref, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sarifs = append(f.sarifs, short(sha)+" "+ref+" "+filepath.Base(path))
	return nil
}

func (f *fakeGH) PRs(repo string) ([]PRInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]PRInfo(nil), f.prs...), nil
}

func (f *fakeGH) QueuedPRs(_, _ string) ([]PRInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]PRInfo(nil), f.queued...), nil
}

func (f *fakeGH) RequiredChecks(_, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.required...), nil
}

func (f *fakeGH) RemoveLabel(_ string, pr int, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlabelled = append(f.unlabelled, pr)
	for i, p := range f.queued {
		if p.Number == pr {
			f.queued = append(f.queued[:i:i], f.queued[i+1:]...)
			break
		}
	}
	return nil
}

func (f *fakeGH) Releases(repo string) ([]ReleaseInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ReleaseInfo(nil), f.releases...), nil
}

func (f *fakeGH) FindComment(_ string, pr int, marker string) (int64, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.comments[pr]; ok && strings.HasPrefix(c, marker) {
		return int64(pr), c, nil
	}
	return 0, "", nil
}

func (f *fakeGH) PutComment(_ string, pr int, id int64, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.comments == nil {
		f.comments = map[int]string{}
	}
	if id == 0 {
		f.created++
	} else {
		f.edited++
	}
	f.comments[pr] = body
	return nil
}

func (f *fakeGH) CreatePR(_, head, base, title, body string) (PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, head+" -> "+base+": "+title+" | "+body)
	f.noPRs = false
	return PR{Number: 7, Title: title, State: "open", URL: "https://github.com/panyam/fake/pull/7"}, nil
}

func (f *fakeGH) Variable(repo, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.modeErr != nil {
		return "", f.modeErr
	}
	if name == "CI_MODE" {
		return f.modes[repo], nil
	}
	return f.vars[repo+" "+name], nil
}

func (f *fakeGH) BranchHead(_, branch string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if h, ok := f.heads[branch]; ok {
		return h, nil
	}
	return "", fmt.Errorf("no branch %s", branch)
}

func (f *fakeGH) Dispatch(_, workflow, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dispatched = append(f.dispatched, workflow+" "+ref)
	return nil
}

func (f *fakeGH) HasCommit(_, sha string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.missing[sha]
}

func (f *fakeGH) Status(_, sha, context, state, desc string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if context != Context {
		state = context + " " + state
	}
	f.statuses = append(f.statuses, short(sha)+" "+state+" "+desc)
	return nil
}

func (f *fakeGH) Commit(_, sha string) (CommitInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.checks[sha]; ok {
		return CommitInfo{Checks: c}, nil
	}
	if f.noPRs {
		return CommitInfo{}, nil
	}
	return CommitInfo{
		PRs:    []PR{{Number: 7, Title: "a change", State: "open", URL: "https://github.com/panyam/fake/pull/7"}},
		Checks: []Check{{Name: "CodeQL", State: "success", URL: "https://github.com/panyam/fake/runs/1"}},
	}, nil
}

func (f *fakeGH) land(sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.missing, sha)
}

func (f *fakeGH) posted() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.statuses, "\n")
}

type fixture struct {
	t      *testing.T
	clone  string
	runner string
	record string
	root   string
	gh     *fakeGH
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newFixture makes a clone of a bare origin, so origin/HEAD is main, and a fake local-ci.sh. The
// runner records its directory, arguments and HEAD, sleeps for the commit's `sleep` file, and
// exits with its `code` file.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: filepath.Join(base, "root"), record: filepath.Join(base, "record"), gh: &fakeGH{missing: map[string]bool{}, heads: map[string]string{}, modes: map[string]string{}}}
	origin := filepath.Join(base, "origin.git")
	run(t, base, "git", "init", "-q", "--bare", "-b", "main", origin)
	f.clone = filepath.Join(base, "clone")
	run(t, base, "git", "clone", "-q", origin, f.clone)
	run(t, f.clone, "git", "config", "user.email", "t@example.com")
	run(t, f.clone, "git", "config", "user.name", "t")
	f.commit("main", map[string]string{"code": "0"})
	run(t, f.clone, "git", "push", "-q", "origin", "main")
	run(t, f.clone, "git", "remote", "set-head", "origin", "main")
	f.runner = filepath.Join(base, "local-ci.sh")
	script := fmt.Sprintf("#!/bin/sh\necho \"fake local-ci $*\"\necho \"local-ci: report at https://github.com/panyam/fake/blob/ci-reports/$2.md\"\necho \"ci: build pass, 1s\"\necho built >\"$LOCAL_CI_ARTIFACTS/build.log\"\necho \"$PWD $* $(git rev-parse HEAD)\" >>%s\n[ -f sleep ] && sleep \"$(cat sleep)\"\nexit \"$(cat code)\"\n", f.record)
	if err := os.WriteFile(f.runner, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// commit commits files on branch and returns the commit.
func (f *fixture) commit(branch string, files map[string]string) string {
	f.t.Helper()
	run(f.t, f.clone, "git", "checkout", "-q", "-B", branch)
	_ = os.Remove(filepath.Join(f.clone, "sleep"))
	for name, body := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(f.clone, name)), 0o755)
		if err := os.WriteFile(filepath.Join(f.clone, name), []byte(body), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	run(f.t, f.clone, "git", "add", "-A")
	run(f.t, f.clone, "git", "commit", "-q", "--allow-empty", "-m", branch)
	return run(f.t, f.clone, "git", "rev-parse", "HEAD")
}

func (f *fixture) queue(ctx context.Context, opts Options) *Queue {
	f.t.Helper()
	opts.Root, opts.Host, opts.Poll = f.root, "testhost", 10*time.Millisecond
	if opts.RunnerRoots == nil {
		opts.RunnerRoots = []string{filepath.Dir(f.runner)}
	}
	q, err := New(opts, f.gh)
	if err != nil {
		f.t.Fatal(err)
	}
	q.Start(ctx)
	// Tests cancel ctx on return. Wait then keeps a run from writing into a removed TempDir.
	f.t.Cleanup(q.Wait)
	return q
}

func (f *fixture) enqueue(q *Queue, sha, branch string) *Job {
	f.t.Helper()
	j, err := q.Enqueue(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Branch: branch, Runner: f.runner})
	if err != nil {
		f.t.Fatal(err)
	}
	return j
}

func waitFor(t *testing.T, q *Queue, id int, states ...string) Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		j, _ := q.Job(id)
		for _, s := range states {
			if j.State == s {
				return j
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d is %s, want %v (err %q)", id, j.State, states, j.Err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunPasses(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("feature", map[string]string{"code": "0"})
	j := waitFor(t, q, f.enqueue(q, sha, "feature").ID, Passed)

	if got := f.gh.posted(); got != short(sha)+" pending queued on testhost" {
		t.Errorf("statuses = %q, want only the queued pending", got)
	}
	rec, _ := os.ReadFile(f.record)
	fields := strings.Fields(string(rec))
	if len(fields) != 6 || fields[1] != "--sha" || fields[2] != sha || fields[3] != "--branch" || fields[4] != "feature" || fields[5] != sha {
		t.Fatalf("runner saw %q, want <dir> --sha %s --branch feature %s", rec, sha, sha)
	}
	if !strings.HasPrefix(fields[0], filepath.Join(f.root, "wt")) {
		t.Errorf("runner ran in %s, want a worktree under %s", fields[0], f.root)
	}
	if _, err := os.Stat(fields[0]); !os.IsNotExist(err) {
		t.Errorf("worktree %s is still there", fields[0])
	}
	if n := strings.Count(run(t, f.clone, "git", "worktree", "list"), "\n"); n != 0 {
		t.Errorf("clone still lists %d extra worktrees", n)
	}
	if _, err := os.Stat(j.Log); err != nil {
		t.Errorf("no log: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(j.Artifacts, "build.log")); err != nil || string(b) != "built\n" {
		t.Errorf("artifacts folder lacks the step log: %q %v", b, err)
	}
	if j.StepsPassed != 1 || j.StepsFailed != 0 {
		t.Errorf("steps = %d passed, %d failed; want 1, 0", j.StepsPassed, j.StepsFailed)
	}
	if steps := Steps(j); len(steps) != 1 || steps[0].Log != "build.log" {
		t.Errorf("Steps = %+v, want build with its log", steps)
	}
	j = waitLinked(t, q, j.ID)
	if len(j.PRs) != 1 || j.PRs[0].Number != 7 || len(j.Checks) != 1 || j.Checks[0].Name != "CodeQL" {
		t.Errorf("links = %+v %+v, want PR 7 and CodeQL", j.PRs, j.Checks)
	}
}

// waitLinked waits for the link a finished run makes after it ends.
func waitLinked(t *testing.T, q *Queue, id int) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		j, _ := q.Job(id)
		if !j.Linked.IsZero() && j.Linked.After(j.Finished) {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d never linked after it finished", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTagsAt(t *testing.T) {
	f := newFixture(t)
	sha := f.commit("main", map[string]string{"code": "0"})
	run(t, f.clone, "git", "tag", "v1.2.3")
	run(t, f.clone, "git", "tag", "sub/v1.2.3")
	if got := tagsAt(f.clone, sha); strings.Join(got, " ") != "sub/v1.2.3 v1.2.3" {
		t.Errorf("tagsAt = %v", got)
	}
	if got := tagsAt(f.clone, run(t, f.clone, "git", "rev-parse", "HEAD~1")); len(got) != 0 {
		t.Errorf("tagsAt on an untagged commit = %v", got)
	}
}

func TestFailures(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})

	failed := f.commit("a", map[string]string{"code": "1"})
	waitFor(t, q, f.enqueue(q, failed, "a").ID, Failed)
	if strings.Contains(f.gh.posted(), short(failed)+" error") {
		t.Errorf("queue posted an error for a failed run; local-ci.sh posts that one: %s", f.gh.posted())
	}

	broken := f.commit("b", map[string]string{"code": "2"})
	j := waitFor(t, q, f.enqueue(q, broken, "b").ID, Errored)
	if !strings.Contains(f.gh.posted(), short(broken)+" error local-ci couldn't run on testhost") {
		t.Errorf("no error status for exit 2: %s", f.gh.posted())
	}
	if !strings.Contains(j.Err, "exit 2") {
		t.Errorf("Err = %q, want the exit code", j.Err)
	}
}

func TestWaitsForGitHub(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("feature", map[string]string{"code": "0"})
	f.gh.missing[sha] = true
	j := f.enqueue(q, sha, "feature")
	time.Sleep(100 * time.Millisecond)
	if got, _ := q.Job(j.ID); got.State != Waiting || f.gh.posted() != "" {
		t.Fatalf("before the push lands: state %s, statuses %q; want waiting and none", got.State, f.gh.posted())
	}
	f.gh.land(sha)
	waitFor(t, q, j.ID, Passed)
}

func TestNeverLands(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{LandWait: 50 * time.Millisecond})
	sha := f.commit("feature", map[string]string{"code": "0"})
	f.gh.missing[sha] = true
	j := waitFor(t, q, f.enqueue(q, sha, "feature").ID, Errored)
	if !strings.Contains(j.Err, "never reached panyam/fake") {
		t.Errorf("Err = %q", j.Err)
	}
}

func TestSupersede(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	slow := f.commit("feature", map[string]string{"code": "0", "sleep": "30"})
	old := f.enqueue(q, slow, "feature")
	waitFor(t, q, old.ID, Running)
	fast := f.commit("feature", map[string]string{"code": "0"})
	start := time.Now()
	waitFor(t, q, f.enqueue(q, fast, "feature").ID, Passed)

	got, _ := q.Job(old.ID)
	if got.State != Superseded || got.SupersededBy != fast {
		t.Errorf("old job is %s by %q, want superseded by %s", got.State, got.SupersededBy, fast)
	}
	if !strings.Contains(f.gh.posted(), short(slow)+" error superseded by "+short(fast)) {
		t.Errorf("no superseded status: %s", f.gh.posted())
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("the superseded run kept a worker for %s", time.Since(start))
	}
}

func TestClosedPRDropsItsBranchRuns(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{Workers: 1, PerRepo: 1})
	slow := f.commit("merged-pr", map[string]string{"code": "0", "sleep": "30"})
	running := f.enqueue(q, slow, "merged-pr")
	waitFor(t, q, running.ID, Running)
	waiting := f.enqueue(q, f.commit("closed-pr", map[string]string{"code": "0"}), "closed-pr")
	open := f.enqueue(q, f.commit("open-pr", map[string]string{"code": "0"}), "open-pr")
	// A push after its branch's PR merged, before any new PR, still runs.
	later := f.enqueue(q, f.commit("reused", map[string]string{"code": "0"}), "reused")
	f.gh.mu.Lock()
	f.gh.prs = []PRInfo{
		{Number: 7, State: "merged", Branch: "merged-pr", Head: slow, Merge: strings.Repeat("a", 40), MergedAt: time.Now()},
		{Number: 8, State: "closed", Branch: "closed-pr", Head: waiting.SHA},
		{Number: 9, State: "open", Branch: "open-pr", Head: open.SHA},
		{Number: 6, State: "merged", Branch: "reused", Head: strings.Repeat("b", 40), MergedAt: time.Now().Add(-time.Hour)},
	}
	f.gh.mu.Unlock()
	start := time.Now()
	q.dropClosedPRRuns("panyam/fake")

	for _, c := range []struct {
		id   int
		desc string
	}{{running.ID, "PR #7 merged"}, {waiting.ID, "PR #8 closed"}} {
		got, _ := q.Job(c.id)
		if got.State != Superseded || got.Err != c.desc {
			t.Errorf("run %d is %s (%q), want superseded with %q", c.id, got.State, got.Err, c.desc)
		}
		if !strings.Contains(f.gh.posted(), short(got.SHA)+" error "+c.desc) {
			t.Errorf("no %q status: %s", c.desc, f.gh.posted())
		}
	}
	waitFor(t, q, open.ID, Passed)
	waitFor(t, q, later.ID, Passed)
	if time.Since(start) > 10*time.Second {
		t.Errorf("the merged PR's run kept a worker for %s", time.Since(start))
	}
}

func TestDefaultBranchRunsEveryCommit(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{Workers: 1})
	first := f.enqueue(q, f.commit("main", map[string]string{"code": "0", "sleep": "1"}), "main")
	second := f.enqueue(q, f.commit("main", map[string]string{"code": "0"}), "main")
	waitFor(t, q, first.ID, Passed)
	waitFor(t, q, second.ID, Passed)
}

func TestWorkersLimit(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{Workers: 1})
	a := f.enqueue(q, f.commit("a", map[string]string{"code": "0", "sleep": "1"}), "a")
	waitFor(t, q, a.ID, Running)
	b := f.enqueue(q, f.commit("b", map[string]string{"code": "0"}), "b")
	if got := waitFor(t, q, b.ID, Queued, Running); got.State != Queued {
		t.Errorf("second job is %s while the only worker is busy", got.State)
	}
	waitFor(t, q, b.ID, Passed)
}

func TestRestartRunsUnfinished(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	q := f.queue(ctx, Options{})
	t.Cleanup(cancel)
	sha := f.commit("feature", map[string]string{"code": "0"})
	f.gh.missing[sha] = true
	j := f.enqueue(q, sha, "feature")
	cancel()
	q.Wait()

	f.gh.land(sha)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	q2 := f.queue(ctx2, Options{})
	waitFor(t, q2, j.ID, Passed)
	if next := f.enqueue(q2, f.commit("other", map[string]string{"code": "0"}), "other"); next.ID != j.ID+1 {
		t.Errorf("next id = %d, want %d", next.ID, j.ID+1)
	}
}

func TestRunnerMustBeLocalCI(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("feature", map[string]string{"code": "0"})
	base := filepath.Dir(f.runner)

	other := filepath.Join(base, "evil.sh")
	os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755)
	outside := filepath.Join(t.TempDir(), "local-ci.sh")
	os.WriteFile(outside, []byte("#!/bin/sh\n"), 0o755)
	link := filepath.Join(base, "sub", "local-ci.sh")
	os.MkdirAll(filepath.Dir(link), 0o755)
	os.Symlink(outside, link)

	for name, runner := range map[string]string{
		"another program":       other,
		"outside the roots":     outside,
		"a symlink out":         link,
		"a .. path":             filepath.Join(base, "sub", "..", "..", filepath.Base(filepath.Dir(outside)), "local-ci.sh"),
		"a runner that is gone": filepath.Join(base, "nope", "local-ci.sh"),
	} {
		if _, err := q.Enqueue(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Runner: runner}); err == nil {
			t.Errorf("%s: Enqueue took %s", name, runner)
		}
	}
	if n := len(q.Jobs()); n != 0 {
		t.Errorf("%d jobs queued, want 0", n)
	}
}

func TestPruneTakesLogsAndArtifacts(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{Keep: 1})
	first := waitFor(t, q, f.enqueue(q, f.commit("a", map[string]string{"code": "0"}), "a").ID, Passed)
	second := waitFor(t, q, f.enqueue(q, f.commit("b", map[string]string{"code": "0"}), "b").ID, Passed)
	if _, ok := q.Job(first.ID); ok {
		t.Error("the older run is still listed")
	}
	if _, err := os.Stat(timesPath(second.Log)); err != nil {
		t.Errorf("the kept run has no times: %v", err)
	}
	for _, p := range []string{first.Log, timesPath(first.Log), first.Artifacts} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there", p)
		}
	}
}

// A daemon killed mid-run leaves its worktree registered in the clone. The run, queued again
// with the same ID, must still check out there.
func TestRunAfterAKillLeftItsWorktree(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	first := waitFor(t, q, f.enqueue(q, f.commit("a", map[string]string{"code": "0"}), "a").ID, Passed)

	sha := f.commit("b", map[string]string{"code": "0"})
	clone := q.cloneFor("panyam/fake", f.clone)
	run(t, clone, "git", "fetch", "-q", f.clone, sha)
	wt := filepath.Join(f.root, "wt", "panyam_fake", fmt.Sprintf("%d-%s", first.ID+1, short(sha)))
	run(t, clone, "git", "worktree", "add", "-q", "--detach", wt, sha)
	os.RemoveAll(wt)

	j := waitFor(t, q, f.enqueue(q, sha, "b").ID, Passed, Failed, Errored)
	if j.State != Passed {
		t.Errorf("run %d = %s: %s", j.ID, j.State, j.Err)
	}
}

func TestPerRepoLeavesAWorkerForOtherRepos(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{Workers: 2, PerRepo: 1})
	busy := f.enqueue(q, f.commit("a", map[string]string{"code": "0", "sleep": "2"}), "a")
	waitFor(t, q, busy.ID, Running)
	same := f.enqueue(q, f.commit("b", map[string]string{"code": "0"}), "b")
	other, err := q.Enqueue(Request{Dir: f.clone, Repo: "panyam/other", SHA: f.commit("c", map[string]string{"code": "0"}), Branch: "c", Runner: f.runner})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, q, other.ID, Passed)
	if got, _ := q.Job(same.ID); got.State != Queued {
		t.Errorf("panyam/fake already holds its one slot, yet its second run is %s", got.State)
	}
	if got, _ := q.Job(busy.ID); got.State != Running {
		t.Errorf("the first run is %s; the other repo's run should have passed while it ran", got.State)
	}
	waitFor(t, q, same.ID, Passed)
}

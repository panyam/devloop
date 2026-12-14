package devci

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

// known gives the queue one job in the fixture's repo, as a push would, so Watch learns the clone.
func known(t *testing.T, f *fixture, q *Queue) {
	t.Helper()
	waitFor(t, q, f.enqueue(q, f.commit("feature", map[string]string{"code": "0"}), "feature").ID, Passed)
}

// pushMain commits on main, pushes it to the fixture's origin, and makes it GitHub's head.
func pushMain(t *testing.T, f *fixture, files map[string]string) string {
	t.Helper()
	sha := f.commit("main", files)
	run(t, f.clone, "git", "push", "-q", "origin", "main")
	f.gh.mu.Lock()
	f.gh.heads["main"] = sha
	f.gh.mu.Unlock()
	return sha
}

func mainJobs(q *Queue) []Job {
	var out []Job
	for _, j := range q.Jobs() {
		if j.Kind == KindMain {
			out = append(out, j)
		}
	}
	return out
}

// pinned is a scripts/local-ci that records how it was called and exits with the commit's code.
const pinned = "#!/bin/sh\necho \"pinned $*\" >>\"$PINNED_LOG\"\nexit \"$(cat code)\"\n"

func TestMainJobRunsThePinnedScript(t *testing.T) {
	f := newFixture(t)
	log := t.TempDir() + "/pinned.log"
	t.Setenv("PINNED_LOG", log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("main", map[string]string{"code": "0", "scripts/local-ci": pinned})

	j := q.add(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Branch: "main", Kind: KindMain})
	waitFor(t, q, j.ID, Passed)
	b, _ := os.ReadFile(log)
	if got := strings.TrimSpace(string(b)); got != "pinned local-ci --sha "+sha+" --branch main" {
		t.Errorf("pinned script saw %q", got)
	}

	f.commit("other", map[string]string{"code": "0"})
	run(t, f.clone, "git", "rm", "-q", "scripts/local-ci")
	run(t, f.clone, "git", "commit", "-qm", "drop the pin")
	bare := run(t, f.clone, "git", "rev-parse", "HEAD")
	if got := waitFor(t, q, q.add(Request{Dir: f.clone, Repo: "panyam/fake", SHA: bare, Branch: "other", Kind: KindMain}).ID, Errored); !strings.Contains(got.Err, "has no scripts/local-ci") {
		t.Errorf("Err = %q", got.Err)
	}

	if _, err := q.Enqueue(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Runner: f.runner, Kind: KindMain}); err == nil {
		t.Error("a request started a main run")
	}
}

func TestWatchRunsNewHeads(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	for i := range 10 {
		pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned, "n": string(rune('a' + i))})
	}
	head := f.gh.heads["main"]
	if w := q.Scan(); len(w) != 1 || w[0].Head != head || w[0].Branch != "main" {
		t.Fatalf("Scan = %+v", w)
	}
	q.Scan()
	jobs := mainJobs(q)
	if len(jobs) != 1 || jobs[0].SHA != head {
		t.Fatalf("main jobs = %+v, want one for the head after ten pushes", jobs)
	}
	waitFor(t, q, jobs[0].ID, Passed)
}

func TestWatchLeavesGitHubModeAlone(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned})
	if w := q.Scan(); len(w) != 0 || len(mainJobs(q)) != 0 {
		t.Errorf("a repo in github mode got watched: %+v", w)
	}
}

func TestWatchSkipsAVersionCommit(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned})
	q.Scan()
	parent := waitFor(t, q, mainJobs(q)[0].ID, Passed)

	version := f.commit("main", map[string]string{"VERSION": "1.2.3"})
	run(t, f.clone, "git", "tag", "v1.2.3")
	run(t, f.clone, "git", "push", "-q", "origin", "main", "v1.2.3")
	f.gh.mu.Lock()
	f.gh.heads["main"] = version
	f.gh.mu.Unlock()
	q.Scan()

	jobs := mainJobs(q)
	if len(jobs) != 2 || jobs[0].SHA != version || jobs[0].State != Skipped {
		t.Fatalf("jobs = %+v, want the version commit skipped", jobs)
	}
	if !strings.Contains(jobs[0].Err, fmt.Sprintf("#%d", parent.ID)) {
		t.Errorf("skip reason %q doesn't name run #%d", jobs[0].Err, parent.ID)
	}
	if !strings.Contains(f.gh.posted(), short(version)+" success version commit") {
		t.Errorf("no green ci/local for the version commit: %s", f.gh.posted())
	}
}

// ownClone returns devci's clone of repo, which its first run makes.
func ownClone(t *testing.T, q *Queue, repo string) string {
	t.Helper()
	c, ok := q.cloneOf(repo)
	if !ok {
		t.Fatalf("%s isn't onboarded", repo)
	}
	return c.Dir
}

func TestWatchUsesItsOwnClone(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	// The newest push came from a worktree that's gone now.
	wt := t.TempDir() + "/wt"
	sha := f.commit("other", map[string]string{"code": "0"})
	run(t, f.clone, "git", "worktree", "add", "-q", "--detach", wt, sha)
	j, err := q.Enqueue(Request{Dir: wt, Repo: "panyam/fake", SHA: sha, Branch: "other", Runner: f.runner})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, q, j.ID, Passed)
	run(t, f.clone, "git", "worktree", "remove", "--force", wt)

	// Then the clone it pushed from is deleted too, as a scratch clone is.
	head := pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned})
	if err := os.RemoveAll(f.clone); err != nil {
		t.Fatal(err)
	}
	if w := q.Scan(); len(w) != 1 || w[0].Dir != ownClone(t, q, "panyam/fake") || w[0].Head != head {
		t.Fatalf("Scan = %+v, want devci's clone at %s", w, short(head))
	}
	jobs := mainJobs(q)
	if len(jobs) != 1 || waitFor(t, q, jobs[0].ID, Passed, Failed, Errored).State != Passed {
		t.Errorf("main runs after the user's clone went = %+v", jobs)
	}
}

// status returns what the last Scan found for repo.
func status(t *testing.T, q *Queue, repo string) RepoStatus {
	t.Helper()
	repos, _ := q.Repos()
	for _, r := range repos {
		if r.Repo == repo {
			return r
		}
	}
	t.Fatalf("no status for %s in %+v", repo, repos)
	return RepoStatus{}
}

// rescan forgets the cached CI_MODEs, so the next Scan reads them again.
func rescan(q *Queue) {
	q.watch.mu.Lock()
	q.watch.modes = nil
	q.watch.mu.Unlock()
	q.Scan()
}

func TestScanSaysWhyARepoIsntWatched(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned})

	q.Scan()
	r := status(t, q, "panyam/fake")
	if r.Watched || r.ModeText() != "unset" || !strings.Contains(r.Why, "CI_MODE isn't set") || !strings.Contains(r.Why, "CI_MODE=local in the shell") {
		t.Errorf("unset mode: %+v", r)
	}
	if r.Dir != ownClone(t, q, "panyam/fake") || r.Branch != "main" || r.LastState != Passed {
		t.Errorf("clone or last run: %+v", r)
	}

	f.gh.modes["panyam/fake"] = "github"
	rescan(q)
	if r := status(t, q, "panyam/fake"); r.Watched || !strings.Contains(r.Why, "CI_MODE on GitHub is github") {
		t.Errorf("github mode: %+v", r)
	}

	f.gh.modes["panyam/fake"] = "local"
	rescan(q)
	if r := status(t, q, "panyam/fake"); !r.Watched || r.Why != "" || r.ModeText() != "local" {
		t.Errorf("local mode: %+v", r)
	}

	// A failed read keeps the last answer.
	f.gh.mu.Lock()
	f.gh.modeErr = fmt.Errorf("HTTP 502")
	f.gh.mu.Unlock()
	q.watch.mu.Lock()
	m := q.watch.modes["panyam/fake"]
	m.at = m.at.Add(-2 * modeEvery)
	q.watch.modes["panyam/fake"] = m
	q.watch.mu.Unlock()
	q.Scan()
	if r := status(t, q, "panyam/fake"); !r.Watched {
		t.Errorf("a GitHub hiccup unwatched the repo: %+v", r)
	}

	// With no answer to keep, it says why.
	rescan(q)
	if r := status(t, q, "panyam/fake"); r.Watched || r.ModeText() != "" || !strings.Contains(r.Why, "couldn't read CI_MODE: HTTP 502") {
		t.Errorf("mode error: %+v", r)
	}

	gone := t.TempDir() + "/gone"
	q.skip(Request{Dir: gone, Repo: "panyam/gone", SHA: pushMain(t, f, map[string]string{"n": "1"}), Kind: KindMain}, "test")
	q.Scan()
	if r := status(t, q, "panyam/gone"); r.Watched || r.Dir != "" || r.ModeText() != "" || !strings.Contains(r.Why, "devci has no clone of it yet") {
		t.Errorf("no clone: %+v", r)
	}
	if repos, _ := q.Repos(); repos[0].Repo != "panyam/gone" {
		t.Errorf("Repos isn't newest run first: %+v", repos)
	}
}

func TestScanReadsTheQueueSettings(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned})

	q.Scan()
	if r := status(t, q, "panyam/fake"); r.Queue.On || r.QueueText() != "off" {
		t.Errorf("unset: %+v %q", r.Queue, r.QueueText())
	}

	// github mode still reads it: the queue doesn't need CI_MODE local.
	f.gh.mu.Lock()
	f.gh.modes["panyam/fake"] = "github"
	f.gh.vars = map[string]string{"panyam/fake CI_QUEUE": "on"}
	f.gh.mu.Unlock()
	rescanVars(q)
	if r := status(t, q, "panyam/fake"); !r.Queue.On || r.Queue.Max != DefaultQueueMax || r.QueueText() != "on, max 4" {
		t.Errorf("on: %+v %q", r.Queue, r.QueueText())
	}

	f.gh.mu.Lock()
	f.gh.vars["panyam/fake CI_QUEUE_MAX"] = "6"
	f.gh.mu.Unlock()
	rescanVars(q)
	if r := status(t, q, "panyam/fake"); r.Queue.Max != 6 {
		t.Errorf("max 6: %+v", r.Queue)
	}

	f.gh.mu.Lock()
	f.gh.vars["panyam/fake CI_QUEUE_MAX"] = "lots"
	f.gh.mu.Unlock()
	rescanVars(q)
	if r := status(t, q, "panyam/fake"); r.Queue.Max != DefaultQueueMax {
		t.Errorf("a max that isn't a number: %+v", r.Queue)
	}
}

// rescanVars scans again with every cached variable expired.
func rescanVars(q *Queue) {
	q.watch.mu.Lock()
	q.watch.vars = nil
	q.watch.mu.Unlock()
	q.Scan()
}

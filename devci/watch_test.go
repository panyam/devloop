package serve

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

	bare := f.commit("other", map[string]string{"code": "0"})
	run(t, f.clone, "git", "rm", "-q", "scripts/local-ci")
	run(t, f.clone, "git", "commit", "-qm", "drop the pin")
	bare = run(t, f.clone, "git", "rev-parse", "HEAD")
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

func TestWatchSkipsAGoneWorktree(t *testing.T) {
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

	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned})
	if w := q.Scan(); len(w) != 1 || w[0].Dir != f.clone {
		t.Errorf("Scan = %+v, want the clone from the older job", w)
	}
}

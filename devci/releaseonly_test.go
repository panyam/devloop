package devci

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// make tag-next pushes "release: " commits through the pre-push hook. They change only versions,
// so they skip when the commit they build on passed.
func TestReleaseCommitsSkip(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	base := waitFor(t, q, f.enqueue(q, f.commit("main", map[string]string{"code": "0"}), "main").ID, Passed)

	run(t, f.clone, "git", "commit", "-q", "--allow-empty", "-m", "release: v1.0.1")
	run(t, f.clone, "git", "commit", "-q", "--allow-empty", "-m", "release: restore in-repo replaces after v1.0.1")
	head := run(t, f.clone, "git", "rev-parse", "HEAD")
	j := waitFor(t, q, f.enqueue(q, head, "main").ID, Skipped, Passed, Failed)
	if j.State != Skipped || !strings.Contains(j.Err, fmt.Sprintf("run #%d passed", base.ID)) {
		t.Fatalf("two release commits on a passed run: %s %q, want skipped", j.State, j.Err)
	}
	if got := f.gh.posted(); !strings.Contains(got, short(head)+" success release commit") {
		t.Errorf("statuses = %q, want success on %s", got, short(head))
	}

	// make tag-next pushes from devci's own worktree, which is removed before the run lands.
	wt := f.root + "-tagwt"
	run(t, f.clone, "git", "worktree", "add", "-q", "--detach", wt, head)
	run(t, wt, "git", "commit", "-q", "--allow-empty", "-m", "release: v1.0.2")
	again := run(t, wt, "git", "rev-parse", "HEAD")
	run(t, wt, "git", "push", "-q", "origin", "HEAD:refs/heads/main")
	f.gh.mu.Lock()
	f.gh.missing[again] = true
	f.gh.mu.Unlock()
	queued, err := q.Enqueue(Request{Dir: wt, Repo: "panyam/fake", SHA: again, Branch: "main", Runner: f.runner})
	if err != nil {
		t.Fatal(err)
	}
	run(t, f.clone, "git", "worktree", "remove", "--force", wt)
	f.gh.mu.Lock()
	delete(f.gh.missing, again)
	f.gh.mu.Unlock()
	if j := waitFor(t, q, queued.ID, Skipped, Passed, Failed); j.State != Skipped {
		t.Errorf("a release commit pushed from a removed worktree: %s %q, want skipped", j.State, j.Err)
	}

	// The same kind of commit on a branch runs: only make tag-next's push to main skips.
	run(t, f.clone, "git", "checkout", "-q", "-b", "feature")
	run(t, f.clone, "git", "commit", "-q", "--allow-empty", "-m", "release: on a branch")
	if j := waitFor(t, q, f.enqueue(q, run(t, f.clone, "git", "rev-parse", "HEAD"), "feature").ID, Skipped, Passed, Failed); j.State == Skipped {
		t.Error("a release commit on a branch skipped")
	}

	// A change after a release commit runs, though the release commit was skipped.
	run(t, f.clone, "git", "checkout", "-q", "main")
	change := f.commit("main", map[string]string{"code": "0", "more": "x"})
	if j := waitFor(t, q, f.enqueue(q, change, "main").ID, Skipped, Passed, Failed); j.State == Skipped {
		t.Error("a change after a release commit skipped")
	}
}

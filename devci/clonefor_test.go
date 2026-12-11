package devci

import (
	"context"
	"strings"
	"testing"
)

// A run pushed from a worktree that's since been removed still gets its release, its heavy
// workflows and a heavy run, through devci's clone of the repo.
func TestGoneWorktreeUsesTheClone(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)

	sha := f.commit("main", map[string]string{"code": "0", "scripts/local-ci": heavyPinned,
		"Makefile": "ci-heavy:\n\t@true\n", ".github/workflows/codeql.yml": "on:\n  release:\n  workflow_dispatch:\n"})
	run(t, f.clone, "git", "tag", "v1.0.0")
	run(t, f.clone, "git", "push", "-q", "origin", "main", "v1.0.0")
	f.gh.heads["main"] = sha
	wt := t.TempDir() + "/wt"
	run(t, f.clone, "git", "worktree", "add", "-q", "--detach", wt, sha)
	pushed, err := q.Enqueue(Request{Dir: wt, Repo: "panyam/fake", SHA: sha, Branch: "main", Runner: f.runner})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, q, pushed.ID, Passed)
	run(t, f.clone, "git", "worktree", "remove", "--force", wt)
	j, _ := q.Job(pushed.ID)
	own := ownClone(t, q, "panyam/fake")
	if _, err := q.refresh("panyam/fake", own, "main"); err != nil {
		t.Fatal(err)
	}

	if h, err := q.Heavy(j); err != nil || len(h.Workflows) != 1 {
		t.Errorf("Heavy = %+v, %v", h, err)
	}
	if r := q.Release(j); r == nil || r.Tag != "v1.0.0" {
		t.Errorf("Release = %+v", r)
	}
	h, err := q.RunHeavyHere(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := waitFor(t, q, h.ID, Passed, Errored, Failed); got.State != Passed || got.Dir != own {
		t.Errorf("heavy run = %s in %s (%s)", got.State, got.Dir, got.Err)
	}
	if strings.Contains(f.gh.posted(), "couldn't") {
		t.Errorf("statuses: %s", f.gh.posted())
	}
}

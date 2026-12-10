package serve

import (
	"context"
	"strings"
	"testing"
	"time"
)

const tagNextMakefile = "tag-next:\n\tgit commit -q --allow-empty -m 'Release v1.0.1'\n\tgit tag v1.0.1\n\tgit push -q origin HEAD:$(LOCAL_CI_BRANCH) v1.0.1\n"

func waitTagged(t *testing.T, q *Queue, id int) TagResult {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if j, _ := q.Job(id); j.Tagged != nil {
			return *j.Tagged
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d never got a tag result", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTagNextAfterAPass(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned, "Makefile": tagNextMakefile})
	q.Scan()
	j := mainJobs(q)[0]
	res := waitTagged(t, q, j.ID)
	head, _ := remoteHead(f.clone, "main")
	if strings.Join(res.Tags, " ") != "v1.0.1" || res.Commit != head || head == j.SHA || res.Note != "" {
		t.Fatalf("tag result = %+v, origin main at %s", res, head)
	}

	f.gh.mu.Lock()
	f.gh.heads["main"] = head
	f.gh.mu.Unlock()
	q.Scan()
	if jobs := mainJobs(q); len(jobs) != 2 || jobs[0].SHA != head || jobs[0].State != Skipped {
		t.Errorf("after tag-next, jobs = %+v, want its version commit skipped", jobs)
	}
}

func TestTagNextLeavesAlone(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	main := func(sha string) TagResult {
		t.Helper()
		j := q.add(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Branch: "main", Kind: KindMain})
		waitFor(t, q, j.ID, Passed)
		return waitTagged(t, q, j.ID)
	}

	moved := pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned, "Makefile": tagNextMakefile})
	pushMain(t, f, map[string]string{"x": "1"})
	if res := main(moved); !strings.Contains(res.Note, "moved on to") || len(res.Tags) != 0 {
		t.Errorf("a moved head: %+v", res)
	}

	tagged := pushMain(t, f, map[string]string{"y": "1"})
	run(t, f.clone, "git", "tag", "v2.0.0")
	run(t, f.clone, "git", "push", "-q", "origin", "v2.0.0")
	if res := main(tagged); res.Note != "already tagged v2.0.0" {
		t.Errorf("an already tagged head: %+v", res)
	}

	run(t, f.clone, "git", "rm", "-q", "Makefile")
	plain := pushMain(t, f, map[string]string{"z": "1"})
	if res := main(plain); !strings.Contains(res.Note, "no make tag-next") {
		t.Errorf("a repo without tag-next: %+v", res)
	}
}

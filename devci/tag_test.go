package devci

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
	jobs := mainJobs(q)
	if len(jobs) != 2 || jobs[0].SHA != head || jobs[0].State != Skipped {
		t.Fatalf("after tag-next, jobs = %+v, want its version commit skipped", jobs)
	}

	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	get := func(path string) string {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	list := get("/")
	for _, want := range []string{"Watching <a href=", `>panyam/fake</a> <code>main</code> at <code>` + short(head), `<span class="kind">main</span>`, "→ <code>v1.0.1</code>", `class="pill skipped">skipped`} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	if page := get(fmt.Sprintf("/runs/%d", j.ID)); !strings.Contains(page, "make tag-next: tagged") || !strings.Contains(page, "<code>v1.0.1</code></a> on") || !strings.Contains(page, "tag-next.log\">log</a>") {
		t.Errorf("run page lacks the tag result: %s", page)
	}
	if page := get(fmt.Sprintf("/runs/%d", jobs[0].ID)); !strings.Contains(page, fmt.Sprintf("version commit; its parent passed in run #%d", j.ID)) {
		t.Errorf("skipped run's page lacks its reason: %s", page)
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

// oneauth's release pushes the tagged version commit, then a commit restoring in-repo replaces,
// so the version tag sits below origin's new head.
func TestTagNextFindsATagBelowTheHead(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	twoCommits := "tag-next:\n\tgit commit -q --allow-empty -m 'release: v1.0.1'\n\tgit tag v1.0.1\n" +
		"\tgit commit -q --allow-empty -m 'release: restore in-repo replaces after v1.0.1'\n\tgit push -q origin HEAD:$(LOCAL_CI_BRANCH) v1.0.1\n"
	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned, "Makefile": twoCommits})
	q.Scan()
	j := mainJobs(q)[0]
	res := waitTagged(t, q, j.ID)
	head, _ := remoteHead(f.clone, "main")
	if strings.Join(res.Tags, " ") != "v1.0.1" || res.Commit != head || res.Note != "" {
		t.Fatalf("tag result = %+v, origin main at %s", res, head)
	}
}

// A main run's folder can be a worktree that's gone by the time tag-next runs, such as the
// worktree a branch was pushed from. tag-next uses another clone of the repo then.
func TestTagNextWhenTheRunsFolderIsGone(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)

	sha := pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned, "Makefile": tagNextMakefile})
	gone := t.TempDir() + "/gone"
	j := Job{Request: Request{Dir: gone, Repo: "panyam/fake", SHA: sha, Branch: "main", Kind: KindMain}, ID: 99, Artifacts: t.TempDir()}
	res := q.tagNextResult(ctx, &j)
	if strings.Join(res.Tags, " ") != "v1.0.1" || res.Note != "" {
		t.Fatalf("tag result = %+v, want v1.0.1 from the clone", res)
	}
}

// A repo with no version file, such as templar, gets its tag on the green commit itself, and
// tag-next pushes no new commit.
func TestTagNextTagsTheGreenCommit(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned, "Makefile": "tag-next:\n\tgit tag v1.0.1\n\tgit push -q origin v1.0.1\n"})
	q.Scan()
	j := mainJobs(q)[0]
	res := waitTagged(t, q, j.ID)
	if strings.Join(res.Tags, " ") != "v1.0.1" || res.Commit != j.SHA || res.Note != "" {
		t.Fatalf("tag result = %+v, want v1.0.1 on %s", res, short(j.SHA))
	}
}

// tag-next exits 0 without tagging when nothing is unreleased, as when a release already took
// the commit. The note says that, not that a version commit is missing.
func TestTagNextWithNothingToTag(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned, "Makefile": "tag-next:\n\t@echo nothing to tag\n"})
	q.Scan()
	res := waitTagged(t, q, mainJobs(q)[0].ID)
	if len(res.Tags) != 0 || res.Note != "make tag-next tagged nothing; its log says why" {
		t.Fatalf("tag result = %+v", res)
	}
}

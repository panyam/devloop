package devci

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRelease(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})

	run(t, f.clone, "git", "tag", "v1.0.0")
	run(t, f.clone, "git", "tag", "v1.0.1-dev.1", "HEAD")
	head := f.commit("feature", map[string]string{"code": "0", "a": "1"})
	prRun := waitFor(t, q, f.enqueue(q, head, "feature").ID, Passed)
	run(t, f.clone, "git", "checkout", "-q", "main")
	run(t, f.clone, "git", "merge", "-q", "--no-ff", "feature", "-m", "Merge pull request #5 from panyam/feature", "-m", "Add a feature")
	f.commit("main", map[string]string{"b": "1"})
	run(t, f.clone, "git", "commit", "-q", "--amend", "-m", "Tidy the docs (#6)")
	f.commit("main", map[string]string{"VERSION": "1.1.0"})
	run(t, f.clone, "git", "commit", "-q", "--amend", "-m", "Release v1.1.0")
	rel := run(t, f.clone, "git", "rev-parse", "HEAD")
	run(t, f.clone, "git", "tag", "v1.1.0")
	run(t, f.clone, "git", "tag", "sub/v1.1.0")
	run(t, f.clone, "git", "push", "-q", "--tags", "origin", "main")
	if _, err := q.refresh("panyam/fake", ownClone(t, q, "panyam/fake"), "main"); err != nil {
		t.Fatal(err)
	}

	r := q.Release(Job{Request: Request{Dir: f.clone, Repo: "panyam/fake", SHA: rel}})
	if r == nil {
		t.Fatal("no release at a tagged commit")
	}
	if r.Tag != "v1.1.0" || r.Prev != "v1.0.0" {
		t.Errorf("tag %s prev %s, want v1.1.0 after v1.0.0 (the dev tag doesn't count)", r.Tag, r.Prev)
	}
	if len(r.PRs) != 2 {
		t.Fatalf("PRs = %+v, want #6 and #5", r.PRs)
	}
	if p := r.PRs[1]; p.Number != 5 || p.Title != "Add a feature" || p.Head != head || p.RunID != prRun.ID || p.State != Passed {
		t.Errorf("PR 5 = %+v, want its title, head and run %d", p, prRun.ID)
	}
	if p := r.PRs[0]; p.Number != 6 || p.Title != "Tidy the docs" || p.RunID != 0 {
		t.Errorf("PR 6 = %+v, want the squash merge with no run", p)
	}
	if len(r.Direct) != 1 || r.Direct[0] != short(rel)+" Release v1.1.0" {
		t.Errorf("Direct = %v, want only the release commit", r.Direct)
	}
	if q.Release(Job{Request: Request{Dir: f.clone, Repo: "panyam/fake", SHA: head}}) != nil {
		t.Error("an untagged commit has a release")
	}

	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	relRun := waitFor(t, q, f.enqueue(q, rel, "main").ID, Passed)
	get := func(path string) string {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	page := get(fmt.Sprintf("/runs/%d", relRun.ID))
	for _, want := range []string{"<h2>Release v1.1.0</h2>", "<code>v1.0.0</code>", "2 PRs and 1 direct commit.", "Add a feature",
		fmt.Sprintf(`<a href="/runs/%d">#%d</a> <span class="passed">passed</span>`, prRun.ID, prRun.ID)} {
		if !strings.Contains(page, want) {
			t.Errorf("release page lacks %q", want)
		}
	}
	if body := get(fmt.Sprintf("/runs/%d/release", relRun.ID)); !strings.Contains(body, `"tag":"v1.1.0"`) {
		t.Errorf("/release = %s", body)
	}
	if body := get(fmt.Sprintf("/runs/%d", prRun.ID)); strings.Contains(body, "<h2>Release") {
		t.Error("a PR run's page has a release section")
	}
}

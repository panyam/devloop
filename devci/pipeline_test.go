package serve

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// prBranch commits on a branch, runs it as a push would, and merges it into main the way
// GitHub does, returning the PR's head and merge commits.
func prBranch(t *testing.T, f *fixture, q *Queue, n int, code string, merge bool) (head, mergeSHA string, runID int) {
	t.Helper()
	branch := fmt.Sprintf("pr%d", n)
	head = f.commit(branch, map[string]string{"code": code, branch: "x"})
	want := Passed
	if code != "0" {
		want = Failed
	}
	runID = waitFor(t, q, f.enqueue(q, head, branch).ID, want).ID
	if !merge {
		return head, "", runID
	}
	run(t, f.clone, "git", "checkout", "-q", "main")
	run(t, f.clone, "git", "merge", "-q", "--no-ff", branch, "-m", fmt.Sprintf("Merge pull request #%d from panyam/%s", n, branch))
	run(t, f.clone, "git", "push", "-q", "origin", "main")
	return head, run(t, f.clone, "git", "rev-parse", "HEAD"), runID
}

func mainRun(t *testing.T, f *fixture, q *Queue, sha string) int {
	t.Helper()
	return waitFor(t, q, f.enqueue(q, sha, "main").ID, Passed).ID
}

func tagMain(t *testing.T, f *fixture, tag string) {
	t.Helper()
	run(t, f.clone, "git", "checkout", "-q", "main")
	run(t, f.clone, "git", "commit", "-q", "--allow-empty", "-m", "Release "+tag)
	run(t, f.clone, "git", "tag", tag)
	run(t, f.clone, "git", "push", "-q", "origin", "main", tag)
}

func stageText(pp PRPipeline) string {
	var b []string
	for _, s := range pp.Stages {
		b = append(b, s.Name+"="+s.State+":"+s.Text)
	}
	return strings.Join(b, " | ")
}

func TestPipeline(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	repo := "panyam/fake"

	h0, m0, _ := prBranch(t, f, q, 10, "0", true)
	tagMain(t, f, "v1.0.0")
	h1, m1, light1 := prBranch(t, f, q, 11, "0", true)
	run1 := mainRun(t, f, q, m1)
	tagMain(t, f, "v1.0.1")
	h2, m2, _ := prBranch(t, f, q, 12, "0", true)
	h3, m3, _ := prBranch(t, f, q, 13, "0", true)
	run3 := mainRun(t, f, q, m3)
	h4, _, light4 := prBranch(t, f, q, 14, "1", false)
	h5 := f.commit("pr15", map[string]string{"code": "0"})

	f.gh.mu.Lock()
	f.gh.prs = []PRInfo{
		{Number: 15, State: "open", Head: h5, URL: "u15", Title: "five"},
		{Number: 14, State: "open", Head: h4, Auto: true, URL: "u14", Title: "four"},
		{Number: 13, State: "merged", Head: h3, Merge: m3, URL: "u13", Title: "three"},
		{Number: 12, State: "merged", Head: h2, Merge: m2, URL: "u12", Title: "two"},
		{Number: 11, State: "merged", Head: h1, Merge: m1, URL: "u11", Title: "one"},
		{Number: 10, State: "merged", Head: h0, Merge: m0, URL: "u10", Title: "zero"},
		{Number: 9, State: "closed", Head: h0, URL: "u9", Title: "dropped"},
	}
	f.gh.releases = []ReleaseInfo{{Tag: "v1.0.1", URL: "r101"}, {Tag: "v1.0.0", URL: "r100"}}
	f.gh.mu.Unlock()

	p := q.Pipeline(repo)
	if p.Err != "" {
		t.Fatal(p.Err)
	}
	got := map[int]PRPipeline{}
	for _, pp := range p.PRs {
		got[pp.PR.Number] = pp
	}
	if _, ok := got[10]; ok {
		t.Error("#10 shipped in v1.0.0, before the newest release, and still shows")
	}
	if _, ok := got[9]; ok {
		t.Error("a closed PR shows")
	}

	want := map[int]string{
		11: fmt.Sprintf("light CI=done:run #%d passed | merge=done:merged as %s | main run=done:run #%d passed | version=done:in v1.0.1 | release=done:released v1.0.1 | heavy=done:1 passed", light1, short(m1), run1),
		12: fmt.Sprintf("main run=done:covered by run #%d, passed | version=none:not tagged yet | release=none:not released yet | heavy=none:after the release", run3),
		13: fmt.Sprintf("main run=done:run #%d passed | version=none:not tagged yet", run3),
		14: fmt.Sprintf("light CI=failed:run #%d failed | merge=waiting:auto-merge on", light4),
		15: "light CI=none:no local run | merge=waiting:open",
	}
	for n, w := range want {
		pp, ok := got[n]
		if !ok {
			t.Errorf("#%d is missing", n)
			continue
		}
		have := stageText(pp)
		for _, part := range strings.Split(w, " | ") {
			if !strings.Contains(have, part) {
				t.Errorf("#%d lacks %q:\n%s", n, part, have)
			}
		}
	}
	if n := len(got[14].Stages); n != 2 {
		t.Errorf("an open PR has %d stages, want light CI and merge", n)
	}

	edges := map[string]bool{}
	for _, e := range p.Edges {
		edges[e[0]+">"+e[1]] = true
	}
	for _, e := range []string{
		fmt.Sprintf("pr-11>run-%d", run1), fmt.Sprintf("run-%d>tag-v1.0.1", run1), "tag-v1.0.1>rel-v1.0.1",
		fmt.Sprintf("pr-12>run-%d", run3), fmt.Sprintf("pr-13>run-%d", run3),
	} {
		if !edges[e] {
			t.Errorf("DAG lacks %s; edges %v", e, p.Edges)
		}
	}
	if q.Pipeline(repo) != p {
		t.Error("a second call within a minute worked the pipeline out again")
	}
	if pp := q.PipelineFor(repo, m3); pp == nil || pp.PR.Number != 13 {
		t.Errorf("PipelineFor the merge commit = %+v", pp)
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
	page := get("/pipeline?repo=panyam/fake")
	for _, want := range []string{
		`<svg class="dag"`, `<text class="dag-head"`, "✓ #11 one", "✓ release v1.0.1", `class="dag-edge"`,
		`<span class="stage stage-done" title="release">✓ release: <a href="r101">released v1.0.1</a></span>`,
		`<span class="stage stage-failed" title="light CI">✗ light CI:`,
		`<span class="stage stage-waiting" title="merge">◷ merge: <a href="u14">auto-merge on</a></span>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("/pipeline lacks %q", want)
		}
	}
	if page := get(fmt.Sprintf("/runs/%d", run3)); !strings.Contains(page, `Pipeline of <a href="u13">#13</a>`) || !strings.Contains(page, "main run: <a href=") {
		t.Errorf("the merge commit's run page lacks #13's strip")
	}
	if page := get(fmt.Sprintf("/runs/%d", light1)); !strings.Contains(page, `Pipeline of <a href="u11">#11</a>`) {
		t.Errorf("the PR head's run page lacks #11's strip")
	}
}

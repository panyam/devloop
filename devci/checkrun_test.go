package serve

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCheckOutput(t *testing.T) {
	f := newFixture(t)
	sha := f.commit("main", map[string]string{
		"pkg/store.go":      "package pkg\n",
		"pkg/store_test.go": "package pkg\n",
		"a/dup_test.go":     "package a\n",
		"b/dup_test.go":     "package b\n",
		"web/src/app.ts":    "x\n",
	})
	dir := t.TempDir()
	art := filepath.Join(dir, "art")
	os.MkdirAll(art, 0o755)
	log := filepath.Join(dir, "run.log")
	os.WriteFile(log, []byte(`local-ci: make ci at abc
ci: lint pass, 2s
ci: test FAIL, 12s
ci: web FAIL, 3s
local-ci: report at https://github.com/panyam/fake/blob/ci-reports/abc.md
`), 0o644)
	os.WriteFile(filepath.Join(art, "test.log"), []byte(`=== RUN   TestPut
    store_test.go:41: got 3, want 4
    dup_test.go:7: ambiguous, so no annotation
--- FAIL: TestPut (0.01s)
pkg/missing.go:3:1: a file that isn't at the commit
FAIL
`), 0o644)
	os.WriteFile(filepath.Join(art, "web.log"), []byte("web/src/app.ts(12,5): error TS2322: Type 'string' is not assignable\n"), 0o644)

	start := time.Now()
	j := Job{ID: 9, State: Failed, Log: log, Artifacts: art, Started: start, Finished: start.Add(15 * time.Second)}
	j.SHA = sha
	out := checkOutput(j, f.clone)

	if out.Title != "make ci failed: 2 of 3 steps" {
		t.Errorf("Title = %q", out.Title)
	}
	for _, want := range []string{"Run #9 of `make ci` at `" + short(sha) + "`, 15s.", "[Report](https://github.com/panyam/fake/blob/ci-reports/abc.md)", "| lint | pass | 2s |", "| test | **FAIL** | 12s |"} {
		if !strings.Contains(out.Summary, want) {
			t.Errorf("Summary lacks %q:\n%s", want, out.Summary)
		}
	}
	if !strings.Contains(out.Text, "### test\n\n```text\n=== RUN   TestPut") || !strings.Contains(out.Text, "### web") {
		t.Errorf("Text = %s", out.Text)
	}
	want := []Annotation{
		{Path: "pkg/store_test.go", StartLine: 41, EndLine: 41, Level: "failure", Title: "test", Message: "got 3, want 4"},
		{Path: "web/src/app.ts", StartLine: 12, EndLine: 12, Level: "failure", Title: "web", Message: "error TS2322: Type 'string' is not assignable"},
	}
	if len(out.Annotations) != len(want) {
		t.Fatalf("Annotations = %+v", out.Annotations)
	}
	for i := range want {
		if out.Annotations[i] != want[i] {
			t.Errorf("annotation %d = %+v, want %+v", i, out.Annotations[i], want[i])
		}
	}

	j.State = Passed
	os.WriteFile(log, []byte("ci: lint pass, 2s\n"), 0o644)
	if out := checkOutput(j, f.clone); out.Title != "make ci passed: 1 step" || out.Text != "" || len(out.Annotations) != 0 {
		t.Errorf("a pass = %+v", out)
	}
}

func TestCheckOutputCapsAnnotations(t *testing.T) {
	f := newFixture(t)
	sha := f.commit("main", map[string]string{"x.go": "package x\n"})
	dir := t.TempDir()
	log := filepath.Join(dir, "run.log")
	var b strings.Builder
	b.WriteString("ci: vet FAIL\n")
	for i := 1; i <= 60; i++ {
		b.WriteString("x.go:" + strconv.Itoa(i) + ": unused\n")
	}
	os.WriteFile(log, []byte(b.String()), 0o644)
	j := Job{State: Failed, Log: log}
	j.SHA = sha
	out := checkOutput(j, f.clone)
	if len(out.Annotations) != maxAnnotations || !strings.Contains(out.Text, "10 more findings") {
		t.Errorf("%d annotations, text %q", len(out.Annotations), out.Text)
	}
}

func TestRunsPostCheckRuns(t *testing.T) {
	f := newFixture(t)
	app, api := testApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{App: app, URL: "http://localci:7317"})

	pass := waitFor(t, q, f.enqueue(q, f.commit("a", map[string]string{"code": "0"}), "a").ID, Passed)
	failed := waitFor(t, q, f.enqueue(q, f.commit("b", map[string]string{"code": "1"}), "b").ID, Failed)
	slow := f.enqueue(q, f.commit("c", map[string]string{"code": "0", "sleep": "30"}), "c")
	waitFor(t, q, slow.ID, Running)
	waitFor(t, q, f.enqueue(q, f.commit("c", map[string]string{"code": "0"}), "c").ID, Passed)

	api.mu.Lock()
	reqs, bodies := strings.Join(api.requests, "\n"), strings.Join(api.bodies, "\n")
	api.mu.Unlock()
	if got := strings.Count(reqs, "POST /repos/panyam/fake/check-runs token"); got < 4 {
		t.Errorf("%d check runs created, want one per run:\n%s", got, reqs)
	}
	if !strings.Contains(reqs, "PATCH /repos/panyam/fake/check-runs/5 token") {
		t.Errorf("no check run completed:\n%s", reqs)
	}
	for _, want := range []string{
		`"status":"in_progress"`,
		`"conclusion":"success"`, `"title":"make ci passed: 1 step"`,
		`"conclusion":"failure"`,
		`"conclusion":"cancelled"`,
		fmt.Sprintf(`"details_url":"http://localci:7317/runs/%d"`, pass.ID),
		fmt.Sprintf(`"details_url":"http://localci:7317/runs/%d"`, failed.ID),
	} {
		if !strings.Contains(bodies, want) {
			t.Errorf("no request body has %s", want)
		}
	}
	if j, _ := q.Job(pass.ID); j.CheckRun != 5 || j.CheckErr != "" {
		t.Errorf("job check run = %d, err %q", j.CheckRun, j.CheckErr)
	}
}

func TestNoAppNoCheckRuns(t *testing.T) {
	f := newFixture(t)
	_, api := testApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	waitFor(t, q, f.enqueue(q, f.commit("a", map[string]string{"code": "0"}), "a").ID, Passed)
	if len(api.requests) != 0 {
		t.Errorf("requests without an App: %v", api.requests)
	}
}

package devci

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOverflowWorkflow(t *testing.T) {
	guarded := `name: Tests
on:
  pull_request:
    branches: [main]
  workflow_dispatch:
jobs:
  test:
    if: vars.CI_MODE != 'local' || github.event.pull_request.head.repo.fork || github.event_name == 'workflow_dispatch'
    runs-on: ubuntu-latest
    steps:
      - run: make ci-test
`
	for name, c := range map[string]struct {
		body string
		want bool
	}{
		"opted in":         {guarded, true},
		"no dispatch":      {strings.Replace(guarded, "  workflow_dispatch:\n", "", 1), false},
		"guard lacks it":   {strings.Replace(guarded, " || github.event_name == 'workflow_dispatch'", "", 1), false},
		"release workflow": {strings.Replace(guarded, "  pull_request:", "  release:", 1), false},
		"flow-style on":    {strings.Replace(guarded, "on:\n  pull_request:\n    branches: [main]\n  workflow_dispatch:\n", "on: [push, workflow_dispatch]\n", 1), true},
	} {
		if got := overflowWorkflow("test.yml", c.body); got != c.want {
			t.Errorf("%s: overflowWorkflow = %v, want %v", name, got, c.want)
		}
	}
}

const optedIn = `on:
  pull_request:
  workflow_dispatch:
jobs:
  test:
    if: vars.CI_MODE != 'local' || github.event.pull_request.head.repo.fork || github.event_name == 'workflow_dispatch'
    steps:
      - run: make ci-test
`

// overflowFixture runs one worker, busy for 3s on branch a, and queues a run on branch b whose
// commit has the workflow body. GitHub's branch b is at that commit.
func overflowFixture(t *testing.T, workflow string, edit func(*fakeGH, string)) (*fixture, *Queue, *Job) {
	t.Helper()
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	busy := f.commit("a", map[string]string{"code": "0", "sleep": "3"})
	files := map[string]string{"code": "0"}
	if workflow != "" {
		files[".github/workflows/test.yml"] = workflow
	}
	sha := f.commit("b", files)
	f.gh.mu.Lock()
	f.gh.heads["b"] = sha
	f.gh.runs = map[string][]WorkflowRun{}
	f.gh.private = map[string]bool{}
	if edit != nil {
		edit(f.gh, sha)
	}
	f.gh.mu.Unlock()
	q := f.queue(ctx, Options{Workers: 1, OverflowAfter: 50 * time.Millisecond, OverflowEvery: 10 * time.Millisecond})
	// Cleanups run last first, so this cancel runs before f.queue's q.Wait.
	t.Cleanup(cancel)
	waitFor(t, q, f.enqueue(q, busy, "a").ID, Running)
	return f, q, f.enqueue(q, sha, "b")
}

func (f *fakeGH) finishRun(sha, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[sha] = []WorkflowRun{{ID: 9, File: "test.yml", State: state, Created: time.Now()}}
}

func TestOverflowSendsAQueuedRunToGitHub(t *testing.T) {
	f, q, j := overflowFixture(t, optedIn, nil)
	waitFor(t, q, j.ID, OnGitHub)
	if got := strings.Join(f.gh.dispatched, ","); got != "test.yml b" {
		t.Fatalf("dispatched = %q, want test.yml on b", got)
	}
	if !strings.Contains(f.gh.posted(), short(j.SHA)+" pending running on GitHub Actions") {
		t.Errorf("no pending status for the sent run:\n%s", f.gh.posted())
	}
	f.gh.finishRun(j.SHA, "in_progress")
	time.Sleep(50 * time.Millisecond)
	if got, _ := q.Job(j.ID); got.State != OnGitHub {
		t.Fatalf("GitHub's run is in progress, yet the job is %s", got.State)
	}
	f.gh.finishRun(j.SHA, "success")
	waitFor(t, q, j.ID, Passed)
	if !strings.Contains(f.gh.posted(), short(j.SHA)+" success passed on GitHub Actions") {
		t.Errorf("no success status:\n%s", f.gh.posted())
	}
	time.Sleep(3 * time.Second)
	if rec, _ := os.ReadFile(f.record); strings.Contains(string(rec), j.SHA) {
		t.Errorf("the sent run also ran locally:\n%s", rec)
	}
}

func TestOverflowReportsAFailedGitHubRun(t *testing.T) {
	f, q, j := overflowFixture(t, optedIn, nil)
	waitFor(t, q, j.ID, OnGitHub)
	f.gh.finishRun(j.SHA, "failure")
	if got := waitFor(t, q, j.ID, Failed); !strings.Contains(got.Err, "test.yml") {
		t.Errorf("Err = %q, want the failed workflow", got.Err)
	}
	if !strings.Contains(f.gh.posted(), short(j.SHA)+" failure failed on GitHub Actions: test.yml") {
		t.Errorf("no failure status:\n%s", f.gh.posted())
	}
}

func TestOverflowKeepsSomeRunsLocal(t *testing.T) {
	for name, c := range map[string]struct {
		workflow string
		edit     func(*fakeGH, string)
		why      string
	}{
		"private repo":    {optedIn, func(g *fakeGH, _ string) { g.private["panyam/fake"] = true }, "private repo"},
		"no opted-in job": {strings.Replace(optedIn, " || github.event_name == 'workflow_dispatch'", "", 1), nil, "no workflow opts in"},
		"branch moved":    {optedIn, func(g *fakeGH, _ string) { g.heads["b"] = "f00" }, "the branch moved"},
	} {
		t.Run(name, func(t *testing.T) {
			f, q, j := overflowFixture(t, c.workflow, c.edit)
			got := waitFor(t, q, j.ID, Passed)
			if !strings.Contains(got.StayLocal, c.why) || len(f.gh.dispatched) != 0 {
				t.Errorf("StayLocal = %q, dispatched = %v; want %q and nothing sent", got.StayLocal, f.gh.dispatched, c.why)
			}
		})
	}
}

func TestOverflowCancelsASupersededRun(t *testing.T) {
	f, q, j := overflowFixture(t, optedIn, nil)
	waitFor(t, q, j.ID, OnGitHub)
	f.gh.finishRun(j.SHA, "in_progress")
	f.enqueue(q, f.commit("b", map[string]string{"code": "0"}), "b")
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.gh.mu.Lock()
		cancelled := append([]int64{}, f.gh.cancelled...)
		f.gh.mu.Unlock()
		if len(cancelled) == 1 && cancelled[0] == 9 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cancelled = %v, want GitHub run 9", cancelled)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got, _ := q.Job(j.ID); got.State != Superseded {
		t.Errorf("the old run is %s, want superseded", got.State)
	}
}

func TestDevloopsTestWorkflowOptsIn(t *testing.T) {
	body, err := os.ReadFile("../.github/workflows/test.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !overflowWorkflow("test.yml", string(body)) {
		t.Error("devloop's test.yml should let devci send runs to GitHub")
	}
}

func TestRunPageShowsGitHubRuns(t *testing.T) {
	var b strings.Builder
	v := &runView{Job: Job{ID: 4, State: OnGitHub, GitHub: []string{"test.yml"},
		GitHubRuns: []WorkflowRun{{File: "test.yml", State: "in_progress", URL: "https://github.com/panyam/fake/actions/runs/9"}}}}
	if err := runPage.Execute(&b, v); err != nil {
		t.Fatal(err)
	}
	want := `Sent to GitHub Actions: <a href="https://github.com/panyam/fake/actions/runs/9">test.yml</a> in_progress`
	if !strings.Contains(b.String(), want) {
		t.Errorf("run page lacks %q", want)
	}
	b.Reset()
	v = &runView{Job: Job{ID: 5, State: Queued, StayLocal: "private repo; GitHub bills its Actions minutes"}}
	if err := runPage.Execute(&b, v); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "Not sent to GitHub: private repo") {
		t.Error("run page lacks why the run stayed local")
	}
}

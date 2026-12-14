package devci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestQueuedPRsKeepsTheLabelledOnesInNumberOrder(t *testing.T) {
	dir := t.TempDir()
	pulls := `[
 {"number": 12, "title": "late", "html_url": "u12", "labels": [{"name": "queue"}], "head": {"sha": "c12", "ref": "b12"}},
 {"number": 10, "title": "unlabelled", "html_url": "u10", "labels": [{"name": "bug"}], "head": {"sha": "c10", "ref": "b10"}},
 {"number": 11, "title": "early", "html_url": "u11", "labels": [{"name": "bug"}, {"name": "queue"}], "head": {"sha": "c11", "ref": "b11"}}
]`
	os.WriteFile(filepath.Join(dir, "pulls.json"), []byte(pulls), 0o644)
	script := "#!/bin/sh\necho \"$*\" >> " + filepath.Join(dir, "calls") + "\ncat " + filepath.Join(dir, "pulls.json") + "\n"
	os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")

	got, err := GH{}.QueuedPRs("panyam/fake", "queue")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 11 || got[1].Number != 12 || got[0].Head != "c11" || got[0].Branch != "b11" || got[0].State != "open" {
		t.Errorf("QueuedPRs = %+v, want #11 then #12", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "calls")); len(b) == 0 || !strings.Contains(string(b), "repos/panyam/fake/pulls?state=open") {
		t.Errorf("calls: %s", b)
	}
}

// prRepo makes a bare origin with a main commit and one refs/pull/<n>/head per entry of prs,
// each changing one file from main, and returns origin, main's commit and the PRs.
func prRepo(t *testing.T, prs map[int][2]string) (string, string, []PRInfo) {
	t.Helper()
	base := t.TempDir()
	origin := filepath.Join(base, "origin.git")
	run(t, base, "git", "init", "-q", "--bare", "-b", "main", origin)
	work := filepath.Join(base, "work")
	run(t, base, "git", "clone", "-q", origin, work)
	run(t, work, "git", "config", "user.email", "t@example.com")
	run(t, work, "git", "config", "user.name", "t")
	os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o644)
	run(t, work, "git", "add", "-A")
	run(t, work, "git", "commit", "-q", "-m", "main")
	run(t, work, "git", "push", "-q", "origin", "main")
	main := run(t, work, "git", "rev-parse", "HEAD")
	var out []PRInfo
	for n := 1; n <= len(prs); n++ {
		file, body := prs[n][0], prs[n][1]
		run(t, work, "git", "checkout", "-q", "--detach", main)
		os.WriteFile(filepath.Join(work, file), []byte(body), 0o644)
		run(t, work, "git", "add", "-A")
		run(t, work, "git", "commit", "-q", "-m", fmt.Sprintf("pr %d", n))
		head := run(t, work, "git", "rev-parse", "HEAD")
		run(t, work, "git", "push", "-q", "origin", fmt.Sprintf("HEAD:refs/pull/%d/head", n))
		out = append(out, PRInfo{Number: n, Title: fmt.Sprintf("change %d", n), Head: head, Branch: fmt.Sprintf("b%d", n)})
	}
	return origin, main, out
}

func TestBuildBatchMergesInOrderAndDropsAConflict(t *testing.T) {
	// No global identity, as on CI.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	origin, main, prs := prRepo(t, map[int][2]string{1: {"a.txt", "one\n"}, 2: {"b.txt", "two\n"}, 3: {"a.txt", "three\n"}})
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, filepath.Dir(clone), "git", "clone", "-q", origin, clone)
	wt := filepath.Join(t.TempDir(), "batch")

	b, err := buildBatch(clone, wt, main, prs)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.PRs) != 2 || b.PRs[0].Number != 1 || b.PRs[1].Number != 2 || len(b.Dropped) != 1 || b.Dropped[0].Number != 3 {
		t.Fatalf("merged %+v, dropped %+v; want #1 and #2 merged, #3 dropped", b.PRs, b.Dropped)
	}
	if got := run(t, clone, "git", "rev-parse", b.SHA+"^1^1"); got != main {
		t.Errorf("the batch's first parents should lead back to main %s, got %s", short(main), short(got))
	}
	if got := run(t, clone, "git", "log", "--format=%s", "--first-parent", main+".."+b.SHA); got != "Merge pull request #2 from b2\nMerge pull request #1 from b1" {
		t.Errorf("merge subjects:\n%s", got)
	}
	if a, bb := run(t, clone, "git", "show", b.SHA+":a.txt"), run(t, clone, "git", "show", b.SHA+":b.txt"); a != "one" || bb != "two" {
		t.Errorf("a.txt %q, b.txt %q", a, bb)
	}
	if got := run(t, clone, "git", "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the batch's worktree is still registered:\n%s", got)
	}
}

func TestBuildBatchWithEveryPRDroppedIsTheBase(t *testing.T) {
	origin, main, prs := prRepo(t, map[int][2]string{1: {"a.txt", "one\n"}, 2: {"a.txt", "two\n"}})
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, filepath.Dir(clone), "git", "clone", "-q", origin, clone)

	b, err := buildBatch(clone, filepath.Join(t.TempDir(), "batch"), main, prs[1:])
	if err != nil || b.SHA == main || len(b.PRs) != 1 {
		t.Fatalf("one clean PR: %+v %v", b, err)
	}
	// #1 and #2 both change a.txt, so on top of #2 alone nothing else fits: the base itself.
	b, err = buildBatch(clone, filepath.Join(t.TempDir(), "batch"), b.SHA, prs[:1])
	if err != nil || len(b.PRs) != 0 || len(b.Dropped) != 1 || b.SHA != b.Base {
		t.Errorf("every PR dropped: %+v %v", b, err)
	}
}

// ghAnswering puts a gh on PATH that prints answer, or prints it to stderr and fails when fail
// is set, and logs its arguments. It returns the log.
func ghAnswering(t *testing.T, answer string, fail bool) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n"
	if fail {
		script += "echo '" + answer + "'\necho 'gh: Not Found (HTTP 404)' >&2\nexit 1\n"
	} else {
		script += "echo '" + answer + "'\n"
	}
	os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")
	return log
}

func TestRequiredChecks(t *testing.T) {
	ghAnswering(t, `{"contexts": ["ci/local", "scan"], "checks": [{"context": "scan"}, {"context": "browser-test (1/5)"}]}`, false)
	got, err := GH{}.RequiredChecks("panyam/fake", "main")
	if err != nil || strings.Join(got, ",") != "ci/local,scan,browser-test (1/5)" {
		t.Errorf("RequiredChecks = %q, %v", got, err)
	}

	ghAnswering(t, `{"message": "Branch not protected"}`, true)
	if got, err := (GH{}).RequiredChecks("panyam/fake", "main"); err != nil || got != nil {
		t.Errorf("an unprotected branch: %q, %v", got, err)
	}
}

func TestRemoveLabelIgnoresAMissingLabel(t *testing.T) {
	log := ghAnswering(t, `{"message": "Label does not exist"}`, true)
	if err := (GH{}).RemoveLabel("panyam/fake", 12, "queue"); err != nil {
		t.Errorf("RemoveLabel on a PR without the label: %v", err)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "-X DELETE repos/panyam/fake/issues/12/labels/queue") {
		t.Errorf("calls: %s", b)
	}
}

// queueOn makes a fixture whose repo has the merge queue on in mode, with devci's clone made and
// main pinned to the recording scripts/local-ci.
func queueOn(t *testing.T, mode string) (*fixture, *Queue) {
	t.Helper()
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	q := f.queue(ctx, Options{})
	// After f.queue, so it runs before the fixture's q.Wait (#118).
	t.Cleanup(cancel)
	known(t, f, q)
	pushMain(t, f, map[string]string{"code": "0", "scripts/local-ci": pinned})
	f.gh.mu.Lock()
	f.gh.modes["panyam/fake"] = mode
	f.gh.vars = map[string]string{"panyam/fake CI_QUEUE": "on"}
	f.gh.mu.Unlock()
	return f, q
}

// openPR commits files on a branch off origin's main, pushes it as refs/pull/<n>/head, and
// queues it.
func openPR(t *testing.T, f *fixture, n int, files map[string]string) PRInfo {
	t.Helper()
	run(t, f.clone, "git", "fetch", "-q", "origin", "main")
	run(t, f.clone, "git", "checkout", "-q", "-B", fmt.Sprintf("pr%d", n), "origin/main")
	head := f.commit(fmt.Sprintf("pr%d", n), files)
	run(t, f.clone, "git", "push", "-q", "-f", "origin", fmt.Sprintf("HEAD:refs/pull/%d/head", n))
	pr := PRInfo{Number: n, Title: fmt.Sprintf("change %d", n), State: "open", Head: head, Branch: fmt.Sprintf("pr%d", n)}
	f.gh.mu.Lock()
	defer f.gh.mu.Unlock()
	for i, p := range f.gh.queued {
		if p.Number == n {
			f.gh.queued[i] = pr
			return pr
		}
	}
	f.gh.queued = append(f.gh.queued, pr)
	sort.Slice(f.gh.queued, func(i, j int) bool { return f.gh.queued[i].Number < f.gh.queued[j].Number })
	return pr
}

func originMain(t *testing.T, f *fixture) string {
	t.Helper()
	return strings.Fields(run(t, f.clone, "git", "ls-remote", "origin", "refs/heads/main"))[0]
}

// closeMerged drops the queued PRs whose head is on origin's main, as GitHub marks them merged.
func closeMerged(t *testing.T, f *fixture) {
	t.Helper()
	run(t, f.clone, "git", "fetch", "-q", "origin", "main")
	f.gh.mu.Lock()
	defer f.gh.mu.Unlock()
	var open []PRInfo
	for _, pr := range f.gh.queued {
		if exec.Command("git", "-C", f.clone, "merge-base", "--is-ancestor", pr.Head, "origin/main").Run() != nil {
			open = append(open, pr)
		}
	}
	f.gh.queued = open
}

func batchJobs(q *Queue) []Job {
	var out []Job
	for _, j := range q.Jobs() {
		if j.Kind == KindBatch {
			out = append(out, j)
		}
	}
	return out
}

// drain scans until the queue is empty and no batch is in flight, waiting for each batch run.
func drain(t *testing.T, f *fixture, q *Queue) {
	t.Helper()
	for range 20 {
		q.Scan()
		rq := q.repoQueue("panyam/fake")
		rq.mu.Lock()
		id, inFlight := rq.Job, rq.Batch != nil
		rq.mu.Unlock()
		if id != 0 {
			waitFor(t, q, id, Passed, Failed, Errored)
		}
		closeMerged(t, f)
		f.gh.mu.Lock()
		empty := len(f.gh.queued) == 0
		f.gh.mu.Unlock()
		if empty && !inFlight {
			return
		}
	}
	t.Fatal("the queue didn't drain in 20 scans")
}

func TestQueueLandsABatchAfterOneRun(t *testing.T) {
	f, q := queueOn(t, "local")
	prs := []PRInfo{openPR(t, f, 1, map[string]string{"one": "1"}), openPR(t, f, 2, map[string]string{"two": "2"}), openPR(t, f, 3, map[string]string{"three": "3"})}
	drain(t, f, q)
	q.Scan()

	jobs := batchJobs(q)
	if len(jobs) != 1 || jobs[0].State != Passed || !strings.HasPrefix(jobs[0].Branch, batchPrefix) {
		t.Fatalf("batch runs = %+v, want one that passed", jobs)
	}
	if got := originMain(t, f); got != jobs[0].SHA {
		t.Errorf("main is %s, want the tested batch %s", short(got), short(jobs[0].SHA))
	}
	if out := run(t, f.clone, "git", "ls-remote", "origin", batchPrefix+"*"); out != "" {
		t.Errorf("the batch branch is still on origin: %s", out)
	}
	for _, pr := range prs {
		if c := f.gh.comments[pr.Number]; !strings.Contains(c, "Merged by the merge queue") || !strings.Contains(c, "#1, #2, #3") {
			t.Errorf("#%d's comment: %q", pr.Number, c)
		}
	}
	for _, j := range mainJobs(q) {
		if j.SHA == jobs[0].SHA {
			t.Errorf("the watcher ran main again on the batch's commit: run #%d", j.ID)
		}
	}
}

func TestQueueSplitsAFailedBatchDownToTheBadPR(t *testing.T) {
	f, q := queueOn(t, "local")
	openPR(t, f, 1, map[string]string{"one": "1"})
	openPR(t, f, 2, map[string]string{"two": "2"})
	bad := openPR(t, f, 3, map[string]string{"code": "1"})
	good := openPR(t, f, 4, map[string]string{"four": "4"})

	drain(t, f, q)

	var tested []string
	for _, j := range batchJobs(q) {
		tested = append([]string{j.State}, tested...)
	}
	// [1 2 3 4] fails, [1 2] passes, [3 4] fails, [3] fails, [4] passes.
	if strings.Join(tested, " ") != "failed passed failed failed passed" {
		t.Errorf("batch runs, oldest first: %v", tested)
	}
	if len(f.gh.unlabelled) != 1 || f.gh.unlabelled[0] != bad.Number {
		t.Errorf("unlabelled %v, want only #3", f.gh.unlabelled)
	}
	if c := f.gh.comments[bad.Number]; !strings.Contains(c, "CI failed on "+batchPrefix) || !strings.Contains(c, "/runs/") {
		t.Errorf("#3's comment: %q", c)
	}
	main := originMain(t, f)
	if exec.Command("git", "-C", f.clone, "merge-base", "--is-ancestor", good.Head, main).Run() != nil {
		t.Error("#4 didn't land")
	}
	if exec.Command("git", "-C", f.clone, "merge-base", "--is-ancestor", bad.Head, main).Run() == nil {
		t.Error("#3 landed")
	}
}

func TestQueueTriesAgainWhenMainMovesOrAPRChanges(t *testing.T) {
	f, q := queueOn(t, "local")
	openPR(t, f, 1, map[string]string{"one": "1"})

	q.Scan()
	first := q.repoQueue("panyam/fake").Job
	waitFor(t, q, first, Passed)
	moved := pushMain(t, f, map[string]string{"other": "x"})
	q.Scan()
	if got := originMain(t, f); got != moved {
		t.Fatalf("the batch landed over a moved main: main is %s", short(got))
	}
	if last := q.repoQueue("panyam/fake").Last; !strings.Contains(last, "main moved") {
		t.Errorf("Last = %q", last)
	}

	q.Scan()
	second := q.repoQueue("panyam/fake").Job
	if second == 0 || second == first {
		t.Fatalf("no new batch after main moved (job %d)", second)
	}
	waitFor(t, q, second, Passed)
	pushed := openPR(t, f, 1, map[string]string{"one": "1b"})
	q.Scan()
	if last := q.repoQueue("panyam/fake").Last; !strings.Contains(last, "#1 changed") {
		t.Errorf("Last = %q", last)
	}

	drain(t, f, q)
	if run(t, f.clone, "git", "show", originMain(t, f)+":one") != "1b" {
		t.Errorf("main doesn't have #1's new head %s", short(pushed.Head))
	}
}

func TestQueueInGitHubModeWaitsForTheRequiredChecks(t *testing.T) {
	f, q := queueOn(t, "github")
	openPR(t, f, 1, map[string]string{"one": "1"})
	f.gh.required = []string{"ci"}

	q.Scan()
	rq := q.repoQueue("panyam/fake")
	if rq.Batch == nil || rq.Job != 0 || len(batchJobs(q)) != 0 {
		t.Fatalf("github mode should push a batch and run nothing here: %+v", rq)
	}
	sha := rq.Batch.SHA
	if out := run(t, f.clone, "git", "ls-remote", "origin", rq.Branch); !strings.HasPrefix(out, sha) {
		t.Fatalf("%s on origin: %q", rq.Branch, out)
	}

	f.gh.checks = map[string][]Check{sha: {{Name: "ci", State: "in_progress"}, {Name: "windows", State: "failure"}}}
	q.Scan()
	if originMain(t, f) == sha {
		t.Fatal("landed while ci was still running")
	}
	f.gh.checks[sha] = []Check{{Name: "ci", State: "success"}, {Name: "windows", State: "failure"}}
	q.Scan()
	if got := originMain(t, f); got != sha {
		t.Errorf("main is %s; a passing required check should land %s despite windows", short(got), short(sha))
	}
}

func TestQueueGivesUpWhenNoCheckRuns(t *testing.T) {
	f, q := queueOn(t, "github")
	pr := openPR(t, f, 1, map[string]string{"one": "1"})
	q.Scan()
	rq := q.repoQueue("panyam/fake")
	rq.Started = rq.Started.Add(-2 * noChecksAfter)
	f.gh.checks = map[string][]Check{rq.Batch.SHA: nil}

	q.Scan()
	if rq.Batch != nil || len(f.gh.unlabelled) != 1 || !strings.Contains(f.gh.comments[pr.Number], "no check ran") {
		t.Errorf("batch %+v, unlabelled %v, comment %q", rq.Batch, f.gh.unlabelled, f.gh.comments[pr.Number])
	}
}

func TestBatchVerdict(t *testing.T) {
	c := func(pairs ...string) []Check {
		var out []Check
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, Check{Name: pairs[i], State: pairs[i+1]})
		}
		return out
	}
	for _, tc := range []struct {
		name         string
		checks       []Check
		required     []string
		done, passed bool
	}{
		{"no checks yet", nil, nil, false, false},
		{"all pass", c("a", "success", "b", "skipped"), nil, true, true},
		{"one running", c("a", "success", "b", "queued"), nil, false, false},
		{"one fails", c("a", "success", "b", "failure"), nil, true, false},
		{"required passes, other fails", c("a", "success", "b", "failure"), []string{"a"}, true, true},
		{"required missing", c("b", "success"), []string{"a"}, false, false},
		{"required cancelled", c("a", "cancelled"), []string{"a"}, true, false},
	} {
		if done, passed := batchVerdict(tc.checks, tc.required); done != tc.done || passed != tc.passed {
			t.Errorf("%s: done %v passed %v, want %v %v", tc.name, done, passed, tc.done, tc.passed)
		}
	}
}

func TestDashboardShowsTheQueue(t *testing.T) {
	f, q := queueOn(t, "github")
	openPR(t, f, 1, map[string]string{"one": "1"})
	openPR(t, f, 2, map[string]string{"two": "2"})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	q.Scan()
	branch := q.repoQueue("panyam/fake").Branch

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if page := string(b); !strings.Contains(page, `<div id="queues">`) || !strings.Contains(page, "testing <code>"+branch+"</code> with #1, #2") {
		t.Errorf("/ lacks the queue; got:\n%s", page)
	}

	resp, err = http.Get(srv.URL + "/queues")
	if err != nil {
		t.Fatal(err)
	}
	var queues []QueueView
	json.NewDecoder(resp.Body).Decode(&queues)
	resp.Body.Close()
	if len(queues) != 1 || queues[0].Branch != branch || queues[0].PRs != "#1, #2" {
		t.Errorf("/queues = %+v", queues)
	}
}

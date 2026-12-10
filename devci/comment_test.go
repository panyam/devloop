package devci

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPipelineComment(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PINNED_LOG", t.TempDir()+"/pinned.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{URL: "http://localci:7317"})
	known(t, f, q)
	f.gh.modes["panyam/fake"] = "local"

	head, merge, _ := prBranch(t, f, q, 21, "0", true)
	open4, _, _ := prBranch(t, f, q, 22, "0", false)
	f.gh.mu.Lock()
	f.gh.prs = []PRInfo{
		{Number: 22, State: "open", Head: open4, URL: "u22"},
		{Number: 21, State: "merged", Head: head, Merge: merge, URL: "u21", MergedAt: time.Now().Add(time.Second)},
	}
	f.gh.heads["main"] = merge
	f.gh.mu.Unlock()

	q.Scan()
	body := f.gh.comments[21]
	for _, want := range []string{pipelineMarker, "✓ light CI: [run #", "](https://github.com/panyam/fake/blob/ci-reports/" + head + ".md)", "✓ merge: [merged as " + short(merge) + "](u21)", "○ version: not tagged yet"} {
		if !strings.Contains(body, want) {
			t.Errorf("comment lacks %q:\n%s", want, body)
		}
	}
	if _, ok := f.gh.comments[22]; ok {
		t.Error("an open PR got a pipeline comment")
	}
	if f.gh.created != 1 || f.gh.edited != 0 {
		t.Fatalf("created %d, edited %d after one scan", f.gh.created, f.gh.edited)
	}

	q.Scan()
	if f.gh.created != 1 || f.gh.edited != 0 {
		t.Errorf("a scan with nothing new wrote the comment again: created %d, edited %d", f.gh.created, f.gh.edited)
	}

	tagMain(t, f, "v2.0.0")
	f.gh.mu.Lock()
	f.gh.releases = []ReleaseInfo{{Tag: "v2.0.0", URL: "r200"}}
	f.gh.mu.Unlock()
	q.pipes.mu.Lock()
	q.pipes.repos = nil // the minute's cache would hide the release until it expires
	q.pipes.mu.Unlock()
	q.Scan()
	if f.gh.created != 1 || f.gh.edited != 1 {
		t.Errorf("after the release: created %d, edited %d; want the one comment edited", f.gh.created, f.gh.edited)
	}

	if strings.Contains(f.gh.comments[21], "localci:7317") {
		t.Error("the comment links the dashboard, which only answers on this machine")
	}

	// A PR merged before the daemon first followed PRs gets no comment.
	f.gh.mu.Lock()
	f.gh.prs = append(f.gh.prs, PRInfo{Number: 19, State: "merged", Head: head, Merge: merge, URL: "u19", MergedAt: time.Now().Add(-time.Hour)})
	f.gh.mu.Unlock()
	q.pipes.mu.Lock()
	q.pipes.repos = nil
	q.pipes.mu.Unlock()
	q.Scan()
	if _, ok := f.gh.comments[19]; ok {
		t.Error("a PR merged before the cutoff got a comment")
	}

	// A PR already through its release's heavy checks when first seen gets no new comment.
	oldHead, oldMerge, _ := prBranch(t, f, q, 20, "0", true)
	tagMain(t, f, "v2.0.1")
	f.gh.mu.Lock()
	f.gh.prs = append(f.gh.prs, PRInfo{Number: 20, State: "merged", Head: oldHead, Merge: oldMerge, URL: "u20", MergedAt: time.Now().Add(time.Second)})
	f.gh.releases = []ReleaseInfo{{Tag: "v2.0.1", URL: "r201"}, {Tag: "v2.0.0", URL: "r200"}}
	f.gh.mu.Unlock()
	q.pipes.mu.Lock()
	q.pipes.repos = nil
	q.pipes.mu.Unlock()
	q.Scan()
	if _, ok := f.gh.comments[20]; ok {
		t.Error("a PR already through its heavy checks got a new comment")
	}
	if body := f.gh.comments[21]; !strings.Contains(body, "✓ release: [released v2.0.0](r200)") || !strings.Contains(body, "✓ heavy: 1 passed") {
		t.Errorf("edited comment:\n%s", body)
	}
}

func TestCommentsSinceSurvivesARestart(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := f.queue(ctx, Options{}).commentsSince()
	again, err := New(Options{Root: f.root}, f.gh)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.commentsSince(); !got.Equal(first) {
		t.Errorf("after a restart the cutoff moved from %v to %v", first, got)
	}
}

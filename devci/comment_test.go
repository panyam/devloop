package serve

import (
	"context"
	"strings"
	"testing"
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
		{Number: 21, State: "merged", Head: head, Merge: merge, URL: "u21"},
	}
	f.gh.heads["main"] = merge
	f.gh.mu.Unlock()

	q.Scan()
	body := f.gh.comments[21]
	for _, want := range []string{pipelineMarker, "✓ light CI: [run #", "](http://localci:7317/runs/", "✓ merge: [merged as " + short(merge) + "](u21)", "○ version: not tagged yet"} {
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

	// A PR already through its release's heavy checks when first seen gets no new comment.
	oldHead, oldMerge, _ := prBranch(t, f, q, 20, "0", true)
	tagMain(t, f, "v2.0.1")
	f.gh.mu.Lock()
	f.gh.prs = append(f.gh.prs, PRInfo{Number: 20, State: "merged", Head: oldHead, Merge: oldMerge, URL: "u20"})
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

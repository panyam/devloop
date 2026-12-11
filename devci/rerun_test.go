package devci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRerun(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := f.commit("feature", map[string]string{"code": "1"})
	first := waitFor(t, q, f.enqueue(q, sha, "feature").ID, Failed)

	again, err := q.Rerun(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID == first.ID || again.SHA != sha || again.Branch != "feature" || again.Kind != first.Kind || again.Runner != first.Runner {
		t.Errorf("rerun = %+v, want a new run of the same request as %+v", again, first)
	}
	waitFor(t, q, again.ID, Failed)

	newer := waitFor(t, q, f.enqueue(q, f.commit("feature", map[string]string{"code": "0"}), "feature").ID, Passed)
	if _, err := q.Rerun(first.ID); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("newer commit, in run #%d", newer.ID)) {
		t.Errorf("re-running an older commit on the branch: %v", err)
	}

	mainOld := waitFor(t, q, f.enqueue(q, f.commit("main", map[string]string{"code": "0"}), "main").ID, Passed)
	waitFor(t, q, f.enqueue(q, f.commit("main", map[string]string{"code": "0"}), "main").ID, Passed)
	if _, err := q.Rerun(mainOld.ID); err != nil {
		t.Errorf("re-running an older commit on the default branch: %v", err)
	}

	slow := f.enqueue(q, f.commit("slow", map[string]string{"code": "0", "sleep": "30"}), "slow")
	waitFor(t, q, slow.ID, Running)
	if _, err := q.Rerun(slow.ID); err == nil {
		t.Error("a running run got re-run")
	}

	// The newest run came from a worktree that's gone; the rerun uses devci's clone.
	wt := t.TempDir() + "/wt"
	wsha := f.commit("other", map[string]string{"code": "0"})
	run(t, f.clone, "git", "worktree", "add", "-q", "--detach", wt, wsha)
	gone, err := q.Enqueue(Request{Dir: wt, Repo: "panyam/fake", SHA: wsha, Branch: "other", Runner: f.runner})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, q, gone.ID, Passed)
	run(t, f.clone, "git", "worktree", "remove", "--force", wt)
	moved, err := q.Rerun(gone.ID)
	if own := ownClone(t, q, "panyam/fake"); err != nil || moved.Dir != own {
		t.Fatalf("rerun of a gone worktree = %+v, %v; want it run in %s", moved, err, own)
	}
	waitFor(t, q, moved.ID, Passed)
}

func TestRerunEndpoint(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	j := waitFor(t, q, f.enqueue(q, f.commit("a", map[string]string{"code": "1"}), "a").ID, Failed)

	resp, err := http.Post(fmt.Sprintf("%s/runs/%d/rerun", srv.URL, j.ID), "text/plain", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain = %d, want 415", resp.StatusCode)
	}
	resp, err = http.Post(fmt.Sprintf("%s/runs/%d/rerun", srv.URL, j.ID), "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ID int `json:"id"`
	}
	json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if body.ID <= j.ID {
		t.Fatalf("rerun answered id %d", body.ID)
	}
	waitFor(t, q, body.ID, Failed)

	page, _ := http.Get(fmt.Sprintf("%s/runs/%d", srv.URL, j.ID))
	b, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if !strings.Contains(string(b), `<button id="rerun">Re-run</button>`) {
		t.Errorf("a finished run's page has no Re-run button")
	}
}

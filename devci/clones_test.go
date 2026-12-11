package devci

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoOf(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/panyam/devloop.git": "panyam/devloop",
		"https://github.com/panyam/devloop":     "panyam/devloop",
		"git@github.com:panyam/devloop.git":     "panyam/devloop",
		"ssh://git@github.com/panyam/devloop":   "panyam/devloop",
	} {
		if got := RepoOf(url); got != want {
			t.Errorf("RepoOf(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestFirstRunOnboards(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	known(t, f, q)

	own := ownClone(t, q, "panyam/fake")
	if own != filepath.Join(f.root, "repos", "panyam_fake") {
		t.Errorf("clone at %s", own)
	}
	// --dissociate leaves no alternates pointing at the folder that pushed.
	if _, err := os.Stat(filepath.Join(own, ".git", "objects", "info", "alternates")); err == nil {
		t.Error("devci's clone still borrows objects from the pushing folder")
	}
	if c, _ := q.cloneOf("panyam/fake"); c.URL != run(t, f.clone, "git", "remote", "get-url", "origin") {
		t.Errorf("origin = %s", c.URL)
	}

	// A new queue on the same root reads the onboarded repos back.
	q2, err := New(Options{Root: f.root}, f.gh)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := q2.cloneOf("panyam/fake"); !ok || c.Dir != own {
		t.Errorf("after a restart: %+v, %v", c, ok)
	}
}

func TestOnboardEndpoints(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()

	body, _ := json.Marshal(map[string]string{"repo": "panyam/fake", "dir": f.clone})
	resp, err := http.Post(srv.URL+"/repos", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("POST /repos = %d", resp.StatusCode)
	}
	q.Scan()
	if r := status(t, q, "panyam/fake"); r.LastRun != 0 || r.Dir == "" || r.Branch != "main" {
		t.Errorf("an onboarded repo with no runs: %+v", r)
	}

	slow := f.enqueue(q, f.commit("slow", map[string]string{"code": "0", "sleep": "30"}), "slow")
	waitFor(t, q, slow.ID, Running)
	del := func() int {
		req, _ := http.NewRequest("DELETE", srv.URL+"/repos/panyam/fake", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := del(); code != http.StatusBadRequest {
		t.Errorf("DELETE with a run in flight = %d", code)
	}
	cancel()
	q.Wait()
	q.mu.Lock()
	for _, j := range q.jobs {
		j.State = Failed
	}
	q.mu.Unlock()
	dir := ownClone(t, q, "panyam/fake")
	if code := del(); code != http.StatusNoContent {
		t.Fatalf("DELETE = %d", code)
	}
	if _, ok := q.cloneOf("panyam/fake"); ok {
		t.Error("still onboarded")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the clone is still there")
	}
}

// A daemon from before #114 has runs whose folders are the user's clones. At start it onboards
// each repo in local mode from them.
func TestAdoptOnboardsLocalRepos(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{})
	sha := run(t, f.clone, "git", "rev-parse", "HEAD")
	q.skip(Request{Dir: f.clone, Repo: "panyam/fake", SHA: sha, Branch: "main", Kind: KindMain}, "old run")
	q.skip(Request{Dir: f.clone, Repo: "panyam/other", SHA: sha, Branch: "main", Kind: KindMain}, "old run")
	f.gh.modes["panyam/fake"] = "local"

	q.adopt()
	if c, ok := q.cloneOf("panyam/fake"); !ok || defaultBranch(c.Dir) != "main" {
		t.Errorf("panyam/fake: %+v, %v", c, ok)
	}
	if _, ok := q.cloneOf("panyam/other"); ok {
		t.Error("a repo in github mode got onboarded")
	}
	if w := q.Scan(); len(w) != 1 || !strings.HasPrefix(w[0].Dir, f.root) {
		t.Errorf("Scan = %+v", w)
	}
}

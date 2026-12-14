package tree

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panyam/devloop/dagbump"
	"github.com/panyam/devloop/dagbump/graphview"
	"github.com/panyam/devloop/devci"
)

type fakeRuns struct {
	jobs    []devci.Job
	watched []devci.Watched
	pipes   map[string]*devci.RepoPipeline
}

func (f fakeRuns) Pipeline(repo string) *devci.RepoPipeline { return f.pipes[repo] }

func (f fakeRuns) Jobs() []devci.Job                      { return f.jobs }
func (f fakeRuns) LastScan() ([]devci.Watched, time.Time) { return f.watched, time.Time{} }
func job(id int, repo, branch, kind, state string, prs ...devci.PR) devci.Job {
	return devci.Job{Request: devci.Request{Repo: repo, Branch: branch, Kind: kind, SHA: strings.Repeat("a", 40)}, ID: id, State: state, PRs: prs}
}

func TestCI(t *testing.T) {
	open5 := devci.PR{Number: 5, State: "open", URL: "https://github.com/panyam/a/pull/5"}
	merged5 := open5
	merged5.State = "merged"
	open6 := devci.PR{Number: 6, State: "open", URL: "https://github.com/panyam/a/pull/6"}
	jobs := []devci.Job{
		job(1, "panyam/a", "main", devci.KindMain, devci.Passed),
		job(2, "panyam/a", "feature", "", devci.Failed, open5),
		job(3, "panyam/a", "main", devci.KindMain, devci.Failed, merged5),
		job(4, "panyam/a", "feature", devci.KindHeavy, devci.Passed),
		job(5, "panyam/a", "other", "", devci.Running, open6),
		job(6, "panyam/a", "main", devci.KindMain, devci.Skipped),
		job(7, "panyam/b", "main", "", devci.Passed),
	}
	ci := CI(jobs, []devci.Watched{{Repo: "panyam/a", Branch: "main"}})

	a := ci["panyam/a"]
	if !a.Watched || a.Branch != "main" {
		t.Errorf("a watched %v on %q", a.Watched, a.Branch)
	}
	// The skipped version commit (6) isn't the main run: the run before it is.
	if a.Main == nil || a.Main.ID != 3 || a.Main.State != devci.Failed {
		t.Errorf("a.Main = %+v, want run 3 failed", a.Main)
	}
	if a.Heavy == nil || a.Heavy.ID != 4 {
		t.Errorf("a.Heavy = %+v, want run 4", a.Heavy)
	}
	if len(a.InFlight) != 1 || a.InFlight[0].ID != 5 {
		t.Errorf("a.InFlight = %+v, want run 5", a.InFlight)
	}
	addPipeline(a, &devci.RepoPipeline{PRs: []devci.PRPipeline{
		{PR: devci.PRInfo{Number: 6, State: "open"}},
		{PR: devci.PRInfo{Number: 5, State: "merged"}},
		{PR: devci.PRInfo{Number: 4, State: "merged"}, Release: "v1.0.0"},
		{PR: devci.PRInfo{Number: 3, State: "closed"}},
	}})
	if len(a.OpenPRs) != 1 || a.OpenPRs[0].Number != 6 {
		t.Errorf("a.OpenPRs = %+v, want #6", a.OpenPRs)
	}
	// #4 shipped in v1.0.0, so only #5 waits for a release.
	if len(a.Unreleased) != 1 || a.Unreleased[0].Number != 5 {
		t.Errorf("a.Unreleased = %+v, want #5", a.Unreleased)
	}

	// b isn't watched and has no main run, so its default branch is unknown.
	b := ci["panyam/b"]
	if b.Watched || b.Branch != "" || b.Main != nil {
		t.Errorf("b = %+v, want unwatched with no main run", b)
	}
}

func TestRepoOf(t *testing.T) {
	for in, want := range map[string]string{
		"github.com/panyam/devloop": "panyam/devloop", "github.com/panyam/x.git": "panyam/x", "gitlab.com/a/b": "", "": "",
	} {
		if got := RepoOf(in); got != want {
			t.Errorf("RepoOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestServer(t *testing.T) {
	var mu sync.Mutex
	var builds []bool
	fail := false
	s := &Server{
		Runs: fakeRuns{jobs: []devci.Job{job(1, "panyam/a", "main", devci.KindMain, devci.Failed)}, watched: []devci.Watched{{Repo: "panyam/a", Branch: "main"}},
			pipes: map[string]*devci.RepoPipeline{"panyam/a": {PRs: []devci.PRPipeline{{PR: devci.PRInfo{Number: 9, State: "open"}}}}}},
		Manifest: "/m.yml",
		Build: func(fetch bool) (*dagbump.Graph, error) {
			mu.Lock()
			defer mu.Unlock()
			builds = append(builds, fetch)
			if fail {
				return nil, errors.New("no manifest")
			}
			return &dagbump.Graph{}, nil
		},
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	get := func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, _ := get("/tree"); code != http.StatusServiceUnavailable {
		t.Errorf("/tree before a build = %d, want 503", code)
	}
	if err := s.Refresh(false); err != nil {
		t.Fatal(err)
	}
	s.refreshPipelines()
	// An empty graph lays out nothing; give the page two units, one on panyam/a.
	s.set([]graphview.UnitView{{Name: "a", Remote: "github.com/panyam/a"}, {Name: "x", Remote: "github.com/someone/x"}},
		&graphview.Layout{Nodes: []*graphview.Node{{Name: "a"}, {Name: "x"}}, Waves: 1, Width: 100, Height: 100})

	code, page := get("/tree")
	for _, want := range []string{"<title>devci tree</title>", `id="f-fail"`, `id="fetch"`, "hooks.panel.push", `"ci":{"a":{"repo":"panyam/a"`} {
		if code != 200 || !strings.Contains(page, want) {
			t.Errorf("/tree = %d, lacks %q", code, want)
		}
	}
	_, body := get("/tree.json")
	var d struct {
		CI    map[string]RepoCI `json:"ci"`
		Error string            `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if a, ok := d.CI["a"]; !ok || a.Main == nil || a.Main.State != devci.Failed || len(a.OpenPRs) != 1 || a.OpenPRs[0].Number != 9 {
		t.Errorf("/tree.json ci[a] = %+v", d.CI["a"])
	}
	if _, ok := d.CI["x"]; ok {
		t.Error("a unit devci has no runs for got CI")
	}

	resp, _ := http.Post(srv.URL+"/tree/fetch", "text/plain", strings.NewReader(""))
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("fetch without JSON = %d, want 415", resp.StatusCode)
	}
	resp, _ = http.Post(srv.URL+"/tree/fetch", "application/json", strings.NewReader("{}"))
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("fetch = %d, want 202", resp.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(builds)
		last := n > 0 && builds[n-1]
		mu.Unlock()
		// The build records itself before the fetch's Refresh stores the graph, so also wait for
		// the fetch to end; a late store would clear the error the failed rebuild below sets.
		_, body := get("/tree.json")
		if n == 2 && last && strings.Contains(body, `"fetching":false`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("builds = %v, want a fetched build", builds)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A failed rebuild keeps the last graph and says why.
	mu.Lock()
	fail = true
	mu.Unlock()
	if err := s.Refresh(false); err == nil {
		t.Fatal("Refresh didn't fail")
	}
	code, _ = get("/tree")
	_, body = get("/tree.json")
	if code != 200 || !strings.Contains(body, `"error":"no manifest"`) {
		t.Errorf("after a failed rebuild: /tree = %d, /tree.json = %s", code, body)
	}
}

// A syntax error in tree.js stops the page's CI layer without a word, so check it parses.
func TestTreeJSParses(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	if out, err := exec.Command(node, "--check", "tree.js").CombinedOutput(); err != nil {
		t.Fatalf("tree.js: %v\n%s", err, out)
	}
}

// Package tree serves devci's /tree page: dagbump's graph of every unit in the manifest, with
// each repo's CI from devci's runs. It's apart from package devci so the daemon's core stays on the
// standard library, and dagbump's dependencies come in only here.
package tree

import (
	_ "embed"
	"encoding/json"
	"html/template"
	"log"
	"mime"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/panyam/devloop/dagbump"
	"github.com/panyam/devloop/dagbump/graphview"
	"github.com/panyam/devloop/devci"
)

// Runs is what the page reads from devci. *devci.Queue has all three.
type Runs interface {
	Jobs() []devci.Job
	LastScan() ([]devci.Watched, time.Time)
	// Pipeline asks GitHub for the repo's PRs and releases, at most once a minute.
	Pipeline(repo string) *devci.RepoPipeline
}

// Run is one devci run, as the page shows it.
type Run struct {
	ID     int    `json:"id"`
	State  string `json:"state"`
	SHA    string `json:"sha"`
	Branch string `json:"branch"`
}

// RepoCI is a repo's CI as devci last saw it.
type RepoCI struct {
	Repo    string `json:"repo"`
	Watched bool   `json:"watched"` // the watcher follows its default branch
	Branch  string `json:"branch,omitempty"`
	// Main is the newest light run on the default branch, from a push or the watcher.
	Main *Run `json:"main,omitempty"`
	// Heavy is the newest heavy run, on any branch.
	Heavy *Run `json:"heavy,omitempty"`
	// InFlight are the runs waiting, queued or running.
	InFlight []Run `json:"in_flight"`
	// OpenPRs and Unreleased come from the repo's pipeline, so only for a watched repo.
	// Unreleased are PRs that merged and aren't in a published release yet.
	OpenPRs    []devci.PRInfo `json:"open_prs"`
	Unreleased []devci.PRInfo `json:"unreleased_prs"`
	// PipelineErr says why the pipeline couldn't be read.
	PipelineErr string `json:"pipeline_err,omitempty"`
}

// CI works out each repo's RepoCI from devci's runs and its last watch scan. A repo the watcher
// doesn't follow takes its default branch from its newest main run, if it has one.
func CI(jobs []devci.Job, watched []devci.Watched) map[string]*RepoCI {
	out := map[string]*RepoCI{}
	get := func(repo string) *RepoCI {
		r := out[repo]
		if r == nil {
			r = &RepoCI{Repo: repo, InFlight: []Run{}, OpenPRs: []devci.PRInfo{}, Unreleased: []devci.PRInfo{}}
			out[repo] = r
		}
		return r
	}
	for _, w := range watched {
		r := get(w.Repo)
		r.Watched, r.Branch = true, w.Branch
	}
	jobs = append([]devci.Job(nil), jobs...)
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID > jobs[j].ID })
	for _, j := range jobs {
		r := get(j.Repo)
		if r.Branch == "" && j.Kind == devci.KindMain {
			r.Branch = j.Branch
		}
	}
	for _, j := range jobs {
		r := get(j.Repo)
		run := Run{ID: j.ID, State: j.State, SHA: j.SHA, Branch: j.Branch}
		if !j.Done() {
			r.InFlight = append(r.InFlight, run)
		}
		switch {
		case j.Kind == devci.KindHeavy:
			if r.Heavy == nil {
				r.Heavy = &run
			}
		case r.Branch != "" && j.Branch == r.Branch && j.State != devci.Skipped:
			if r.Main == nil {
				r.Main = &run
			}
		}
	}
	return out
}

// addPipeline fills r's PRs from the repo's pipeline.
func addPipeline(r *RepoCI, p *devci.RepoPipeline) {
	if p == nil {
		return
	}
	r.PipelineErr = p.Err
	for _, pp := range p.PRs {
		switch {
		case pp.PR.State == "open":
			r.OpenPRs = append(r.OpenPRs, pp.PR)
		case pp.PR.State == "merged" && pp.Release == "":
			r.Unreleased = append(r.Unreleased, pp.PR)
		}
	}
}

// RepoOf turns a unit's remote, such as github.com/panyam/devloop, into devci's owner/name.
// It returns "" for a remote that isn't on GitHub.
func RepoOf(remote string) string {
	r, ok := strings.CutPrefix(remote, "github.com/")
	if !ok {
		return ""
	}
	return strings.TrimSuffix(r, ".git")
}

// Server serves /tree, /tree.json and POST /tree/fetch. It keeps the last graph it built, and
// rebuilds it on Refresh.
type Server struct {
	Runs     Runs
	Manifest string // dagbump's manifest
	// Build reads the graph, after a git fetch in every clone when fetch is true. Nil means
	// dagbump.BuildGraph or BuildGraphFetched on Manifest.
	Build func(fetch bool) (*dagbump.Graph, error)

	mu       sync.Mutex
	units    []graphview.UnitView
	layout   *graphview.Layout
	built    time.Time
	err      string
	fetching bool
	pipes    map[string]*devci.RepoPipeline
}

// refreshPipelines reads each watched repo's pipeline, so the page's poll never waits on GitHub.
func (s *Server) refreshPipelines() {
	watched, _ := s.Runs.LastScan()
	pipes := map[string]*devci.RepoPipeline{}
	for _, w := range watched {
		pipes[w.Repo] = s.Runs.Pipeline(w.Repo)
	}
	s.mu.Lock()
	s.pipes = pipes
	s.mu.Unlock()
}

// Refresh rebuilds the graph. With fetch, every clone runs git fetch --tags first, so unreleased
// counts see origin's tags.
func (s *Server) Refresh(fetch bool) error {
	build := s.Build
	if build == nil {
		build = func(fetch bool) (*dagbump.Graph, error) {
			m, err := dagbump.LoadManifest(s.Manifest)
			if err != nil {
				return nil, err
			}
			if fetch {
				return dagbump.BuildGraphFetched(m)
			}
			return dagbump.BuildGraph(m)
		}
	}
	g, err := build(fetch)
	if err == nil {
		units := graphview.Views(g)
		byName := map[string]graphview.UnitView{}
		for _, v := range units {
			byName[v.Name] = v
		}
		var l *graphview.Layout
		if l, err = graphview.NewLayout(g, byName); err == nil {
			s.set(units, l)
			return nil
		}
	}
	s.mu.Lock()
	s.err = err.Error()
	s.mu.Unlock()
	return err
}

func (s *Server) set(units []graphview.UnitView, l *graphview.Layout) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.units, s.layout, s.built, s.err = units, l, time.Now(), ""
}

// Every rebuilds the graph and rereads the watched repos' pipelines every interval until stop is
// closed, starting now.
func (s *Server) Every(interval time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := s.Refresh(false); err != nil {
			log.Printf("devci tree: %v", err)
		}
		s.refreshPipelines()
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// data is /tree.json, and the DATA the page starts with.
func (s *Server) data() map[string]any {
	watched, _ := s.Runs.LastScan()
	ci := CI(s.Runs.Jobs(), watched)
	s.mu.Lock()
	defer s.mu.Unlock()
	for repo, r := range ci {
		addPipeline(r, s.pipes[repo])
	}
	byUnit := map[string]*RepoCI{}
	for _, u := range s.units {
		if r := ci[RepoOf(u.Remote)]; r != nil {
			byUnit[u.Name] = r
		}
	}
	return map[string]any{"units": s.units, "layout": s.layout, "ci": byUnit, "built": s.built,
		"error": s.err, "fetching": s.fetching}
}

//go:embed tree.js
var treeJS string

const controls = `<label><input type="checkbox" id="f-fail"> failing</label>
    <label><input type="checkbox" id="f-busy"> in flight</label>
    <button id="fetch" title="git fetch --tags in every clone, then rebuild">Fetch</button>
    <span class="src" id="built"></span>
    <a href="/">runs</a> <a href="/pipeline">pipeline</a>`

// Handler serves the page and its data. Put it behind devci.Guard.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tree", func(w http.ResponseWriter, r *http.Request) {
		d := s.data()
		units, _ := d["units"].([]graphview.UnitView)
		layout, _ := d["layout"].(*graphview.Layout)
		if layout == nil {
			http.Error(w, "the graph isn't built yet: "+d["error"].(string), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		err := graphview.RenderPage(w, graphview.Page{
			Title: "devci tree", Layout: layout, Units: units, Manifest: dagbump.CompactPath(s.Manifest),
			Data:     map[string]any{"ci": d["ci"], "built": d["built"], "error": d["error"], "fetching": d["fetching"]},
			Controls: template.HTML(controls), Script: template.HTML("<script>\n" + treeJS + "</script>"),
		})
		if err != nil {
			log.Printf("devci tree: the page stopped part way: %v", err)
		}
	})
	mux.HandleFunc("GET /tree.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.data())
	})
	mux.HandleFunc("POST /tree/fetch", func(w http.ResponseWriter, r *http.Request) {
		// Like devci's buttons: a JSON body, which a page on another site can't send without a preflight.
		if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
			http.Error(w, "send Content-Type: application/json", http.StatusUnsupportedMediaType)
			return
		}
		s.mu.Lock()
		busy := s.fetching
		s.fetching = true
		s.mu.Unlock()
		if !busy {
			go func() {
				if err := s.Refresh(true); err != nil {
					log.Printf("devci tree: fetch: %v", err)
				}
				s.mu.Lock()
				s.fetching = false
				s.mu.Unlock()
			}()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]bool{"fetching": true})
	})
	return mux
}

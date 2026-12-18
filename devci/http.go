package devci

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Handler serves the queue's API and dashboard:
//
//	GET  /health          "ok", for the pre-push hook to see the daemon is up
//	POST /enqueue         a Request as JSON; answers 202 with the Job
//	GET  /runs            every job as JSON, newest first
//	GET  /                the dashboard
//	GET  /runs/{id}       one run's page, with its log following live
//	GET  /runs/{id}/log   the log as text, or as server-sent events with Accept: text/event-stream
//	GET  /runs/{id}/steps the steps as JSON (see Steps)
//	GET  /runs/{id}/files every file in the run's artifacts folder as JSON
//	GET  /runs/{id}/files/{path...}  one of those files
//	GET  /setup/github-app the page that creates a GitHub App for check runs (see appSetup)
//	GET  /pipeline        where each PR is, light CI to release, per watched repo (see Pipeline)
//	GET  /runs/{id}/release the PRs and direct commits a release commit ships (see Release)
//	GET  /runs/{id}/heavy the release workflows at the run's commit (see Heavy)
//	POST /runs/{id}/heavy {"workflows": [...]} dispatches those on the run's branch
//	POST /runs/{id}/heavy-local runs make ci-heavy here on the run's commit (see RunHeavyHere)
//	POST /runs/{id}/rerun queues a fresh run of a finished run (see Rerun)
//	POST /runs/{id}/open-pr opens a PR for a pushed branch with none (see OpenPR)
//
// It answers only requests addressed to a loopback name (see allowedHosts), so a web page can't
// reach it by pointing its own domain at 127.0.0.1. /enqueue also requires a JSON Content-Type,
// which a browser can't send to another origin without asking first.
func Handler(q *Queue) http.Handler {
	mux := http.NewServeMux()
	setup := &appSetup{q: q}
	mux.HandleFunc("GET /pipeline", pipelineHandler(q))
	mux.HandleFunc("GET /setup/github-app", setup.page)
	mux.HandleFunc("GET /setup/github-app/callback", setup.callback)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /api-usage", func(w http.ResponseWriter, r *http.Request) {
		since, calls := apiUsage.Snapshot()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"since": since, "calls": calls})
	})
	mux.HandleFunc("POST /enqueue", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		var req Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		j, err := q.Enqueue(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		got, _ := q.Job(j.ID)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(got)
	})
	mux.HandleFunc("GET /runs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(q.Jobs())
	})
	mux.HandleFunc("GET /repos", func(w http.ResponseWriter, r *http.Request) {
		repos, _ := q.Repos()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(repos)
	})
	mux.HandleFunc("GET /queues", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(q.Queues())
	})
	mux.HandleFunc("POST /repos", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		var req struct {
			Repo string `json:"repo"`
			Dir  string `json:"dir"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		c, err := q.Onboard(req.Repo, req.Dir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go q.Scan()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(c)
	})
	mux.HandleFunc("DELETE /repos/{owner}/{name}", func(w http.ResponseWriter, r *http.Request) {
		if err := q.Offboard(r.PathValue("owner") + "/" + r.PathValue("name")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go q.Scan()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		jobs, repo := q.Jobs(), r.URL.Query().Get("repo")
		if repo != "" {
			kept := jobs[:0]
			for _, j := range jobs {
				if j.Repo == repo {
					kept = append(kept, j)
				}
			}
			jobs = kept
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		watched, at := q.LastScan()
		repos, _ := q.Repos()
		if repo != "" {
			kept := repos[:0]
			for _, r := range repos {
				if r.Repo == repo {
					kept = append(kept, r)
				}
			}
			repos = kept
		}
		queues := q.Queues()
		if repo != "" {
			kept := queues[:0]
			for _, v := range queues {
				if v.Repo == repo {
					kept = append(kept, v)
				}
			}
			queues = kept
		}
		v := listView{Repo: repo, Jobs: q.listRows(jobs, watched), Watched: watched, ScannedAt: at, Repos: repos, Keep: q.keep(), Queues: queues}
		if err := listPage.Execute(w, v); err != nil {
			log.Printf("local-ci serve: the run list stopped part way: %v", err)
		}
	})
	mux.HandleFunc("GET /runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		// A release's heavy checks finish minutes after the run, so the page asks GitHub again.
		j, _ = q.Relink(j.ID)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := runPage.Execute(w, newRunView(q, j)); err != nil {
			log.Printf("local-ci serve: run %d's page stopped part way: %v", j.ID, err)
		}
	})
	mux.HandleFunc("GET /runs/{id}/steps", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(q.stepsWithMedians(j))
	})
	mux.HandleFunc("GET /runs/{id}/release", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(q.Release(j))
	})
	mux.HandleFunc("GET /runs/{id}/heavy", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		h, err := q.Heavy(j)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(h)
	})
	mux.HandleFunc("POST /runs/{id}/heavy", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		var body struct {
			Workflows []string `json:"workflows"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		started, err := q.RunHeavy(j, body.Workflows)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]any{"started": started, "error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"started": started})
	})
	mux.HandleFunc("POST /runs/{id}/open-pr", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		pr, err := q.OpenPR(j.ID)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(pr)
	})
	mux.HandleFunc("POST /runs/{id}/rerun", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		n, err := q.Rerun(j.ID)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": n.ID, "state": n.State})
	})
	mux.HandleFunc("POST /runs/{id}/heavy-local", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		h, err := q.RunHeavyHere(j.ID)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": h.ID, "state": h.State})
	})
	mux.HandleFunc("GET /runs/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(files(j))
	})
	mux.HandleFunc("GET /runs/{id}/files/{path...}", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok || j.Artifacts == "" {
			if ok {
				http.NotFound(w, r)
			}
			return
		}
		// os.Root keeps the path, symlinks included, inside the folder.
		root, err := os.OpenRoot(j.Artifacts)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer root.Close()
		if name, ok := strings.CutSuffix(r.PathValue("path"), ".log"); ok && r.Header.Get("Accept") == "text/event-stream" {
			followStep(q, j.ID, root, name, w, r)
			return
		}
		if strings.HasSuffix(r.PathValue("path"), ".log") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		http.ServeFileFS(w, r, root.FS(), r.PathValue("path"))
	})
	mux.HandleFunc("GET /runs/{id}/log", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			follow(w, r, func() (*os.File, error) {
				j, _ := q.Job(j.ID)
				return os.Open(j.Log)
			}, func() (bool, string) {
				j, _ := q.Job(j.ID)
				return j.Done(), j.State
			})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		http.ServeFile(w, r, j.Log)
	})
	return Guard(mux)
}

// Guard answers a request only when it's addressed to a loopback name (see allowedHosts), so a
// web page can't reach h through a domain that resolves to 127.0.0.1.
func Guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if hh, _, err := net.SplitHostPort(host); err == nil {
			host = hh
		}
		if !allowedHosts[strings.ToLower(strings.Trim(host, "[]"))] {
			http.Error(w, "local-ci-serve answers only 127.0.0.1, localhost, localci and local-ci", http.StatusMisdirectedRequest)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// allowedHosts are the names the daemon answers to. localci and local-ci need an /etc/hosts line.
var allowedHosts = map[string]bool{"127.0.0.1": true, "::1": true, "localhost": true, "localci": true, "local-ci": true}

// File is one file in a run's artifacts folder.
type File struct {
	Path string `json:"path"` // relative to the folder, with forward slashes
	Size int64  `json:"size"`
}

func files(j Job) []File {
	if j.Artifacts == "" {
		return nil
	}
	var out []File
	filepath.WalkDir(j.Artifacts, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(j.Artifacts, p)
		out = append(out, File{Path: filepath.ToSlash(rel), Size: info.Size()})
		return nil
	})
	return out
}

type listView struct {
	Repo      string // the filter, empty for every repo
	Jobs      []listRow
	Watched   []Watched // from the last Scan
	ScannedAt time.Time
	Repos     []RepoStatus // from the last Scan
	Keep      int          // how many finished runs the daemon keeps
	Queues    []QueueView  // merge queues with a batch in flight or a last action
}

// listRow is a run with what the list's chips filter on.
type listRow struct {
	Job
	HasPR     bool // GitHub has a PR that contains the commit
	OnDefault bool // the run is on its repo's default branch
	Release   bool // a version tag points at the commit, or tag-next made one after it
	CanOpenPR bool // see canOpenPR
}

// listRows works out each run's flags. Default branches come from the last scan, and from the
// clone for a repo the watcher doesn't cover, once per repo.
func (q *Queue) listRows(jobs []Job, watched []Watched) []listRow {
	defaults := map[string]string{}
	for _, w := range watched {
		defaults[w.Repo] = w.Branch
	}
	rows := make([]listRow, 0, len(jobs))
	for _, j := range jobs {
		def, ok := defaults[j.Repo]
		if !ok {
			def = defaultBranch(q.cloneFor(j.Repo, j.Dir))
			defaults[j.Repo] = def
		}
		r := listRow{Job: j, HasPR: len(j.PRs) > 0, OnDefault: j.Branch != "" && j.Branch == def, CanOpenPR: canOpenPR(j, def)}
		for _, t := range j.Tags {
			r.Release = r.Release || versionTag.MatchString(t)
		}
		if j.Tagged != nil && len(j.Tagged.Tags) > 0 {
			r.Release = true
		}
		rows = append(rows, r)
	}
	return rows
}

type runView struct {
	Job
	Steps []Step
	Files []File
	// Shown are GitHub's checks minus skipped ones. In local mode every test job skips.
	Shown   []Check
	Skipped int
	Release *Release    // set when a tag points at the commit
	Heavy   []Job       // heavy runs of the same commit, newest first
	Pipe    *PRPipeline // the PR whose head or merge commit this run is, if any
	// CanOpenPR offers Open PR on the page (see canOpenPR).
	CanOpenPR bool
}

func newRunView(q *Queue, j Job) *runView {
	v := &runView{Job: j, Steps: q.stepsWithMedians(j), Files: files(j), Release: q.Release(j), Pipe: q.PipelineFor(j.Repo, j.SHA)}
	v.CanOpenPR = canOpenPR(j, defaultBranch(q.cloneFor(j.Repo, j.Dir)))
	for _, o := range q.Jobs() {
		if o.Kind == KindHeavy && o.Repo == j.Repo && o.SHA == j.SHA && o.ID != j.ID {
			v.Heavy = append(v.Heavy, o)
		}
	}
	for _, c := range j.Checks {
		if c.State == "skipped" {
			v.Skipped++
		} else {
			v.Shown = append(v.Shown, c)
		}
	}
	return v
}

// jsonBody refuses a request without a JSON Content-Type, which a browser can't send to another
// origin without a preflight.
func jsonBody(w http.ResponseWriter, r *http.Request) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	return true
}

func jobFor(q *Queue, w http.ResponseWriter, r *http.Request) (Job, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return Job{}, false
	}
	j, ok := q.Job(id)
	if !ok {
		http.NotFound(w, r)
	}
	return j, ok
}

// followStep follows a step's log, <name>.log in the run's artifacts, until the run log has the
// step's result line or the run ends. The done event's data is passed or failed.
func followStep(q *Queue, id int, root *os.Root, name string, w http.ResponseWriter, r *http.Request) {
	follow(w, r, func() (*os.File, error) { return root.Open(name + ".log") }, func() (bool, string) {
		j, _ := q.Job(id)
		for _, s := range Steps(j) {
			if s.Name == name && !s.Running {
				return true, map[bool]string{true: Passed, false: Failed}[s.Passed]
			}
		}
		return j.Done(), j.State
	})
}

// follow sends a file line by line as server-sent events, then a "done" event with finished's
// data once finished reports true and every line is sent. It opens the file again each poll
// until open succeeds, since a queued run has no log yet.
func follow(w http.ResponseWriter, r *http.Request, open func() (*os.File, error), finished func() (bool, string)) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var rd *bufio.Reader
	var partial string
	for {
		done, data := finished()
		if f == nil {
			if f, _ = open(); f != nil {
				rd = bufio.NewReader(f)
			}
		}
		for rd != nil {
			s, err := rd.ReadString('\n')
			partial += s
			if err != nil {
				break
			}
			fmt.Fprintf(w, "data: %s\n\n", partial[:len(partial)-1])
			partial = ""
		}
		if done {
			if partial != "" {
				fmt.Fprintf(w, "data: %s\n\n", partial)
			}
			fmt.Fprintf(w, "event: done\ndata: %s\n\n", data)
			fl.Flush()
			return
		}
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

var funcs = template.FuncMap{
	"short": short,
	"ms":    fmtMS,
	"ago": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return time.Since(t).Truncate(time.Second).String() + " ago"
	},
	"unix": func(t time.Time) int64 { return t.Unix() },
	// since is a compact age for tables: 45s ago, 12m ago, 10h ago, 3d ago.
	"since": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		d := time.Since(t)
		switch {
		case d < time.Minute:
			return fmt.Sprintf("%ds ago", int(d.Seconds()))
		case d < time.Hour:
			return fmt.Sprintf("%dm ago", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%dh ago", int(d.Hours()))
		default:
			return fmt.Sprintf("%dd ago", int(d.Hours()/24))
		}
	},
	// rootTags and moduleTags split v0.8.25 from storage/v0.8.25 and the like, so a release's
	// row shows its version and a count of the rest.
	"rootTags": func(tags []string) []string {
		var out []string
		for _, t := range tags {
			if !strings.Contains(t, "/") {
				out = append(out, t)
			}
		}
		return out
	},
	"moduleTags": func(tags []string) []string {
		var out []string
		for _, t := range tags {
			if strings.Contains(t, "/") {
				out = append(out, t)
			}
		}
		return out
	},
	"join": strings.Join,
	"tookSecs": func(j Job) int64 {
		switch {
		case j.Started.IsZero():
			return 0
		case j.Finished.IsZero():
			return int64(time.Since(j.Started).Seconds())
		default:
			return int64(j.Finished.Sub(j.Started).Seconds())
		}
	},
	// rank orders states for sorting by urgency: failures, then work in progress, then the rest.
	"rank": func(state string) int {
		return map[string]int{Failed: 0, Errored: 1, Running: 2, OnGitHub: 2, Queued: 3, Waiting: 4, Passed: 5, Skipped: 6, Superseded: 7}[state]
	},
	"took": func(j Job) string {
		switch {
		case j.Started.IsZero():
			return ""
		case j.Finished.IsZero():
			return time.Since(j.Started).Truncate(time.Second).String() + "…"
		default:
			return j.Finished.Sub(j.Started).Truncate(time.Second).String()
		}
	},
}

const style = `<link rel="icon" href="data:,"><style>
body{font:14px system-ui,sans-serif;margin:2rem;color:#222}
table{border-collapse:collapse}td,th{padding:.3rem .8rem;text-align:left;border-bottom:1px solid #ddd}
code,pre{font:12px ui-monospace,monospace}pre{background:#f6f6f6;padding:1rem;overflow:auto;max-height:75vh}
pre.tail{max-height:20em}summary{cursor:pointer;color:#555}
.passed,.check-success,.pr-merged{color:#176f2c}.check-failure,.check-cancelled,.check-timed_out,.check-error{color:#b42318}
.check-queued,.check-in_progress,.check-pending,.pr-open{color:#8a6100}.check-skipped,.check-neutral,.pr-closed{color:#777}
.kind{font-size:11px;padding:0 .3rem;border:1px solid #aaa;border-radius:3px;color:#555}.skipped{color:#777}.watched{color:#555}
.passed{color:#176f2c}.failed,.error{color:#b42318}.running,.github,.queued,.waiting{color:#8a6100}.superseded{color:#777}
</style>`

var listPage = template.Must(template.New("list").Funcs(funcs).Parse(`{{define "tags"}}{{range rootTags .}}<code>{{.}}</code> {{end}}{{with moduleTags .}}<span class="more" title="{{join . ", "}}">+{{len .}} module tags</span>{{end}}{{end}}<!DOCTYPE html>
<html><head><title>local-ci serve</title>` + style + listStyle + `</head><body>
<h1>local-ci serve{{if .Repo}}: {{.Repo}}{{end}}</h1>
<p><a href="/pipeline{{if .Repo}}?repo={{.Repo}}{{end}}">Pipeline</a>: where each PR is, from light CI to release. <a href="/tree">Tree</a>: every repo in dagbump's graph, with what's unreleased, lagging and running.{{if .Repo}} <a href="/">All repos</a>{{end}}</p>
<div id="watched">{{if .Watched}}<p class="watched">Watching {{range $i, $w := .Watched}}{{if $i}}, {{end}}<a href="/?repo={{$w.Repo}}">{{$w.Repo}}</a> <code>{{$w.Branch}}</code> at <code>{{short $w.Head}}</code>{{end}}. Checked {{ago .ScannedAt}}.</p>
{{else}}<p class="watched">Watching no repos yet. Open Repos below to see why for each repo with a run here.</p>{{end}}</div>
{{if .Queues}}<div id="queues"><p class="watched">Merge queue:</p><ul>{{range .Queues}}<li><a href="/?repo={{.Repo}}">{{.Repo}}</a>: {{if .Branch}}testing <code>{{.Branch}}</code> with {{.PRs}}{{if .Job}}, <a href="/runs/{{.Job}}">run #{{.Job}}</a>{{end}}, started {{ago .Started}}.{{else}}no batch in flight.{{end}}{{range .Next}} Then {{.}}.{{end}}{{with .Last}} Last: {{.}}.{{end}}</li>
{{end}}</ul></div>{{end}}
<details id="repos"><summary>Repos: {{len .Repos}} onboarded or with runs here. The watcher runs merges on the default branch of each watched repo.</summary>
{{if .Repos}}<table><thead><tr><th>Repo</th><th>CI_MODE</th><th>Queue</th><th>Clone</th><th>Default branch</th><th>Last run</th><th>Watched</th></tr></thead>
<tbody>{{range .Repos}}<tr><td><a href="/?repo={{.Repo}}">{{.Repo}}</a></td><td>{{with .ModeText}}<code>{{.}}</code>{{end}}</td><td>{{.QueueText}}</td><td>{{if .Dir}}<code>{{.Dir}}</code>{{else}}none{{end}}</td><td>{{with .Branch}}<code>{{.}}</code>{{end}}</td>
<td>{{if .LastRun}}<a href="/runs/{{.LastRun}}">#{{.LastRun}}</a> <span class="pill {{.LastState}}">{{.LastState}}</span> {{since .LastAt}}{{end}}</td><td>{{if .Watched}}<span class="passed">yes</span>{{else}}{{.Why}}{{end}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="watched">No repo has a run here yet, or the first scan hasn't finished. A push gets a run when the repo's CI_MODE is local and this daemon is up.</p>{{end}}
<p class="watched">The daemon keeps the newest {{.Keep}} finished runs. A repo that isn't onboarded drops off this list once all its runs age out.</p></details>
<p><input id="filter" type="search" placeholder="Filter runs: repo, branch, commit, PR, tag, state…" autocomplete="off">
<span id="chips"><button data-f="all">All</button><button data-f="pr">With PR</button><button data-f="nopr">No PR</button><button data-f="default">Default branch</button><button data-f="release">Releases</button></span>
<span id="count"></span></p>
<table id="runs"><thead><tr><th data-col="id" data-num>#</th><th data-col="repo">Repo</th><th data-col="branch">Branch</th><th data-col="commit">Commit</th><th data-col="pr">PR</th><th data-col="tags">Tags</th><th data-col="state" data-num>State</th><th data-col="steps" data-num>Steps</th><th data-col="queued" data-num>Queued</th><th data-col="took" data-num>Took</th></tr></thead>
<tbody>{{range .Jobs}}<tr data-pr="{{if .Linked.IsZero}}?{{else if .HasPR}}1{{end}}" data-default="{{if .OnDefault}}1{{end}}" data-release="{{if .Release}}1{{end}}"><td data-sort="{{.ID}}"><a href="/runs/{{.ID}}">{{.ID}}</a></td><td><a href="/?repo={{.Repo}}">{{.Repo}}</a></td><td>{{.Branch}}{{if eq .Kind "main"}} <span class="kind">main</span>{{end}}{{if eq .Kind "heavy"}} <span class="kind">heavy</span>{{end}}</td>
<td><a href="https://github.com/{{.Repo}}/commit/{{.SHA}}"><code>{{short .SHA}}</code></a></td>
<td data-sort="{{range .PRs}}{{.Number}}{{end}}">{{range .PRs}}<a href="{{.URL}}" title="{{.Title}}">#{{.Number}}</a> <span class="pr-{{.State}}">{{.State}}</span> {{end}}{{if .CanOpenPR}}<button class="open-pr" data-id="{{.ID}}">Open PR</button>{{end}}</td>
<td>{{template "tags" .Tags}}{{with .Tagged}}{{if .Tags}}→ {{template "tags" .Tags}}{{end}}{{end}}</td>
<td data-sort="{{rank .State}}"><span class="pill {{.State}}">{{.State}}</span></td>
<td data-sort="{{.StepsFailed}}.{{.StepsPassed}}">{{if or .StepsPassed .StepsFailed}}<span class="passed">{{.StepsPassed}} passed</span>{{if .StepsFailed}}, <span class="failed">{{.StepsFailed}} failed</span>{{end}}{{end}}</td>
<td data-sort="{{unix .Enqueued}}" title="{{.Enqueued.Format "2006-01-02 15:04:05"}}">{{since .Enqueued}}</td><td data-sort="{{tookSecs .Job}}">{{took .Job}}</td></tr>
{{else}}<tr><td colspan="10">No runs yet.</td></tr>{{end}}</tbody>
</table>
<script>
// Sort by a column (click its header, again to flip), filter as you type, and refresh the rows
// every 3s without losing either: both live in the URL's hash.
const table = document.getElementById("runs"), filter = document.getElementById("filter"), count = document.getElementById("count");
const heads = [...table.tHead.rows[0].cells];
let sortCol = "id", desc = true;
const hash = new URLSearchParams(location.hash.slice(1));
if (hash.get("sort")) { sortCol = hash.get("sort"); desc = hash.get("dir") !== "asc"; }
filter.value = hash.get("q") || "";
// Chips narrow the rows by what each run is: in a PR, not in one, on the default branch, a release.
const chips = [...document.querySelectorAll("#chips button")];
let chip = hash.get("f") || "all";
// A run whose links GitHub hasn't been asked for yet ("?") counts as neither.
const keep = r => chip === "pr" ? r.dataset.pr === "1" : chip === "nopr" ? r.dataset.pr === ""
  : chip === "default" ? r.dataset.default === "1" : chip === "release" ? r.dataset.release === "1" : true;
chips.forEach(c => c.onclick = () => { chip = c.dataset.f; apply(); });
const key = (row, i, num) => {
  const c = row.cells[i]; if (!c) return "";
  const v = c.dataset.sort ?? c.textContent.trim().toLowerCase();
  return num ? parseFloat(v) || 0 : v;
};
function apply() {
  const tbody = table.tBodies[0], rows = [...tbody.rows].filter(r => r.cells.length > 1);
  const i = heads.findIndex(h => h.dataset.col === sortCol), num = i >= 0 && heads[i].hasAttribute("data-num");
  if (i >= 0) rows.sort((a, b) => { const x = key(a, i, num), y = key(b, i, num); return (x < y ? -1 : x > y ? 1 : 0) * (desc ? -1 : 1); });
  const q = filter.value.trim().toLowerCase();
  let shown = 0;
  for (const r of rows) { r.hidden = !keep(r) || (q !== "" && !r.textContent.toLowerCase().includes(q)); if (!r.hidden) shown++; tbody.append(r); }
  count.textContent = shown < rows.length ? shown + " of " + rows.length + " runs" : rows.length + " runs";
  chips.forEach(c => c.classList.toggle("on", c.dataset.f === chip));
  heads.forEach(h => h.classList.toggle("sorted", h.dataset.col === sortCol));
  heads.forEach(h => h.dataset.dir = h.dataset.col === sortCol ? (desc ? "desc" : "asc") : "");
  const p = new URLSearchParams({sort: sortCol, dir: desc ? "desc" : "asc"}); if (q) p.set("q", filter.value.trim()); if (chip !== "all") p.set("f", chip);
  history.replaceState(null, "", "#" + p);
}
heads.forEach(h => h.onclick = () => { desc = h.dataset.col === sortCol ? !desc : h.hasAttribute("data-num"); sortCol = h.dataset.col; apply(); });
filter.oninput = apply;
// Open PR: the rows are swapped every 3s, so the table listens for the click.
table.addEventListener("click", async e => {
  const b = e.target.closest("button.open-pr"); if (!b) return;
  b.disabled = true; b.textContent = "Opening…";
  const res = await fetch("/runs/" + b.dataset.id + "/open-pr", {method: "POST", headers: {"Content-Type": "application/json"}, body: "{}"});
  const body = await res.json();
  if (body.url) { const a = document.createElement("a"); a.href = body.url; a.textContent = "#" + body.number; b.replaceWith(a); }
  else { b.textContent = "Open PR"; b.disabled = false; b.title = body.error; alert(body.error); }
});
apply();
setInterval(async () => {
  let res;
  try { res = await fetch(location.pathname + location.search); } catch { return; } // the daemon is restarting
  if (!res.ok) return;
  const doc = new DOMParser().parseFromString(await res.text(), "text/html");
  table.tBodies[0].replaceWith(doc.getElementById("runs").tBodies[0]);
  document.getElementById("watched").replaceWith(doc.getElementById("watched"));
  const repos = doc.getElementById("repos"), open = document.getElementById("repos").open;
  repos.open = open;
  document.getElementById("repos").replaceWith(repos);
  apply();
}, 3000);
</script></body></html>`))

const listStyle = `<style>
#filter{width:28rem;max-width:100%;padding:.35rem .6rem;border:1px solid #ccc;border-radius:6px;font:inherit}
#count{color:#777;margin-left:.5rem}
table#runs{width:100%;border-collapse:separate;border-spacing:0;border:1px solid #e3e3e3;border-radius:8px;overflow:hidden}
#runs th{position:sticky;top:0;background:#f7f7f8;border-bottom:1px solid #e3e3e3;cursor:pointer;user-select:none;white-space:nowrap}
#runs th:hover{background:#efeff1}
#runs th.sorted{color:#111}#runs th[data-dir=desc]::after{content:" ▼";font-size:9px}#runs th[data-dir=asc]::after{content:" ▲";font-size:9px}
#runs td{border-bottom:1px solid #f0f0f0;vertical-align:top}
#runs td:nth-child(7),#runs td:nth-child(8),#runs td:nth-child(9),#runs td:nth-child(10){white-space:nowrap}
#chips{margin-left:.5rem}#chips button{font:inherit;font-size:13px;padding:.25rem .6rem;border:1px solid #ccc;background:#fff;cursor:pointer}
#chips button:first-child{border-radius:6px 0 0 6px}#chips button:last-child{border-radius:0 6px 6px 0}#chips button+button{border-left:none}
#chips button.on{background:#1f6feb;border-color:#1f6feb;color:#fff}
button.open-pr{font-size:12px;padding:.05rem .45rem;border:1px solid #1f6feb;color:#1f6feb;background:#fff;border-radius:5px;cursor:pointer}
.more{color:#777;font-size:12px;cursor:help;border-bottom:1px dotted #aaa;white-space:nowrap}
#runs tbody tr:nth-child(even){background:#fcfcfd}#runs tbody tr:hover{background:#f3f7ff}
#runs tbody tr:last-child td{border-bottom:none}
.pill{display:inline-block;padding:.05rem .5rem;border-radius:999px;font-size:12px;font-weight:600;background:#eee}
.pill.passed{background:#e3f4e8}.pill.failed,.pill.error{background:#fde8e6}.pill.running,.pill.github,.pill.queued,.pill.waiting{background:#fff3d6}
.pill.skipped,.pill.superseded{background:#f0f0f0}
</style>`

//go:embed logview.js
var logviewJS string

//go:embed timeline.js
var timelineJS string

//go:embed run.js
var runJS string

const runStyle = `<style>
#run{display:grid;grid-template-columns:18rem minmax(0,1fr);gap:1.5rem;align-items:start}
#side{position:sticky;top:1rem;display:flex;flex-direction:column;gap:2px;border-right:1px solid #e3e3e3;padding-right:.8rem}
#side a{display:flex;gap:.4rem;padding:.3rem .5rem;border-radius:6px;color:#222;text-decoration:none;white-space:nowrap}
#side .nm{overflow:hidden;text-overflow:ellipsis}#side .mark{flex:none}
#side a:hover{background:#f3f3f5}#side a.on{background:#e8effd;font-weight:600}
#side a.passed .mark{color:#176f2c}#side a.failed{color:#b42318}#side a.running .mark{color:#8a6100}
#side .dur{flex:none;margin-left:auto;padding-left:.5rem;color:#777;font-weight:400;font-size:12px}
.side-head{margin:.8rem .5rem .2rem;color:#777;font-size:12px;font-weight:600}#side .none{margin:.2rem .5rem;color:#777}
main{min-width:0}main h2:first-child{margin-top:0}.note{color:#555}
.pane-head{display:flex;gap:.8rem;align-items:baseline}.pane-head h2{margin:0 0 .6rem}#step-details{color:#555}
.logview{font:12px/1.5 ui-monospace,monospace;background:#f6f6f6;border-radius:6px;padding:.5rem 0;overflow:auto}
.logview .ln{display:flex;white-space:pre-wrap;word-break:break-all}
.logview .ln>a{flex:none;width:4rem;padding-right:1rem;text-align:right;color:#999;text-decoration:none;user-select:none}
.logview .ln:target,.logview .ln.hl{background:#fff3c4}.logview .ln>a:hover{color:#1f6feb}
.tl-row{display:flex;align-items:center;gap:.6rem;height:22px}.tl-name{flex:none;width:12rem;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tl-track{position:relative;flex:1;height:12px;background:#f3f3f5;border-radius:3px}.tl-bar{position:absolute;top:0;bottom:0;border-radius:3px}
.tl-bar.passed{background:#2da44e}.tl-bar.failed{background:#cf222e}.tl-bar.running{background:#d4a72c}.tl-dur{flex:none;width:4.5rem;text-align:right;color:#777;font-size:12px}
.a-b{font-weight:700}.a-dim{opacity:.7}
.a-fg0{color:#24292f}.a-fg1{color:#cf222e}.a-fg2{color:#116329}.a-fg3{color:#9a6700}.a-fg4{color:#0550ae}.a-fg5{color:#8250df}.a-fg6{color:#1b7c83}.a-fg7{color:#6e7781}
.a-fg8{color:#57606a}.a-fg9{color:#a40e26}.a-fg10{color:#1a7f37}.a-fg11{color:#7d4e00}.a-fg12{color:#0969da}.a-fg13{color:#a475f9}.a-fg14{color:#3192aa}.a-fg15{color:#8c959f}
.a-bg1{background:#ffebe9}.a-bg2{background:#dafbe1}.a-bg3{background:#fff8c5}.a-bg4{background:#ddf4ff}.a-bg5{background:#fbefff}.a-bg6{background:#d8f8f5}
</style>`

var runPage = template.Must(template.New("run").Funcs(funcs).Funcs(template.FuncMap{"mark": stageMark, "runJS": func() template.JS { return template.JS(logviewJS + "\n" + timelineJS + "\n" + runJS) }}).Parse(stripTmpl + `<!DOCTYPE html>
<html><head><title>#{{.ID}} {{.Repo}} {{short .SHA}}</title>` + style + pipelineStyle + runStyle + `</head><body data-run="{{.ID}}"{{if .Done}} data-done="1"{{end}}{{if not .Started.IsZero}} data-started="{{.Started.UnixMilli}}"{{end}}{{if not .Finished.IsZero}} data-finished="{{.Finished.UnixMilli}}"{{end}}>
<p><a href="/">All runs</a></p>
<h1>#{{.ID}} {{.Repo}} <code>{{short .SHA}}</code></h1>
<p>Branch <code>{{.Branch}}</code>, <span id="state" class="{{.State}}">{{.State}}</span>
{{if .SupersededBy}}by <code>{{short .SupersededBy}}</code>{{end}} {{if .Err}}: {{.Err}}{{end}}
{{if .Done}} <button id="rerun">Re-run</button> <span id="rerun-result"></span>{{end}}</p>
{{if .GitHub}}<p id="github">Sent to GitHub Actions:{{range .GitHubRuns}} <a href="{{.URL}}">{{.File}}</a> {{.State}}{{else}} waiting for GitHub to start {{range .GitHub}}{{.}} {{end}}{{end}}</p>{{end}}
{{if .StayLocal}}<p id="stay-local">Not sent to GitHub: {{.StayLocal}}</p>{{end}}
<div id="run">
<nav id="side">
<a href="#summary" data-pane="summary">Summary</a>
<a href="#output" data-pane="output">Run output</a>
<div class="side-head">Steps</div>
<div id="step-nav">{{range .Steps}}<a href="#{{.Name}}" data-pane="step" data-step="{{.Name}}" data-log="{{.Log}}" data-details="{{.Details}}" class="{{if .Running}}running{{else if .Passed}}passed{{else}}failed{{end}}" title="{{.Name}}"><span class="mark">{{if .Running}}●{{else if .Passed}}✓{{else}}✗{{end}}</span><span class="nm">{{.Name}}</span><span class="dur"{{if .MedianOf}} title="median {{ms .MedianMS}} of {{.MedianOf}} runs"{{end}}>{{.Duration}}</span></a>
{{else}}<p class="none">No steps yet.</p>{{end}}</div>
</nav>
<main>
<section id="pane-summary">
{{if eq .Kind "main"}}<p>The daemon started this run: it's a new head of <code>{{.Branch}}</code>.</p>{{end}}
{{if eq .Kind "heavy"}}<p>A heavy run: <code>make ci-heavy</code> on this commit, posting <code>ci/local-heavy</code>.</p>
{{if .SARIF}}<p>Uploaded to code scanning: {{range .SARIF}}<code>{{.}}</code> {{end}}(<a href="https://github.com/{{.Repo}}/security/code-scanning">alerts</a>)</p>{{end}}
{{if .SARIFErr}}<p class="failed">Code scanning upload failed: {{.SARIFErr}}</p>{{end}}{{end}}
{{if .CheckErr}}<p class="failed">Check run: {{.CheckErr}}</p>{{end}}
{{range .PRs}}<p>PR <a href="{{.URL}}">#{{.Number}} {{.Title}}</a>, <span class="pr-{{.State}}">{{.State}}</span></p>{{end}}
{{if .CanOpenPR}}<p><code>{{.Branch}}</code> has no PR. <button id="open-pr">Open PR</button> <span id="open-pr-result"></span></p>{{end}}
{{with .Pipe}}<p>Pipeline of <a href="{{.PR.URL}}">#{{.PR.Number}}</a> (<a href="/pipeline?repo={{$.Repo}}">all</a>):</p>{{template "strip" .}}{{end}}
{{with .Tagged}}<p>make tag-next: {{if .Tags}}tagged {{range .Tags}}<a href="https://github.com/{{$.Repo}}/releases/tag/{{.}}"><code>{{.}}</code></a> {{end}}on <a href="https://github.com/{{$.Repo}}/commit/{{.Commit}}"><code>{{short .Commit}}</code></a>{{end}}{{if .Note}} {{.Note}}{{end}}{{if .Log}} (<a href="/runs/{{$.ID}}/files/tag-next.log">log</a>){{end}}</p>{{end}}
{{if .Tags}}<p>Tags {{range .Tags}}<a href="https://github.com/{{$.Repo}}/releases/tag/{{.}}"><code>{{.}}</code></a> {{end}}</p>{{end}}
{{with .Release}}<h2>Release {{.Tag}}</h2>
<p>This commit is a release. It ships everything since {{if .Prev}}<a href="https://github.com/{{$.Repo}}/releases/tag/{{.Prev}}"><code>{{.Prev}}</code></a>{{else}}the start of the history{{end}}:
{{len .PRs}} PR{{if ne (len .PRs) 1}}s{{end}} and {{len .Direct}} direct commit{{if ne (len .Direct) 1}}s{{end}}. Each PR's own local run checked its head before the merge. This run checks them together.</p>
<table><tr><th>PR</th><th>Title</th><th>Head</th><th>Local run</th></tr>
{{range .PRs}}<tr><td><a href="https://github.com/{{$.Repo}}/pull/{{.Number}}">#{{.Number}}</a></td><td>{{.Title}}</td><td><code>{{short .Head}}</code></td>
<td>{{if .RunID}}<a href="/runs/{{.RunID}}">#{{.RunID}}</a> <span class="{{.State}}">{{.State}}</span>{{else}}none{{end}}</td></tr>
{{else}}<tr><td colspan="4">No PRs.</td></tr>{{end}}</table>
{{if .Direct}}<p>Direct commits:</p><ul>{{range .Direct}}<li><code>{{.}}</code></li>{{end}}</ul>{{end}}
{{end}}
<div id="timeline-wrap" hidden><h2>Timeline</h2><div id="timeline"></div></div>
<h2>Steps</h2>
<table id="steps"><tr><th>Step</th><th>Result</th><th>Details</th><th>Median</th><th>Log</th></tr>
{{range .Steps}}<tr><td><a href="#{{.Name}}">{{.Name}}</a></td>
<td class="{{if .Running}}running{{else if .Passed}}passed{{else}}failed{{end}}">{{if .Running}}running{{else if .Passed}}pass{{else}}FAIL{{end}}</td><td>{{.Details}}</td>
<td class="median">{{if .MedianOf}}{{ms .MedianMS}} of {{.MedianOf}}{{end}}</td>
<td>{{if .Log}}<a href="/runs/{{$.ID}}/files/{{.Log}}">{{.Log}}</a>{{end}}</td></tr>
{{else}}<tr><td colspan="5">No steps yet. A step is a <code>ci: &lt;step&gt; pass|FAIL, &lt;details&gt;</code> line.</td></tr>{{end}}
</table>
<h2>GitHub checks</h2>
<p>GitHub's own results for this commit. A release's heavy jobs (CodeQL, images, docs, conformance) run on its tag and show here once the release is published.</p>
<table>{{range .Shown}}<tr><td>{{if .URL}}<a href="{{.URL}}">{{.Name}}</a>{{else}}{{.Name}}{{end}}</td><td class="check-{{.State}}">{{.State}}</td></tr>
{{else}}<tr><td>None{{if .Skipped}} besides the skipped ones{{end}}.</td></tr>{{end}}</table>
{{if .Skipped}}<p class="check-skipped">{{.Skipped}} skipped, such as test jobs that skip in local mode.</p>{{end}}
<h2>Heavy checks</h2>
{{if ne .Kind "heavy"}}<p>Here: <button id="heavy-local">Run heavy here</button> runs <code>make ci-heavy</code> on this commit on this machine and posts <code>ci/local-heavy</code>.
A release's <code>local-heavy-gate</code> job skips GitHub's heavy jobs when that's green. <span id="heavy-local-result"></span></p>
{{range .Heavy}}<p>Heavy run <a href="/runs/{{.ID}}">#{{.ID}}</a> <span class="{{.State}}">{{.State}}</span></p>{{end}}{{end}}
<p>On GitHub:</p>
<div id="heavy"><p>Reading the release workflows…</p></div>
<h2>Artifacts</h2>
<ul id="files">{{range .Files}}<li><a href="/runs/{{$.ID}}/files/{{.Path}}">{{.Path}}</a> ({{.Size}} bytes)</li>
{{else}}<li>None. make writes them to <code>$LOCAL_CI_ARTIFACTS</code>.</li>{{end}}</ul>
</section>
<section id="pane-output" hidden><h2>Run output</h2>
<p class="note">What the run printed outside its steps' own logs: the commit, the step lines, the summary and the verdict, and any setup failure.</p>
<pre id="log"></pre></section>
<section id="pane-step" hidden><div class="pane-head"><h2 id="step-name"></h2> <span id="step-details"></span> <a id="step-raw">raw</a></div>
<div id="step-log" class="logview"></div></section>
</main>
</div>
<script>{{runJS}}</script></body></html>`))

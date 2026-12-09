package serve

import (
	"bufio"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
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
//
// It answers only requests addressed to a loopback name (see allowedHosts), so a web page can't
// reach it by pointing its own domain at 127.0.0.1. /enqueue also requires a JSON Content-Type,
// which a browser can't send to another origin without asking first.
func Handler(q *Queue) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("POST /enqueue", func(w http.ResponseWriter, r *http.Request) {
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		var req Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		// The queue outlives the request, so the job doesn't take the request's context.
		j, err := q.Enqueue(q.ctx(), req)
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
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		listPage.Execute(w, q.Jobs())
	})
	mux.HandleFunc("GET /runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		runPage.Execute(w, j)
	})
	mux.HandleFunc("GET /runs/{id}/log", func(w http.ResponseWriter, r *http.Request) {
		j, ok := jobFor(q, w, r)
		if !ok {
			return
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			followLog(q, j.ID, w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		http.ServeFile(w, r, j.Log)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !allowedHosts[strings.ToLower(strings.Trim(host, "[]"))] {
			http.Error(w, "local-ci-serve answers only 127.0.0.1, localhost, localci and local-ci", http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// allowedHosts are the names the daemon answers to. localci and local-ci need an /etc/hosts line.
var allowedHosts = map[string]bool{"127.0.0.1": true, "::1": true, "localhost": true, "localci": true, "local-ci": true}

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

// followLog sends the log line by line as server-sent events, then a "done" event once the job
// has finished and every line is sent.
func followLog(q *Queue, id int, w http.ResponseWriter, r *http.Request) {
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
		j, _ := q.Job(id)
		done := j.Done()
		if f == nil {
			if f, _ = os.Open(j.Log); f != nil {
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
			fmt.Fprintf(w, "event: done\ndata: %s\n\n", j.State)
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
	"ago": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return time.Since(t).Truncate(time.Second).String() + " ago"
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

const style = `<style>
body{font:14px system-ui,sans-serif;margin:2rem;color:#222}
table{border-collapse:collapse}td,th{padding:.3rem .8rem;text-align:left;border-bottom:1px solid #ddd}
code,pre{font:12px ui-monospace,monospace}pre{background:#f6f6f6;padding:1rem;overflow:auto;max-height:75vh}
.passed{color:#176f2c}.failed,.error{color:#b42318}.running,.queued,.waiting{color:#8a6100}.superseded{color:#777}
</style>`

var listPage = template.Must(template.New("list").Funcs(funcs).Parse(`<!DOCTYPE html>
<html><head><title>local-ci serve</title><meta http-equiv="refresh" content="3">` + style + `</head><body>
<h1>local-ci serve</h1>
<table><tr><th>#</th><th>Repo</th><th>Branch</th><th>Commit</th><th>State</th><th>Queued</th><th>Took</th></tr>
{{range .}}<tr><td><a href="/runs/{{.ID}}">{{.ID}}</a></td><td>{{.Repo}}</td><td>{{.Branch}}</td>
<td><a href="https://github.com/{{.Repo}}/commit/{{.SHA}}"><code>{{short .SHA}}</code></a></td>
<td class="{{.State}}">{{.State}}</td><td>{{ago .Enqueued}}</td><td>{{took .}}</td></tr>
{{else}}<tr><td colspan="7">No runs yet.</td></tr>{{end}}
</table></body></html>`))

var runPage = template.Must(template.New("run").Funcs(funcs).Parse(`<!DOCTYPE html>
<html><head><title>#{{.ID}} {{.Repo}} {{short .SHA}}</title>` + style + `</head><body>
<p><a href="/">All runs</a></p>
<h1>#{{.ID}} {{.Repo}} <code>{{short .SHA}}</code></h1>
<p>Branch <code>{{.Branch}}</code>, <span id="state" class="{{.State}}">{{.State}}</span>
{{if .SupersededBy}}by <code>{{short .SupersededBy}}</code>{{end}} {{if .Err}}: {{.Err}}{{end}}</p>
<pre id="log"></pre>
<script>
const log = document.getElementById("log"), state = document.getElementById("state");
const es = new EventSource("/runs/{{.ID}}/log");
es.onmessage = e => { log.textContent += e.data + "\n"; log.scrollTop = log.scrollHeight; };
es.addEventListener("done", e => { state.textContent = e.data; state.className = e.data; es.close(); });
</script></body></html>`))

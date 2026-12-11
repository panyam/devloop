package devci

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// appSetup runs GitHub's App manifest flow: the setup page posts a prefilled App to GitHub, the
// owner confirms there, and GitHub redirects back with a one-time code. The daemon exchanges the
// code for the App's ID and private key, saves them under <root>/app, and starts using the App.
type appSetup struct {
	q      *Queue
	mu     sync.Mutex
	states map[string]bool // issued, not yet used; guards the callback against forged codes
}

func (s *appSetup) dir() string { return filepath.Join(s.q.opts.Root, "app") }

func (s *appSetup) page(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 16)
	rand.Read(b)
	state := hex.EncodeToString(b)
	s.mu.Lock()
	if s.states == nil {
		s.states = map[string]bool{}
	}
	s.states[state] = true
	s.mu.Unlock()
	manifest, _ := json.Marshal(map[string]any{
		"name":                "local-ci " + s.q.opts.Host,
		"url":                 "https://github.com/panyam/ci-actions",
		"redirect_url":        strings.TrimRight(s.q.opts.URL, "/") + "/setup/github-app/callback",
		"public":              false,
		"default_permissions": appPermissions,
		"default_events":      []string{},
	})
	var current map[string]any
	if b, err := os.ReadFile(filepath.Join(s.dir(), appJSON)); err == nil {
		json.Unmarshal(b, &current)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	setupPage.Execute(w, map[string]any{"State": state, "Manifest": string(manifest), "Current": current})
}

func (s *appSetup) callback(w http.ResponseWriter, r *http.Request) {
	code, state := r.URL.Query().Get("code"), r.URL.Query().Get("state")
	s.mu.Lock()
	ok := s.states[state]
	delete(s.states, state)
	s.mu.Unlock()
	if !ok || code == "" {
		http.Error(w, "this callback doesn't match a setup started here; start again at /setup/github-app", http.StatusBadRequest)
		return
	}
	var conv struct {
		ID      int64  `json:"id"`
		Slug    string `json:"slug"`
		HTMLURL string `json:"html_url"`
		PEM     string `json:"pem"`
	}
	// The conversion needs no auth: the code is the credential, once, for an hour.
	if err := (&App{API: s.q.opts.GitHubAPI}).call("", "POST", "/app-manifests/"+code+"/conversions", nil, &conv); err != nil {
		http.Error(w, "GitHub didn't create the App: "+err.Error(), http.StatusBadGateway)
		return
	}
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	meta, _ := json.MarshalIndent(map[string]any{"id": conv.ID, "slug": conv.Slug, "html_url": conv.HTMLURL}, "", "  ")
	if err := os.WriteFile(filepath.Join(s.dir(), appKey), []byte(conv.PEM), 0o600); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.WriteFile(filepath.Join(s.dir(), appJSON), meta, 0o600); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	app, err := LoadApp(s.dir())
	if err != nil {
		http.Error(w, "saved the App, but couldn't read it back: "+err.Error(), http.StatusInternalServerError)
		return
	}
	app.API = s.q.opts.GitHubAPI
	s.q.SetApp(app)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	setupDone.Execute(w, conv)
}

var setupPage = template.Must(template.New("setup").Parse(`<!DOCTYPE html>
<html><head><title>GitHub App for local-ci</title>` + style + `</head><body>
<p><a href="/">All runs</a></p>
<h1>GitHub App for check runs</h1>
{{with .Current}}<p>This daemon posts check runs as <a href="{{.html_url}}">{{.slug}}</a>. <a href="{{.html_url}}/installations/new">Install it on more repos</a>.</p>{{end}}
<p>GitHub's Checks API takes only an App's token, so the daemon needs an App to post check runs:
a step table, failed steps' logs and annotations on a PR, next to the ci/local status.</p>
<p>The button asks GitHub to create a private App that can write check runs and read commits,
pull requests, issues, statuses and Actions variables, with no webhook. The daemon reads GitHub
with the App's token where the App is installed, so its polling doesn't use up your own rate
limit. GitHub sends you back here, and the daemon saves the App's ID and private key under
its root with mode 0600. Then install the App on the repos it should post to.</p>
<form action="https://github.com/settings/apps/new?state={{.State}}" method="post">
<input type="hidden" name="manifest" value="{{.Manifest}}">
<button type="submit">Create the App on GitHub</button>
</form></body></html>`))

var setupDone = template.Must(template.New("done").Parse(`<!DOCTYPE html>
<html><head><title>GitHub App created</title>` + style + `</head><body>
<h1>Created {{.Slug}}</h1>
<p>The daemon posts check runs as it from the next run on. Now
<a href="{{.HTMLURL}}/installations/new">install it on the repos</a> it should post to.</p>
<p><a href="/">All runs</a></p></body></html>`))

// appPermissions are the App's: checks: write for check runs, and read access to what the daemon
// polls, so those reads draw on the App's rate limit instead of the user's (see GH.api).
var appPermissions = map[string]string{
	"checks":            "write",
	"metadata":          "read",
	"contents":          "read",
	"pull_requests":     "read",
	"issues":            "read",
	"statuses":          "read",
	"actions_variables": "read",
}

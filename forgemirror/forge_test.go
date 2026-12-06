package forgemirror

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI answers each "METHOD /path" from routes and records every
// request with its JSON body and auth header.
type fakeAPI struct {
	mu     sync.Mutex
	routes map[string]route
	got    []request
}

type route struct {
	code int
	body string
}

type request struct {
	key, auth string
	body      map[string]any
}

func newFakeAPI(t *testing.T, routes map[string]route) (*fakeAPI, *httptest.Server) {
	f := &fakeAPI{routes: routes}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.RequestURI()
		var body map[string]any
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, &body)
		auth := r.Header.Get("PRIVATE-TOKEN")
		if auth == "" {
			auth = r.Header.Get("Authorization")
		}
		f.mu.Lock()
		f.got = append(f.got, request{key, auth, body})
		f.mu.Unlock()
		rt, ok := routes[key]
		if !ok {
			rt = route{404, `{"message":"404 Not Found"}`}
		}
		w.WriteHeader(rt.code)
		io.WriteString(w, rt.body)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeAPI) find(key string) *request {
	for i := range f.got {
		if f.got[i].key == key {
			return &f.got[i]
		}
	}
	return nil
}

func gitlabFor(srv *httptest.Server) Forge {
	return NewForge(&Target{Forge: "gitlab", User: "panyam", API: srv.URL, token: "glpat-x"})
}

func forgejoFor(srv *httptest.Server) Forge {
	return NewForge(&Target{Forge: "forgejo", User: "panyam", API: srv.URL, token: "cb-x"})
}

func TestGitLabGet(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{
		"GET /projects/panyam%2Fpub":  {200, `{"visibility":"public"}`},
		"GET /projects/panyam%2Fpriv": {200, `{"visibility":"private"}`},
	})
	g := gitlabFor(srv)
	if m, err := g.Get("panyam", "pub"); err != nil || m.Private {
		t.Errorf("pub: %v %v", m, err)
	}
	if m, err := g.Get("panyam", "priv"); err != nil || !m.Private {
		t.Errorf("priv: %v %v", m, err)
	}
	if _, err := g.Get("panyam", "none"); err != ErrNotFound {
		t.Errorf("missing project: %v, want ErrNotFound", err)
	}
	if api.got[0].auth != "glpat-x" {
		t.Errorf("PRIVATE-TOKEN = %q", api.got[0].auth)
	}
}

func TestGitLabCreate(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{
		"POST /projects":            {201, `{}`},
		"GET /namespaces/turnforge": {404, `{}`},
		"POST /groups":              {201, `{"id":42}`},
	})
	g := gitlabFor(srv)
	if err := g.Create("panyam", "app", true, "Mirror of x", "https://github.com/panyam/app"); err != nil {
		t.Fatal(err)
	}
	b := api.find("POST /projects").body
	for k, want := range map[string]any{"name": "app", "path": "app", "visibility": "private", "description": "Mirror of x",
		"issues_access_level": "disabled", "merge_requests_access_level": "disabled", "wiki_access_level": "disabled"} {
		if b[k] != want {
			t.Errorf("project %s = %v, want %v", k, b[k], want)
		}
	}
	if _, ok := b["namespace_id"]; ok {
		t.Error("a repo of the token's user got a namespace_id")
	}

	api.got = nil
	if err := g.Create("turnforge", "engine", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if grp := api.find("POST /groups"); grp == nil || grp.body["path"] != "turnforge" || grp.body["visibility"] != "public" {
		t.Errorf("group request = %+v", grp)
	}
	if id := api.find("POST /projects").body["namespace_id"]; id != float64(42) {
		t.Errorf("namespace_id = %v, want 42", id)
	}
}

func TestGitLabCreateReportsMessage(t *testing.T) {
	_, srv := newFakeAPI(t, map[string]route{"POST /projects": {400, `{"message":{"name":["has already been taken"]}}`}})
	err := gitlabFor(srv).Create("panyam", "app", false, "", "")
	if err == nil || !strings.Contains(err.Error(), "has already been taken") {
		t.Errorf("err = %v", err)
	}
}

func TestGitLabUnprotectAndDelete(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{
		"GET /projects/panyam%2Fapp/protected_branches?per_page=100":     {200, `[{"name":"main"},{"name":"release/*"}]`},
		"DELETE /projects/panyam%2Fapp/protected_branches/main":          {204, ``},
		"DELETE /projects/panyam%2Fapp/protected_branches/release%2F%2A": {204, ``},
		"DELETE /projects/panyam%2Fapp":                                  {202, `{}`},
	})
	g := gitlabFor(srv)
	if err := g.Unprotect("panyam", "app"); err != nil {
		t.Fatal(err)
	}
	if api.find("DELETE /projects/panyam%2Fapp/protected_branches/main") == nil ||
		api.find("DELETE /projects/panyam%2Fapp/protected_branches/release%2F%2A") == nil {
		t.Errorf("unprotect requests: %+v", api.got)
	}
	if err := g.Delete("panyam", "app"); err != nil {
		t.Errorf("202 is a scheduled deletion: %v", err)
	}
	if err := g.Delete("panyam", "gone"); err != nil {
		t.Errorf("404 means already deleted: %v", err)
	}
}

func TestGitLabSetPrivate(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{"PUT /projects/panyam%2Fapp": {200, `{}`}})
	if err := gitlabFor(srv).SetPrivate("panyam", "app", true); err != nil {
		t.Fatal(err)
	}
	if v := api.find("PUT /projects/panyam%2Fapp").body["visibility"]; v != "private" {
		t.Errorf("visibility = %v", v)
	}
}

func TestGitLabDefaultBranch(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{
		"GET /projects/panyam%2Fapp":   {200, `{"visibility":"public","default_branch":"dependabot/x"}`},
		"GET /projects/panyam%2Fempty": {200, `{"visibility":"public","default_branch":null}`},
		"PUT /projects/panyam%2Fapp":   {200, `{}`},
	})
	g := gitlabFor(srv)
	if m, err := g.Get("panyam", "app"); err != nil || m.DefaultBranch != "dependabot/x" {
		t.Errorf("get: %+v %v", m, err)
	}
	if m, err := g.Get("panyam", "empty"); err != nil || m.DefaultBranch != "" {
		t.Errorf("empty project: %+v %v", m, err)
	}
	if err := g.SetDefaultBranch("panyam", "app", "main"); err != nil {
		t.Fatal(err)
	}
	if b := api.find("PUT /projects/panyam%2Fapp").body; b["default_branch"] != "main" || len(b) != 1 {
		t.Errorf("PUT body = %v", b)
	}
}

func TestForgejoDefaultBranch(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{
		"GET /repos/panyam/app":   {200, `{"default_branch":"gh-pages","empty":false}`},
		"GET /repos/panyam/new":   {200, `{"default_branch":"main","empty":true}`},
		"PATCH /repos/panyam/app": {200, `{}`},
	})
	f := forgejoFor(srv)
	if m, err := f.Get("panyam", "app"); err != nil || m.DefaultBranch != "gh-pages" {
		t.Errorf("get: %+v %v", m, err)
	}
	if m, err := f.Get("panyam", "new"); err != nil || m.DefaultBranch != "" {
		t.Errorf("an empty repo has no default branch yet: %+v %v", m, err)
	}
	if err := f.SetDefaultBranch("panyam", "app", "master"); err != nil {
		t.Fatal(err)
	}
	if b := api.find("PATCH /repos/panyam/app").body; b["default_branch"] != "master" || len(b) != 1 {
		t.Errorf("PATCH body = %v", b)
	}
}

func TestForgejoCreate(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{
		"POST /user/repos":              {201, `{}`},
		"PATCH /repos/panyam/app":       {200, `{}`},
		"GET /orgs/turnforge":           {404, `{}`},
		"POST /orgs":                    {201, `{}`},
		"POST /orgs/turnforge/repos":    {201, `{}`},
		"PATCH /repos/turnforge/engine": {200, `{}`},
	})
	f := forgejoFor(srv)
	if err := f.Create("panyam", "app", false, "Mirror of x", "https://github.com/panyam/app"); err != nil {
		t.Fatal(err)
	}
	if r := api.find("POST /user/repos"); r == nil || r.body["name"] != "app" || r.body["private"] != false || r.auth != "token cb-x" {
		t.Errorf("create = %+v", r)
	}
	p := api.find("PATCH /repos/panyam/app").body
	for k, want := range map[string]any{"website": "https://github.com/panyam/app", "has_issues": false, "has_pull_requests": false, "has_wiki": false} {
		if p[k] != want {
			t.Errorf("settings %s = %v, want %v", k, p[k], want)
		}
	}
	if err := f.Create("turnforge", "engine", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if o := api.find("POST /orgs"); o == nil || o.body["username"] != "turnforge" {
		t.Errorf("org request = %+v", o)
	}
	if api.find("POST /orgs/turnforge/repos") == nil {
		t.Error("the org's repo went elsewhere")
	}
}

func TestForgejoGetUnprotectDelete(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]route{
		"GET /repos/panyam/app":                            {200, `{"private":true}`},
		"GET /repos/panyam/app/branch_protections":         {200, `[{"rule_name":"main"}]`},
		"DELETE /repos/panyam/app/branch_protections/main": {204, ``},
		"DELETE /repos/panyam/app":                         {204, ``},
	})
	f := forgejoFor(srv)
	if m, err := f.Get("panyam", "app"); err != nil || !m.Private {
		t.Errorf("get: %v %v", m, err)
	}
	if _, err := f.Get("panyam", "none"); err != ErrNotFound {
		t.Errorf("missing repo: %v", err)
	}
	if err := f.Unprotect("panyam", "app"); err != nil || api.find("DELETE /repos/panyam/app/branch_protections/main") == nil {
		t.Errorf("unprotect: %v", err)
	}
	if err := f.Delete("panyam", "app"); err != nil {
		t.Error(err)
	}
	if err := f.Delete("panyam", "gone"); err != nil {
		t.Errorf("404 means already deleted: %v", err)
	}
}

func TestRetriesRateLimit(t *testing.T) {
	limited := 2
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if limited > 0 {
			limited--
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"visibility":"public"}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	g := gitlab{client{base: srv.URL, header: "PRIVATE-TOKEN", http: srv.Client(),
		wait: func(d time.Duration) { waits = append(waits, d) }}, "panyam"}
	if _, err := g.Get("panyam", "app"); err != nil {
		t.Fatalf("after two 429s: %v", err)
	}
	if len(waits) != 2 || waits[0] != 7*time.Second {
		t.Errorf("waits = %v, want two of 7s from Retry-After", waits)
	}

	limited = 100
	waits = nil
	if _, err := g.Get("panyam", "app"); err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Errorf("err = %v, want HTTP 429 after %d retries", err, retries)
	}
	if len(waits) != retries {
		t.Errorf("%d waits, want %d", len(waits), retries)
	}
}

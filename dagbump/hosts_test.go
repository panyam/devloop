package dagbump

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGhEnvPerHost(t *testing.T) {
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	hosts := map[string]HostConfig{
		"ghe.example.com": {TokenCmd: "echo x >> " + count + "; echo ent-token"},
		"github.com":      {TokenCmd: "echo gh-token"},
		"broken.example":  {TokenCmd: "echo leaked-secret; exit 3"},
	}
	resetHostTokens()
	for remote, want := range map[string]string{
		"ghe.example.com/acme/kit": "GH_ENTERPRISE_TOKEN=ent-token GH_HOST=ghe.example.com",
		"github.com/acme/kit":      "GH_TOKEN=gh-token",
		"gitlab.com/acme/kit":      "GLAB_NO_PROMPT=1",
	} {
		p := &Project{Name: "kit", Remote: remote, hosts: hosts}
		env, err := p.forgeEnv()
		must(t, err)
		if got := strings.Join(env, " "); got != want {
			t.Errorf("%s: env = %q, want %q", remote, got, want)
		}
	}
	p := &Project{Name: "kit", Remote: "ghe.example.com/acme/other", hosts: hosts}
	_, err := p.forgeEnv()
	must(t, err)
	if data, _ := os.ReadFile(count); string(data) != "x\n" {
		t.Errorf("token_cmd ran %d times for one host, want once", strings.Count(string(data), "x"))
	}
	p = &Project{Name: "kit", Remote: "broken.example/acme/kit", hosts: hosts}
	_, err = p.forgeEnv()
	if err == nil || !strings.Contains(err.Error(), "broken.example") || strings.Contains(err.Error(), "leaked-secret") {
		t.Errorf("err = %v, want the host named and no command output", err)
	}
}

func TestManifestValidatesHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.yml")
	must(t, os.WriteFile(path, []byte("hosts:\n  ghe.example.com: {}\nprojects: []\n"), 0o644))
	if _, err := LoadManifest(path); err == nil || !strings.Contains(err.Error(), "token_cmd or a forge") {
		t.Errorf("err = %v, want token_cmd or forge required", err)
	}
}

func TestReleasePassesHostTokenToGh(t *testing.T) {
	m, _, base, _ := applyFixture(t)
	bin := t.TempDir()
	log := filepath.Join(bin, "gh.log")
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho \"$GH_ENTERPRISE_TOKEN $GH_HOST $1 $2\" >> "+log+"\nexit 0\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	m.Hosts = map[string]HostConfig{"ghe.example.com": {TokenCmd: "echo ent-token"}}
	resetHostTokens()
	commitFile(t, base, RepoConfigFile, "publish: {github_release: true}\n")
	g, err := BuildGraph(m)
	must(t, err)
	u, err := g.Get("base")
	must(t, err)
	u.Project.Remote = "ghe.example.com/acme/base"
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "patch"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data, _ := os.ReadFile(log)
	if !strings.Contains(string(data), "ent-token ghe.example.com release ") {
		t.Errorf("gh calls:\n%s", data)
	}
	if strings.Contains(out.String(), "ent-token") {
		t.Errorf("the token shows in the release output:\n%s", out)
	}
}

func authProxy(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if u, p, ok := req.BasicAuth(); !ok || u != "bot" || p != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"Version":"v"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GOPROXY", srv.URL)
	t.Setenv("GOPRIVATE", "")
	t.Setenv("GONOPROXY", "")
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestProxyWaitUsesNetrc(t *testing.T) {
	hostPort := authProxy(t)
	host, _, _ := strings.Cut(hostPort, ":")
	netrc := filepath.Join(t.TempDir(), "netrc")
	must(t, os.WriteFile(netrc, []byte("machine other.example login x password y\nmachine "+host+"\n  login bot\n  password pw\n"), 0o600))
	t.Setenv("NETRC", netrc)
	out := &bytes.Buffer{}
	if err := waitProxy([]string{"example.com/kit@v0.2.0"}, &Runner{Out: out}, 5*time.Second); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestProxyWaitFailsFastOnAuth(t *testing.T) {
	authProxy(t)
	t.Setenv("NETRC", filepath.Join(t.TempDir(), "none"))
	start := time.Now()
	err := waitProxy([]string{"example.com/kit@v0.2.0"}, &Runner{Out: &bytes.Buffer{}}, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "netrc") {
		t.Fatalf("err = %v, want a 401 that points at netrc", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("waited %s on a 401", time.Since(start))
	}
}

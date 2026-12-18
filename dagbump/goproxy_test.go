package dagbump

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProxy answers 404 for the first misses requests of each path, then 200.
func fakeProxy(t *testing.T, misses int) (*sync.Map, func() []string) {
	t.Helper()
	var hits sync.Map
	var mu sync.Mutex
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		order = append(order, req.URL.Path)
		mu.Unlock()
		n, _ := hits.LoadOrStore(req.URL.Path, new(int))
		*n.(*int)++
		if *n.(*int) <= misses {
			http.NotFound(w, req)
			return
		}
		w.Write([]byte(`{"Version":"v"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GOPROXY", srv.URL+",direct")
	t.Setenv("GOPRIVATE", "")
	t.Setenv("GONOPROXY", "")
	old := proxyPollInterval
	proxyPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { proxyPollInterval = old })
	return &hits, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, order...) }
}

func TestWaitProxyPollsUntilServed(t *testing.T) {
	hits, _ := fakeProxy(t, 2)
	out := &strings.Builder{}
	must(t, waitProxy([]string{"example.com/Kit@v0.2.0"}, &Runner{Out: out}, time.Second))
	n, ok := hits.Load("/example.com/!kit/@v/v0.2.0.info")
	if !ok || *n.(*int) != 3 {
		t.Fatalf("requests = %v, want 3 to the escaped path\n%s", n, out)
	}
}

func TestWaitProxyTimesOut(t *testing.T) {
	fakeProxy(t, 1000)
	err := waitProxy([]string{"example.com/kit@v0.2.0"}, &Runner{Out: &strings.Builder{}}, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "example.com/kit@v0.2.0") {
		t.Fatalf("err = %v", err)
	}
}

func TestWaitProxySkipsPrivateAndDirect(t *testing.T) {
	_, order := fakeProxy(t, 0)
	t.Setenv("GOPRIVATE", "example.com/secret")
	must(t, waitProxy([]string{"example.com/secret/kit@v0.2.0"}, &Runner{Out: &strings.Builder{}}, time.Second))
	t.Setenv("GOPROXY", "direct")
	must(t, waitProxy([]string{"example.com/kit@v0.2.0"}, &Runner{Out: &strings.Builder{}}, time.Second))
	if got := order(); len(got) != 0 {
		t.Fatalf("requests = %v, want none", got)
	}
}

func TestApplyWaitsForProxy(t *testing.T) {
	m, _, _, _ := applyFixture(t)
	_, order := fakeProxy(t, 1)
	pf, _ := writePlan(t, m, "base")
	for _, pu := range pf.Units {
		pu.Bump, pu.Notes = "minor", "notes\n"
	}
	out := &strings.Builder{}
	if err := Apply(m, pf, ApplyOptions{Out: out, ProxyWait: 5 * time.Second}); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	got := strings.Join(order(), " ")
	if want := "/example.com/base/@v/v0.2.0.info /example.com/base/@v/v0.2.0.info /example.com/mid/@v/v0.2.0.info /example.com/mid/@v/v0.2.0.info"; got != want {
		t.Fatalf("proxy requests:\n%s\nwant\n%s", got, want)
	}
}

func TestMakeReleaseWaitsForProxy(t *testing.T) {
	root := t.TempDir()
	dir := repo(t, root, "mk", map[string]string{
		"go.mod":     gomod("example.com/mk"),
		"mk.go":      "package mk\n",
		"sub/go.mod": gomod("example.com/mk/sub"),
		"sub/sub.go": "package sub\n",
		"Makefile":   "tag:\n\tgit tag -a $(V) -m $(V) && git tag -a sub/$(V) -m $(V)\n",
	}, "v0.1.0", "sub/v0.1.0")
	commitFile(t, dir, "more.go", "package mk\n")
	m := manifestFor(t, root)
	bare := filepath.Join(root, "remotes", "mk.git")
	sh(t, root, "git init -q --bare -b main "+bare)
	sh(t, dir, "git remote set-url origin "+bare+" && git push -q origin main --tags && git fetch -q origin && git remote set-head origin main")
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, order := fakeProxy(t, 1)

	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("mk")
	out := &strings.Builder{}
	if _, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor", ProxyWait: 5 * time.Second}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "make tag") {
		t.Fatalf("not the make path:\n%s", out)
	}
	got := strings.Join(order(), " ")
	if want := "/example.com/mk/@v/v0.2.0.info /example.com/mk/@v/v0.2.0.info /example.com/mk/sub/@v/v0.2.0.info /example.com/mk/sub/@v/v0.2.0.info"; got != want {
		t.Fatalf("proxy requests:\n%s\nwant\n%s", got, want)
	}
}

func TestWaitProxyWarmsOneAtATime(t *testing.T) {
	_, order := fakeProxy(t, 2)
	must(t, waitProxy([]string{"example.com/a@v0.2.0", "example.com/b@v0.2.0"}, &Runner{Out: &strings.Builder{}}, 5*time.Second))
	a, b := "/example.com/a/@v/v0.2.0.info", "/example.com/b/@v/v0.2.0.info"
	if got, want := strings.Join(order(), " "), strings.Join([]string{a, a, a, b, b, b}, " "); got != want {
		t.Fatalf("proxy requests:\n%s\nwant\n%s", got, want)
	}
}

func TestProxyBackoff(t *testing.T) {
	var got []time.Duration
	for d := 15 * time.Second; len(got) < 4; d = proxyBackoff(d) {
		got = append(got, d)
	}
	want := []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, time.Minute}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("intervals = %v, want %v", got, want)
	}
}

func TestProxyOrder(t *testing.T) {
	root := &GoModule{Path: "example.com/r", Dir: ".", Requires: map[string]string{}}
	sub := &GoModule{Path: "example.com/r/sub", Dir: "sub", Requires: map[string]string{"example.com/r": "v0.1.0"}}
	a := &GoModule{Path: "example.com/r/a", Dir: "a", Requires: map[string]string{"example.com/r/sub": "v0.1.0"}}
	b := &GoModule{Path: "example.com/r/b", Dir: "b", Requires: map[string]string{"example.com/other": "v1.0.0"}}
	got := strings.Join(proxyMods([]*GoModule{sub, a, b, root}, "v0.2.0"), " ")
	if want := "example.com/r@v0.2.0 example.com/r/b@v0.2.0 example.com/r/sub@v0.2.0 example.com/r/a@v0.2.0"; got != want {
		t.Fatalf("order:\n%s\nwant\n%s", got, want)
	}
}

// proxyThenGh fakes the proxy and gh and returns one event list holding
// both, in the order they happened: proxy paths, and "gh <args>" lines.
func proxyThenGh(t *testing.T, misses int) func() []string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "gh.log")
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho \"gh $*\" >> "+log+"\n[ \"$1 $2\" = \"release view\" ] && exit 1\nexit 0\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var mu sync.Mutex
	var events []string
	seen := 0
	syncGh := func() {
		data, _ := os.ReadFile(log)
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		for ; seen < len(lines) && lines[seen] != ""; seen++ {
			if strings.HasPrefix(lines[seen], "gh release create") {
				events = append(events, "gh release create")
			}
		}
	}
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		syncGh()
		events = append(events, req.URL.Path)
		hits[req.URL.Path]++
		if hits[req.URL.Path] <= misses {
			http.NotFound(w, req)
			return
		}
		w.Write([]byte(`{"Version":"v"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GOPROXY", srv.URL+",direct")
	t.Setenv("GOPRIVATE", "")
	t.Setenv("GONOPROXY", "")
	old := proxyPollInterval
	proxyPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { proxyPollInterval = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		syncGh()
		return append([]string{}, events...)
	}
}

func TestReleaseGitHubReleaseAfterProxy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"native", map[string]string{RepoConfigFile: "modules: [., sub]\nnpm: []\n"}},
		{"make", map[string]string{"Makefile": "tag:\n\tgit tag -a $(V) -m $(V) && git tag -a sub/$(V) -m $(V)\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, timeout := range []bool{false, true} {
				dir, g := proxyReleaseRepo(t, tc.files)
				misses, wait := 1, 5*time.Second
				if timeout {
					misses, wait = 1000, 50*time.Millisecond
				}
				events := proxyThenGh(t, misses)
				u, _ := g.Get("mk")
				out := &strings.Builder{}
				_, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor", ProxyWait: wait})
				got := strings.Join(events(), " ")
				if timeout {
					if err == nil || !strings.Contains(err.Error(), "still does not serve") {
						t.Fatalf("timeout err = %v\n%s", err, out)
					}
					if !strings.HasSuffix(got, "gh release create") {
						t.Fatalf("after a proxy timeout the release must still be created, last:\n%s", got)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				root, sub := "/example.com/mk/@v/v0.2.0.info", "/example.com/mk/sub/@v/v0.2.0.info"
				if want := strings.Join([]string{root, root, sub, sub, "gh release create"}, " "); got != want {
					t.Fatalf("events in %s:\n%s\nwant\n%s", dir, got, want)
				}
			}
		})
	}
}

// proxyReleaseRepo builds repo mk with modules . and sub (sub requires the
// root), plus extra files, pushed to a bare remote.
func proxyReleaseRepo(t *testing.T, extra map[string]string) (string, *Graph) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":     gomod("example.com/mk"),
		"mk.go":      "package mk\n",
		"sub/go.mod": gomod("example.com/mk/sub", "example.com/mk v0.1.0") + "\nreplace example.com/mk => ../\n",
		"sub/sub.go": "package sub\n\nimport _ \"example.com/mk\"\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	dir := repo(t, root, "mk", files, "v0.1.0", "sub/v0.1.0")
	commitFile(t, dir, "more.go", "package mk\n")
	m := manifestFor(t, root)
	bare := filepath.Join(root, "remotes", "mk.git")
	sh(t, root, "git init -q --bare -b main "+bare)
	sh(t, dir, "git remote set-url origin "+bare+" && git push -q origin main --tags && git fetch -q origin && git remote set-head origin main")
	g, err := BuildGraph(m)
	must(t, err)
	return dir, g
}

// declaire is private, so proxy.golang.org never serves it, and the wait
// can only time out. A forge that says private skips it, with a warning
// until GOPRIVATE covers the module.
func TestWaitProxySkipsARepoTheForgeCallsPrivate(t *testing.T) {
	fakeProxy(t, 1000)
	p := &Project{Name: "declaire", Remote: "github.com/acme/declaire", Dir: t.TempDir()}
	mods := []string{"github.com/acme/declaire@v0.2.2"}
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	gh := func(visibility string) {
		must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho "+visibility+"\n"), 0o755))
	}

	gh("PUBLIC")
	if err := waitProxyFor(p, mods, &Runner{Out: &strings.Builder{}}, 200*time.Millisecond); err == nil {
		t.Fatal("a public repo the proxy never serves: no error, want a timeout")
	}

	gh("PRIVATE")
	out := &strings.Builder{}
	if err := waitProxyFor(p, mods, &Runner{Out: out}, 200*time.Millisecond); err != nil {
		t.Fatalf("a private repo: %v", err)
	}
	if !strings.Contains(out.String(), "Add github.com/acme/declaire to GOPRIVATE") {
		t.Errorf("no GOPRIVATE warning:\n%s", out)
	}

	t.Setenv("GOPRIVATE", "github.com/acme/*")
	out.Reset()
	if err := waitProxyFor(p, mods, &Runner{Out: out}, 200*time.Millisecond); err != nil || out.Len() != 0 {
		t.Errorf("a private repo GOPRIVATE covers: err %v, said %q; want nothing", err, out)
	}
}

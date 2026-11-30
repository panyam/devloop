package dagbump

import (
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
	if want := "/example.com/mk/sub/@v/v0.2.0.info /example.com/mk/@v/v0.2.0.info /example.com/mk/sub/@v/v0.2.0.info /example.com/mk/@v/v0.2.0.info"; got != want {
		t.Fatalf("proxy requests:\n%s\nwant\n%s", got, want)
	}
}

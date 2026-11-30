package dagbump

import (
	"net/http"
	"net/http/httptest"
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

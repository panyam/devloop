package dagbump

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/module"
)

var (
	proxyPollInterval = 15 * time.Second
	proxyMaxInterval  = time.Minute
)

// waitProxyFor is waitProxy for the modules of p, which it skips when p's
// forge calls the repo private: a public proxy never serves it, so the wait
// would only time out (declaire, issue 143). Unless the user's GOPRIVATE or
// GONOPROXY covers the modules, it warns, since dependents' go get then
// asks the proxy and fails too.
func waitProxyFor(p *Project, mods []string, r *Runner, wait time.Duration) error {
	if wait <= 0 || len(mods) == 0 || r.DryRun {
		return waitProxy(mods, r, wait)
	}
	if private, err := forgeFor(p).Private(p); err != nil || !private {
		return waitProxy(mods, r, wait)
	}
	path, _, _ := strings.Cut(mods[0], "@")
	if env, err := run(os.TempDir(), nil, "go", "env", "GONOPROXY", "GOPRIVATE"); err == nil &&
		module.MatchPrefixPatterns(strings.ReplaceAll(env, "\n", ","), path) {
		return nil
	}
	r.Note("warning: %s is private, so the Go proxy can't serve it; skipping the proxy wait. Add %s to GOPRIVATE, or a dependent's go get asks the proxy and fails", p.Name, path)
	return nil
}

// waitProxy asks the user's Go module proxy for each module@version in turn
// and moves to the next only once the proxy serves the current one's .info
// file. A dependent's CI that fetches a fresh tag before the proxy has seen
// it gets a 404 that the proxy then caches for hours, so a release waits
// here before its dependents move. One module at a time keeps a single
// proxy fetch of the repo in flight: a burst of first requests makes the
// proxy fetch the repo once per module, GitHub can refuse one of them, and
// the proxy caches that failure for the one module (issue 47). Callers pass
// the modules in proxyOrder. The wait between polls of a module starts at
// proxyPollInterval and doubles up to proxyMaxInterval; wait bounds the
// whole call. It reads the user's own GOPROXY and GOPRIVATE/GONOPROXY, not
// the GOPRIVATE dagbump sets for its steps. A first proxy entry of direct or
// off, or a private module, needs no wait.
func waitProxy(mods []string, r *Runner, wait time.Duration) error {
	if wait <= 0 || len(mods) == 0 {
		return nil
	}
	if r.DryRun {
		r.Note("wait for the Go proxy to serve, one at a time: %s", strings.Join(mods, " "))
		return nil
	}
	env, err := run(os.TempDir(), nil, "go", "env", "GOPROXY", "GONOPROXY", "GOPRIVATE")
	if err != nil {
		return err
	}
	lines := strings.Split(env+"\n\n", "\n")
	proxy := strings.TrimRight(strings.FieldsFunc(lines[0]+",", func(c rune) bool { return c == ',' || c == '|' })[0], "/")
	if proxy == "" || proxy == "direct" || proxy == "off" {
		return nil
	}
	noProxy := strings.Join([]string{lines[1], lines[2]}, ",")
	var pending, urls []string
	for _, mv := range mods {
		path, v, _ := strings.Cut(mv, "@")
		if module.MatchPrefixPatterns(noProxy, path) {
			continue
		}
		ep, err := module.EscapePath(path)
		if err != nil {
			return err
		}
		ev, err := module.EscapeVersion(v)
		if err != nil {
			return err
		}
		pending = append(pending, mv)
		urls = append(urls, proxy+"/"+ep+"/@v/"+ev+".info")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	deadline := time.Now().Add(wait)
	for i, mv := range pending {
		for delay := proxyPollInterval; ; delay = proxyBackoff(delay) {
			req, err := http.NewRequest(http.MethodGet, urls[i], nil)
			if err != nil {
				return err
			}
			if req.URL.User == nil {
				if user, pass, ok := netrcAuth(req.URL.Hostname()); ok {
					req.SetBasicAuth(user, pass)
				}
			}
			resp, err := client.Do(req)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
					return fmt.Errorf("%s answered %s for %s; put its credentials in ~/.netrc or $NETRC, which the go command reads too", proxy, resp.Status, mv)
				}
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%s still does not serve %s after %s", proxy, strings.Join(pending[i:], ", "), wait)
			}
			r.Note("waiting for %s to serve %s (%d more after it)", proxy, mv, len(pending)-i-1)
			time.Sleep(delay)
		}
	}
	return nil
}

// proxyBackoff doubles a poll interval, capped at proxyMaxInterval.
func proxyBackoff(d time.Duration) time.Duration {
	return min(2*d, proxyMaxInterval)
}

// proxyOrder sorts the modules so each comes after the in-repo modules it
// requires, with the root module first among those ready together and the
// rest by folder. A dependent's first proxy fetch then finds its in-repo
// requirements already served.
func proxyOrder(mods []*GoModule) []*GoModule {
	byPath := map[string]*GoModule{}
	for _, m := range mods {
		byPath[m.Path] = m
	}
	rest := append([]*GoModule{}, mods...)
	sort.SliceStable(rest, func(i, j int) bool {
		if (rest[i].Dir == ".") != (rest[j].Dir == ".") {
			return rest[i].Dir == "."
		}
		return rest[i].Dir < rest[j].Dir
	})
	var order []*GoModule
	done := map[*GoModule]bool{}
	for len(rest) > 0 {
		next := -1
		for i, m := range rest {
			ready := true
			for req := range m.Requires {
				if dep, ok := byPath[req]; ok && dep != m && !done[dep] {
					ready = false
					break
				}
			}
			if ready {
				next = i
				break
			}
		}
		if next < 0 { // in-repo cycle: take the rest as sorted
			next = 0
		}
		done[rest[next]] = true
		order = append(order, rest[next])
		rest = append(rest[:next], rest[next+1:]...)
	}
	return order
}

// proxyMods names each module at v, in proxyOrder.
func proxyMods(mods []*GoModule, v string) []string {
	var out []string
	for _, m := range proxyOrder(mods) {
		out = append(out, m.Path+"@"+v)
	}
	return out
}

// netrcAuth returns the login and password for host from $NETRC, else
// ~/.netrc, the file the go command reads for proxy credentials. A machine
// entry wins over default.
func netrcAuth(host string) (user, pass string, ok bool) {
	path := os.Getenv("NETRC")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", false
		}
		path = filepath.Join(home, ".netrc")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	type entry struct{ login, password string }
	var match, def *entry
	var cur *entry
	f := strings.Fields(string(data))
	for i := 0; i < len(f); i++ {
		switch f[i] {
		case "machine":
			cur = nil
			if i+1 < len(f) {
				i++
				if f[i] == host && match == nil {
					match = &entry{}
					cur = match
				}
			}
		case "default":
			cur = nil
			if def == nil {
				def = &entry{}
				cur = def
			}
		case "login", "password", "account":
			if i+1 < len(f) {
				i++
				if cur != nil && f[i-1] == "login" {
					cur.login = f[i]
				} else if cur != nil && f[i-1] == "password" {
					cur.password = f[i]
				}
			}
		}
	}
	for _, e := range []*entry{match, def} {
		if e != nil && e.login != "" {
			return e.login, e.password, true
		}
	}
	return "", "", false
}

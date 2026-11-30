package dagbump

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/mod/module"
)

var proxyPollInterval = 15 * time.Second

// waitProxy polls the user's Go module proxy for each module@version until
// it serves the .info file. A dependent's CI that fetches a fresh tag before
// the proxy has seen it gets a 404 that the proxy then caches for hours, so
// a release waits here before its dependents move. It reads the user's own
// GOPROXY and GOPRIVATE/GONOPROXY, not the GOPRIVATE dagbump sets for its
// steps. A first proxy entry of direct or off, or a private module, needs no
// wait.
func waitProxy(mods []string, r *Runner, wait time.Duration) error {
	if r.DryRun || wait <= 0 || len(mods) == 0 {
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
	pending := map[string]string{} // module@version -> url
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
		pending[mv] = proxy + "/" + ep + "/@v/" + ev + ".info"
	}
	client := &http.Client{Timeout: 30 * time.Second}
	deadline := time.Now().Add(wait)
	for {
		for _, mv := range sortedKeys(pending) {
			resp, err := client.Get(pending[mv])
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					delete(pending, mv)
				}
			}
		}
		if len(pending) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s still does not serve %s after %s", proxy, strings.Join(sortedKeys(pending), ", "), wait)
		}
		r.Note("waiting for %s to serve %s", proxy, strings.Join(sortedKeys(pending), ", "))
		time.Sleep(proxyPollInterval)
	}
}

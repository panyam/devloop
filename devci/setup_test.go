package devci

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAppSetup(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	conversions := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/app-manifests/one-time-code/conversions" && r.Header.Get("Authorization") == "" {
			conversions++
			json.NewEncoder(w).Encode(map[string]any{"id": 4242, "slug": "local-ci-mac", "html_url": "https://github.com/apps/local-ci-mac", "pem": keyPEM})
			return
		}
		http.Error(w, "unexpected", http.StatusTeapot)
	}))
	defer gh.Close()

	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := f.queue(ctx, Options{GitHubAPI: gh.URL, URL: "http://localci:7317"})
	srv := httptest.NewServer(Handler(q))
	defer srv.Close()
	get := func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	_, page := get("/setup/github-app")
	m := regexp.MustCompile(`action="https://github.com/settings/apps/new\?state=([0-9a-f]+)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no form posting to GitHub: %s", page)
	}
	state := m[1]
	manifest := html.UnescapeString(regexp.MustCompile(`name="manifest" value="([^"]+)"`).FindStringSubmatch(page)[1])
	for _, want := range []string{`"redirect_url":"http://localci:7317/setup/github-app/callback"`, `"checks":"write"`, `"metadata":"read"`, `"public":false`} {
		if !strings.Contains(manifest, want) {
			t.Errorf("manifest lacks %s: %s", want, manifest)
		}
	}

	if code, _ := get("/setup/github-app/callback?code=one-time-code&state=forged"); code != http.StatusBadRequest || conversions != 0 {
		t.Errorf("a forged state = %d, %d conversions", code, conversions)
	}
	code, done := get("/setup/github-app/callback?code=one-time-code&state=" + state)
	if code != 200 || !strings.Contains(done, "Created local-ci-mac") || !strings.Contains(done, "https://github.com/apps/local-ci-mac/installations/new") {
		t.Fatalf("callback = %d %s", code, done)
	}
	if app := q.App(); app == nil || app.ID != 4242 {
		t.Errorf("the queue's App = %+v", app)
	}
	for _, name := range []string{appJSON, appKey} {
		info, err := os.Stat(filepath.Join(f.root, "app", name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, mode %v", name, err, info.Mode().Perm())
		}
	}
	if code, _ := get("/setup/github-app/callback?code=one-time-code&state=" + state); code != http.StatusBadRequest {
		t.Errorf("a reused state = %d, want 400", code)
	}
	if _, page := get("/setup/github-app"); !strings.Contains(page, `posts check runs as <a href="https://github.com/apps/local-ci-mac">local-ci-mac</a>`) {
		t.Errorf("the page doesn't show the saved App: %s", page)
	}
}

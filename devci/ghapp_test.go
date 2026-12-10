package devci

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI is GitHub's App endpoints, checking the JWT against the App's public key.
type fakeAPI struct {
	t        *testing.T
	pub      *rsa.PublicKey
	mu       sync.Mutex
	minted   int
	requests []string // "<method> <path> <auth kind>"
	bodies   []string
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := r.Header.Get("Authorization")
	kind, cred, _ := strings.Cut(auth, " ")
	f.requests = append(f.requests, r.Method+" "+r.URL.Path+" "+kind)
	if kind == "Bearer" && !f.validJWT(cred) {
		http.Error(w, "bad jwt", http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/repos/panyam/fake/installation":
		w.Write([]byte(`{"id":77}`))
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/installation"):
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	case r.Method == "POST" && r.URL.Path == "/app/installations/77/access_tokens":
		f.minted++
		json.NewEncoder(w).Encode(map[string]any{"token": "inst-token", "expires_at": time.Now().Add(time.Hour)})
	case kind == "token" && cred == "inst-token":
		b := make([]byte, 1<<16)
		n, _ := r.Body.Read(b)
		f.bodies = append(f.bodies, string(b[:n]))
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":5}`))
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path+" "+auth, http.StatusTeapot)
	}
}

func (f *fakeAPI) validJWT(tok string) bool {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(f.pub, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss string `json:"iss"`
		Exp int64  `json:"exp"`
	}
	json.Unmarshal(claims, &c)
	return c.Iss == "42" && c.Exp > time.Now().Unix()
}

func testApp(t *testing.T) (*App, *fakeAPI) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, appJSON), []byte(`{"id":42}`), 0o600)
	os.WriteFile(filepath.Join(dir, appKey), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
	app, err := LoadApp(dir)
	if err != nil || app == nil || app.ID != 42 {
		t.Fatalf("LoadApp = %+v, %v", app, err)
	}
	api := &fakeAPI{t: t, pub: &key.PublicKey}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	app.API = srv.URL
	return app, api
}

func TestAppAuth(t *testing.T) {
	app, api := testApp(t)
	for range 2 {
		if err := app.Do("panyam/fake", "POST", "/repos/panyam/fake/check-runs", map[string]string{"name": "local-ci"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if api.minted != 1 {
		t.Errorf("minted %d installation tokens for two calls, want 1", api.minted)
	}
	if got := strings.Join(api.requests, ", "); got != "GET /repos/panyam/fake/installation Bearer, POST /app/installations/77/access_tokens Bearer, POST /repos/panyam/fake/check-runs token, POST /repos/panyam/fake/check-runs token" {
		t.Errorf("requests = %s", got)
	}
	if err := app.Do("panyam/other", "GET", "/repos/panyam/other", nil, nil); err == nil || !strings.Contains(err.Error(), "isn't installed on panyam/other") {
		t.Errorf("a repo without the App: %v", err)
	}
}

func TestLoadAppMissing(t *testing.T) {
	if app, err := LoadApp(t.TempDir()); app != nil || err != nil {
		t.Errorf("an empty folder gave %+v, %v; want no App and no error", app, err)
	}
}

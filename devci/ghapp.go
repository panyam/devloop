package devci

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// App is a GitHub App the daemon acts as, to create check runs: the Checks API refuses a user's
// token, such as gh's. LoadApp reads one that the setup page (/setup/github-app) saved.
type App struct {
	ID  int64
	Key *rsa.PrivateKey
	// API is GitHub's REST API root; default https://api.github.com. Tests point it elsewhere.
	API    string
	Client *http.Client

	mu       sync.Mutex
	installs map[string]int64       // repo -> the App's installation on it
	tokens   map[int64]installToken // installation -> its token
	// missing holds when a repo was last found without the App, so reads there go to gh's login
	// without asking GitHub again for missingEvery.
	missing map[string]time.Time
	denied  map[string]bool // "<repo> <kind>" already logged as lacking a permission
}

// missingEvery is how long a repo without the App is believed to stay without it.
const missingEvery = 10 * time.Minute

// noteDenied logs, once per repo and kind, that the App lacks a permission a read needs.
func (a *App) noteDenied(repo, kind string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.denied == nil {
		a.denied = map[string]bool{}
	}
	if k := repo + " " + kind; !a.denied[k] {
		a.denied[k] = true
		log.Printf("devci: the GitHub App can't read %s for %s, so gh's login does: %v", kind, repo, err)
	}
}

type installToken struct {
	value   string
	expires time.Time
}

// appFiles are what the setup page writes under the App folder.
const (
	appJSON = "app.json" // {"id": 123, "slug": "...", "html_url": "..."}
	appKey  = "key.pem"
)

// LoadApp reads the App saved in dir. With no App there it returns nil and no error, and the
// daemon posts no check runs.
func LoadApp(dir string) (*App, error) {
	b, err := os.ReadFile(filepath.Join(dir, appJSON))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var meta struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return nil, fmt.Errorf("%s: %w", appJSON, err)
	}
	pemBytes, err := os.ReadFile(filepath.Join(dir, appKey))
	if err != nil {
		return nil, err
	}
	key, err := parseKey(pemBytes)
	if err != nil {
		return nil, err
	}
	return &App{ID: meta.ID, Key: key}, nil
}

// parseKey reads a PEM private key: PKCS#1, as GitHub hands out, or PKCS#8.
func parseKey(b []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("key.pem holds no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("key.pem isn't an RSA key")
	}
	return rk, nil
}

// jwt signs the short-lived token an App authenticates as itself with. GitHub allows ten minutes;
// issuing it a minute in the past absorbs clock drift.
func (a *App) jwt() (string, error) {
	now := time.Now()
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": strconv.FormatInt(a.ID, 10)})
	signing := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// token returns an installation token for repo, cached until five minutes before it expires.
func (a *App) token(repo string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.installs == nil {
		a.installs, a.tokens = map[string]int64{}, map[int64]installToken{}
	}
	jwt, err := a.jwt()
	if err != nil {
		return "", err
	}
	if at, ok := a.missing[repo]; ok && time.Since(at) < missingEvery {
		return "", fmt.Errorf("the App isn't installed on %s", repo)
	}
	id, ok := a.installs[repo]
	if !ok {
		var inst struct {
			ID int64 `json:"id"`
		}
		if err := a.call("Bearer "+jwt, "GET", "/repos/"+repo+"/installation", nil, &inst); err != nil {
			if a.missing == nil {
				a.missing = map[string]time.Time{}
			}
			a.missing[repo] = time.Now()
			return "", fmt.Errorf("the App isn't installed on %s: %w", repo, err)
		}
		id = inst.ID
		a.installs[repo] = id
	}
	if t, ok := a.tokens[id]; ok && time.Until(t.expires) > 5*time.Minute {
		return t.value, nil
	}
	var tok struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := a.call("Bearer "+jwt, "POST", fmt.Sprintf("/app/installations/%d/access_tokens", id), nil, &tok); err != nil {
		return "", err
	}
	a.tokens[id] = installToken{value: tok.Token, expires: tok.ExpiresAt}
	return tok.Token, nil
}

// Do calls GitHub's API on repo as the App's installation there, and decodes the reply into out
// when out isn't nil.
func (a *App) Do(repo, method, path string, body, out any) error {
	tok, err := a.token(repo)
	if err != nil {
		return err
	}
	return a.call("token "+tok, method, path, body, out)
}

func (a *App) call(auth, method, path string, body, out any) error {
	apiUsage.add("App "+method+" "+appKind(path), "app")
	api, client := a.API, a.Client
	if api == "" {
		api = "https://api.github.com"
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, api+path, rd)
	if err != nil {
		return err
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %s %s", method, path, resp.Status, bytes.TrimSpace(b))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// appKind names an App API path for APIUsage without its IDs.
func appKind(path string) string {
	switch {
	case strings.HasSuffix(path, "/installation"):
		return "installation"
	case strings.HasSuffix(path, "/access_tokens"):
		return "access_tokens"
	case strings.Contains(path, "/check-runs"):
		return "check-runs"
	}
	return path
}

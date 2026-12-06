package forgemirror

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound is what Forge.Get and Source.Lookup return for a repo that
// does not exist.
var ErrNotFound = errors.New("not found")

// Mirror is a repo on a target forge, as Get reads it.
type Mirror struct {
	Private bool
	// DefaultBranch is "" until the mirror has a branch.
	DefaultBranch string
}

// Forge is the API of a target forge. Every method takes the mirror's
// owner and name, which match the GitHub repo's.
type Forge interface {
	// Get returns the mirror, or ErrNotFound.
	Get(owner, name string) (Mirror, error)
	// Create makes an empty mirror with issues, pull requests and wiki off.
	// An owner other than the target's user becomes a group or org, made
	// public when it does not exist yet.
	Create(owner, name string, private bool, desc, website string) error
	// SetPrivate changes the mirror's visibility.
	SetPrivate(owner, name string, private bool) error
	// SetDefaultBranch makes branch, which must exist on the mirror, its
	// default. GitLab and Forgejo refuse to delete a mirror's default branch.
	SetDefaultBranch(owner, name, branch string) error
	// Unprotect removes every branch protection rule, since protection
	// refuses the force pushes and deletions a mirror needs.
	Unprotect(owner, name string) error
	// Delete removes the mirror. A mirror that is already gone is not an
	// error. GitLab may only schedule the deletion.
	Delete(owner, name string) error
}

// NewForge returns the client for t's forge.
func NewForge(t *Target) Forge {
	c := client{base: strings.TrimSuffix(t.API, "/"), http: &http.Client{Timeout: 60 * time.Second}, wait: time.Sleep}
	if t.Forge == "gitlab" {
		c.header, c.value = "PRIVATE-TOKEN", t.token
		return gitlab{c, t.User}
	}
	c.header, c.value = "Authorization", "token "+t.token
	return forgejo{c, t.User}
}

type client struct {
	base, header, value string
	http                *http.Client
	// wait sleeps before a retry; tests shorten it.
	wait func(time.Duration)
}

// retries is how many times send retries a request the forge rate-limited.
const retries = 5

// do sends body as JSON and decodes a 2xx response into out. It returns
// the status code, and an error only when the request itself failed.
func (c client) do(method, path string, body, out any) (int, error) {
	code, _, err := c.send(method, path, body, out)
	return code, err
}

// send is do plus the response body. It retries a 429 up to retries times,
// waiting as the forge asks.
func (c client) send(method, path string, body, out any) (int, []byte, error) {
	var code int
	var data []byte
	for attempt := 0; ; attempt++ {
		var err error
		var after time.Duration
		code, data, after, err = c.once(method, path, body)
		if err != nil {
			return 0, nil, err
		}
		if code != http.StatusTooManyRequests || attempt == retries {
			break
		}
		c.wait(after)
	}
	if out != nil && code/100 == 2 {
		if err := json.Unmarshal(data, out); err != nil {
			return code, data, fmt.Errorf("%s %s: reading the response: %w", method, path, err)
		}
	}
	return code, data, nil
}

// once sends one request. For a 429 it also returns how long to wait:
// Retry-After when the forge sends it, else 10s.
func (c client) once(method, path string, body any) (int, []byte, time.Duration, error) {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, 0, err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return 0, nil, 0, err
	}
	req.Header.Set(c.header, c.value)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, 0, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	after := 10 * time.Second
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		after = min(time.Duration(s)*time.Second, 2*time.Minute)
	}
	return resp.StatusCode, data, after, nil
}

// expect sends a request and turns any status outside ok into an error
// that carries the forge's message.
func (c client) expect(method, path string, body any, ok ...int) error {
	code, data, err := c.send(method, path, body, nil)
	if err != nil {
		return err
	}
	for _, k := range ok {
		if code == k {
			return nil
		}
	}
	var msg struct {
		Message any `json:"message"`
	}
	if json.Unmarshal(data, &msg) == nil && msg.Message != nil {
		return fmt.Errorf("%s %s: HTTP %d: %v", method, path, code, msg.Message)
	}
	return fmt.Errorf("%s %s: HTTP %d", method, path, code)
}

// gitlab drives the GitLab REST API (v4).
type gitlab struct {
	c    client
	user string
}

func projectPath(owner, name string) string { return "/projects/" + url.PathEscape(owner+"/"+name) }

func (g gitlab) Get(owner, name string) (Mirror, error) {
	var p struct {
		Visibility    string `json:"visibility"`
		DefaultBranch string `json:"default_branch"`
	}
	code, err := g.c.do("GET", projectPath(owner, name), nil, &p)
	switch {
	case err != nil:
		return Mirror{}, err
	case code == 404:
		return Mirror{}, ErrNotFound
	case code != 200:
		return Mirror{}, fmt.Errorf("GET %s: HTTP %d", projectPath(owner, name), code)
	}
	return Mirror{Private: p.Visibility != "public", DefaultBranch: p.DefaultBranch}, nil
}

func visibility(private bool) string {
	if private {
		return "private"
	}
	return "public"
}

func (g gitlab) Create(owner, name string, private bool, desc, _ string) error {
	body := map[string]any{"name": name, "path": name, "visibility": visibility(private), "description": desc,
		"issues_access_level": "disabled", "merge_requests_access_level": "disabled", "wiki_access_level": "disabled"}
	if owner != g.user {
		id, err := g.group(owner)
		if err != nil {
			return err
		}
		body["namespace_id"] = id
	}
	return g.c.expect("POST", "/projects", body, 201)
}

// group returns the id of the group named owner, creating it when missing.
func (g gitlab) group(owner string) (int, error) {
	var ns struct {
		ID int `json:"id"`
	}
	code, err := g.c.do("GET", "/namespaces/"+url.PathEscape(owner), nil, &ns)
	if err != nil {
		return 0, err
	}
	switch code {
	case 200:
		return ns.ID, nil
	case 404:
		code, err = g.c.do("POST", "/groups", map[string]any{"name": owner, "path": owner, "visibility": "public"}, &ns)
		if err != nil {
			return 0, err
		}
		if code != 201 {
			return 0, fmt.Errorf("creating group %s: HTTP %d; create it by hand", owner, code)
		}
		return ns.ID, nil
	}
	return 0, fmt.Errorf("GET namespace %s: HTTP %d", owner, code)
}

func (g gitlab) SetPrivate(owner, name string, private bool) error {
	return g.c.expect("PUT", projectPath(owner, name), map[string]any{"visibility": visibility(private)}, 200)
}

func (g gitlab) SetDefaultBranch(owner, name, branch string) error {
	return g.c.expect("PUT", projectPath(owner, name), map[string]any{"default_branch": branch}, 200)
}

func (g gitlab) Unprotect(owner, name string) error {
	var branches []struct {
		Name string `json:"name"`
	}
	p := projectPath(owner, name) + "/protected_branches"
	code, err := g.c.do("GET", p+"?per_page=100", nil, &branches)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("GET %s: HTTP %d", p, code)
	}
	for _, b := range branches {
		if err := g.c.expect("DELETE", p+"/"+url.PathEscape(b.Name), nil, 204, 404); err != nil {
			return err
		}
	}
	return nil
}

func (g gitlab) Delete(owner, name string) error {
	return g.c.expect("DELETE", projectPath(owner, name), nil, 202, 204, 404)
}

// forgejo drives the Forgejo and Gitea REST API (v1), as Codeberg runs it.
type forgejo struct {
	c    client
	user string
}

func repoPath(owner, name string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

func (f forgejo) Get(owner, name string) (Mirror, error) {
	var r struct {
		Private       bool   `json:"private"`
		DefaultBranch string `json:"default_branch"`
		Empty         bool   `json:"empty"`
	}
	code, err := f.c.do("GET", repoPath(owner, name), nil, &r)
	switch {
	case err != nil:
		return Mirror{}, err
	case code == 404:
		return Mirror{}, ErrNotFound
	case code != 200:
		return Mirror{}, fmt.Errorf("GET %s: HTTP %d", repoPath(owner, name), code)
	}
	m := Mirror{Private: r.Private}
	if !r.Empty {
		m.DefaultBranch = r.DefaultBranch
	}
	return m, nil
}

func (f forgejo) Create(owner, name string, private bool, desc, website string) error {
	create := "/user/repos"
	if owner != f.user {
		code, err := f.c.do("GET", "/orgs/"+url.PathEscape(owner), nil, nil)
		if err != nil {
			return err
		}
		switch code {
		case 200:
		case 404:
			if err := f.c.expect("POST", "/orgs", map[string]any{"username": owner, "visibility": "public"}, 201); err != nil {
				return fmt.Errorf("creating org %s: %w; create it by hand", owner, err)
			}
		default:
			return fmt.Errorf("GET org %s: HTTP %d", owner, code)
		}
		create = "/orgs/" + url.PathEscape(owner) + "/repos"
	}
	if err := f.c.expect("POST", create, map[string]any{"name": name, "description": desc, "private": private}, 201); err != nil {
		return err
	}
	return f.c.expect("PATCH", repoPath(owner, name), map[string]any{"website": website,
		"has_issues": false, "has_pull_requests": false, "has_wiki": false}, 200)
}

func (f forgejo) SetPrivate(owner, name string, private bool) error {
	return f.c.expect("PATCH", repoPath(owner, name), map[string]any{"private": private}, 200)
}

func (f forgejo) SetDefaultBranch(owner, name, branch string) error {
	return f.c.expect("PATCH", repoPath(owner, name), map[string]any{"default_branch": branch}, 200)
}

func (f forgejo) Unprotect(owner, name string) error {
	var rules []struct {
		RuleName   string `json:"rule_name"`
		BranchName string `json:"branch_name"`
	}
	p := repoPath(owner, name) + "/branch_protections"
	code, err := f.c.do("GET", p, nil, &rules)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("GET %s: HTTP %d", p, code)
	}
	for _, r := range rules {
		n := r.RuleName
		if n == "" {
			n = r.BranchName
		}
		if err := f.c.expect("DELETE", p+"/"+url.PathEscape(n), nil, 204, 404); err != nil {
			return err
		}
	}
	return nil
}

func (f forgejo) Delete(owner, name string) error {
	return f.c.expect("DELETE", repoPath(owner, name), nil, 204, 404)
}

package forgemirror

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forgemirror.yml")
	os.WriteFile(path, []byte(`owners: [panyam, turnforge]
skip: [panyam/turnengine]
targets:
  - {name: gitlab, forge: gitlab, host: gitlab.com, user: panyam, token_cmd: echo gl}
  - {name: codeberg, forge: forgejo, host: codeberg.org, user: panyam, public_only: true, token_cmd: echo cb}
`), 0o644)
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if *c.MaxNew != 20 || c.MaxDelete != 5 || c.Jobs != 4 || !strings.HasSuffix(c.Cache, filepath.Join(".cache", "forge-mirror")) {
		t.Errorf("defaults: %+v", c)
	}
	gl, cb := c.Targets[0], c.Targets[1]
	if gl.API != "https://gitlab.com/api/v4" || cb.API != "https://codeberg.org/api/v1" {
		t.Errorf("API defaults: %s %s", gl.API, cb.API)
	}
	if got := cb.mirrorURL("panyam", "app"); got != "https://codeberg.org/panyam/app.git" {
		t.Errorf("mirrorURL = %s", got)
	}
	if err := c.ResolveTokens(); err != nil || gl.token != "gl" || cb.token != "cb" {
		t.Errorf("tokens: %v %q %q", err, gl.token, cb.token)
	}
	pub, priv := SourceRepo{Owner: "panyam", Name: "a"}, SourceRepo{Owner: "panyam", Name: "b", Private: true}
	if len(c.targetsFor(pub)) != 2 || len(c.targetsFor(priv)) != 1 {
		t.Error("public repos go to both targets, private ones to gitlab only")
	}
	if c.targetsFor(SourceRepo{Owner: "panyam", Name: "turnengine"}) != nil || c.targetsFor(SourceRepo{Owner: "panyam", Name: ".github"}) != nil {
		t.Error("skip and .* repos should have no targets")
	}
}

func TestMaxNewZeroCreatesNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yml")
	os.WriteFile(path, []byte("owners: [x]\nmax_new: 0\ntargets: [{name: a, forge: gitlab, host: h, user: u}]"), 0o644)
	c, err := LoadConfig(path)
	if err != nil || *c.MaxNew != 0 {
		t.Errorf("max_new: 0 gave %v, %v", c.MaxNew, err)
	}
}

func TestLoadConfigRejects(t *testing.T) {
	for name, body := range map[string]string{
		"no owners":     "targets: [{name: a, forge: gitlab, host: h, user: u}]",
		"no targets":    "owners: [x]",
		"unknown forge": "owners: [x]\ntargets: [{name: a, forge: bitbucket, host: h, user: u}]",
		"duplicate":     "owners: [x]\ntargets: [{name: a, forge: gitlab, host: h, user: u}, {name: a, forge: forgejo, host: h2, user: u}]",
		"missing user":  "owners: [x]\ntargets: [{name: a, forge: gitlab, host: h}]",
	} {
		path := filepath.Join(t.TempDir(), "c.yml")
		os.WriteFile(path, []byte(body), 0o644)
		if _, err := LoadConfig(path); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestResolveTokensFails(t *testing.T) {
	c := &Config{Targets: []*Target{{Name: "a", TokenCmd: "printf ''"}}}
	if err := c.ResolveTokens(); err == nil || !strings.Contains(err.Error(), "printed no token") {
		t.Errorf("err = %v", err)
	}
}

// Package forgemirror copies GitHub repos to other forges (GitLab, Forgejo
// hosts such as Codeberg) as a backup and a way off GitHub. GitHub is the only
// source: a sync makes each mirror's branches and tags match GitHub's, and it
// refuses to overwrite a mirror that holds commits GitHub never had.
package forgemirror

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is forgemirror.yml.
type Config struct {
	// Owners are the GitHub users and orgs whose non-fork repos get mirrored.
	Owners []string `yaml:"owners"`
	// Skip lists repos (owner/name) that stay on GitHub only. Repos whose
	// name starts with "." are skipped too.
	Skip []string `yaml:"skip,omitempty"`
	// MaxNew caps the mirrors a run creates (default 20), so a first sync
	// spreads over several runs. A repo created on two forges counts once.
	// 0 creates none.
	MaxNew *int `yaml:"max_new,omitempty"`
	// MaxDelete stops all deletions in a run that has more than this many
	// due (default 5).
	MaxDelete int `yaml:"max_delete,omitempty"`
	// Jobs is how many repos sync at a time (default 4).
	Jobs int `yaml:"jobs,omitempty"`
	// Cache holds the bare copies and the sync records (default
	// ~/.cache/forge-mirror).
	Cache   string    `yaml:"cache,omitempty"`
	Targets []*Target `yaml:"targets"`
}

// Target is one forge that receives mirrors.
type Target struct {
	// Name keys the target in the state file and in messages, such as
	// "gitlab" or "codeberg". Renaming a target orphans its state.
	Name string `yaml:"name"`
	// Forge is gitlab or forgejo (Forgejo and Gitea, such as Codeberg).
	Forge string `yaml:"forge"`
	// Host is the forge's host name, such as gitlab.com.
	Host string `yaml:"host"`
	// User is the account the token belongs to. Mirrors of its repos go
	// under it; other owners become groups (GitLab) or orgs (Forgejo).
	User string `yaml:"user"`
	// PublicOnly keeps private repos off this target. A repo that turns
	// private has its mirror here deleted.
	PublicOnly bool `yaml:"public_only,omitempty"`
	// TokenCmd is a shell command that prints the API token, such as a
	// keychain lookup. It runs once per run, and the token never reaches argv.
	TokenCmd string `yaml:"token_cmd"`
	// API overrides the API base URL (default https://<host>/api/v4 for
	// gitlab, /api/v1 for forgejo).
	API string `yaml:"api,omitempty"`
	// GitURL overrides the base of the mirror's git URL (default
	// https://<host>). The mirror is <GitURL>/<owner>/<name>.git.
	GitURL string `yaml:"git_url,omitempty"`

	token string
}

// DefaultConfigPath is $FORGEMIRROR_CONFIG, else ~/.config/forgemirror/forgemirror.yml.
func DefaultConfigPath() string {
	if p := os.Getenv("FORGEMIRROR_CONFIG"); p != "" {
		return expand(p)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "forgemirror", "forgemirror.yml")
}

// LoadConfig reads and checks the config at path and fills in defaults.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := yaml.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (c *Config) check() error {
	if len(c.Owners) == 0 {
		return fmt.Errorf("owners is empty")
	}
	if len(c.Targets) == 0 {
		return fmt.Errorf("targets is empty")
	}
	if c.MaxNew == nil {
		n := 20
		c.MaxNew = &n
	}
	if c.MaxDelete == 0 {
		c.MaxDelete = 5
	}
	if c.Jobs <= 0 {
		c.Jobs = 4
	}
	if c.Cache == "" {
		home, _ := os.UserHomeDir()
		c.Cache = filepath.Join(home, ".cache", "forge-mirror")
	}
	c.Cache = expand(c.Cache)
	seen := map[string]bool{}
	for i, t := range c.Targets {
		if t.Name == "" || t.Host == "" || t.User == "" {
			return fmt.Errorf("targets[%d] needs name, host and user", i)
		}
		if seen[t.Name] {
			return fmt.Errorf("two targets are named %q", t.Name)
		}
		seen[t.Name] = true
		switch t.Forge {
		case "gitlab":
			if t.API == "" {
				t.API = "https://" + t.Host + "/api/v4"
			}
		case "forgejo":
			if t.API == "" {
				t.API = "https://" + t.Host + "/api/v1"
			}
		default:
			return fmt.Errorf("target %s: forge %q must be gitlab or forgejo", t.Name, t.Forge)
		}
		if t.GitURL == "" {
			t.GitURL = "https://" + t.Host
		}
	}
	return nil
}

// ResolveTokens runs each target's token_cmd.
func (c *Config) ResolveTokens() error {
	for _, t := range c.Targets {
		if t.TokenCmd == "" {
			return fmt.Errorf("target %s has no token_cmd", t.Name)
		}
		out, err := exec.Command("sh", "-c", t.TokenCmd).Output()
		if err != nil {
			return fmt.Errorf("target %s: token_cmd failed: %v", t.Name, err)
		}
		t.token = strings.TrimSpace(string(out))
		if t.token == "" {
			return fmt.Errorf("target %s: token_cmd printed no token", t.Name)
		}
	}
	return nil
}

// skipped reports whether owner/name stays on GitHub only.
func (c *Config) skipped(owner, name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	for _, s := range c.Skip {
		if s == owner+"/"+name {
			return true
		}
	}
	return false
}

// targetsFor lists the targets a repo belongs on.
func (c *Config) targetsFor(r SourceRepo) []*Target {
	if c.skipped(r.Owner, r.Name) {
		return nil
	}
	var out []*Target
	for _, t := range c.Targets {
		if t.PublicOnly && r.Private {
			continue
		}
		out = append(out, t)
	}
	return out
}

func (c *Config) target(name string) *Target {
	for _, t := range c.Targets {
		if t.Name == name {
			return t
		}
	}
	return nil
}

func (t *Target) mirrorURL(owner, name string) string {
	return strings.TrimSuffix(t.GitURL, "/") + "/" + owner + "/" + name + ".git"
}

func expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}

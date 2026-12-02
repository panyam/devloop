package dagbump

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// HostConfig holds credentials for one git host. TokenCmd is a shell
// command that prints a token for gh, such as a GitHub App token helper or
// a secret manager lookup. dagbump runs it once per run, on first use.
type HostConfig struct {
	TokenCmd string `yaml:"token_cmd"`
}

var hostTokens = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

func resetHostTokens() {
	hostTokens.Lock()
	defer hostTokens.Unlock()
	hostTokens.m = map[string]string{}
}

func hostToken(host string, hc HostConfig) (string, error) {
	hostTokens.Lock()
	defer hostTokens.Unlock()
	if t, ok := hostTokens.m[host]; ok {
		return t, nil
	}
	out, err := exec.Command("sh", "-c", hc.TokenCmd).Output()
	if err != nil {
		return "", fmt.Errorf("hosts.%s.token_cmd failed: %v", host, err)
	}
	t := strings.TrimSpace(string(out))
	if t == "" {
		return "", fmt.Errorf("hosts.%s.token_cmd printed no token", host)
	}
	hostTokens.m[host] = t
	return t, nil
}

// ghEnv is the environment gh needs for p's host: GH_TOKEN for github.com
// and *.ghe.com, GH_ENTERPRISE_TOKEN and GH_HOST for any other host. It is
// nil when the manifest has no hosts entry for the host, so gh falls back
// to its own login.
func (p *Project) ghEnv() ([]string, error) {
	host, _, _ := strings.Cut(p.Remote, "/")
	hc, ok := p.hosts[host]
	if !ok {
		return nil, nil
	}
	token, err := hostToken(host, hc)
	if err != nil {
		return nil, err
	}
	if host == "github.com" || strings.HasSuffix(host, ".ghe.com") {
		return []string{"GH_TOKEN=" + token}, nil
	}
	return []string{"GH_ENTERPRISE_TOKEN=" + token, "GH_HOST=" + host}, nil
}

// ghStep runs a step that calls gh, with p's host token in its environment.
// A dry run prints the step and leaves token_cmd unrun.
func ghStep(r *Runner, p *Project, dir, shell string) error {
	if r.DryRun {
		return r.Step(dir, shell)
	}
	env, err := p.ghEnv()
	if err != nil {
		return err
	}
	rr := *r
	rr.Env = append(append([]string{}, r.Env...), env...)
	return rr.Step(dir, shell)
}

// ghRun runs gh in p's folder with p's host token.
func ghRun(p *Project, args ...string) (string, error) {
	env, err := p.ghEnv()
	if err != nil {
		return "", err
	}
	return run(p.Dir, env, "gh", args...)
}

package dagbump

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// HostConfig describes one git host. TokenCmd is a shell command that
// prints a token for the forge CLI (gh or glab), such as a GitHub App token
// helper or a secret manager lookup. dagbump runs it once per run, on first
// use. Forge names the host's forge, github or gitlab, for a self-hosted
// GitLab whose name forgeFor cannot guess.
type HostConfig struct {
	TokenCmd string `yaml:"token_cmd,omitempty"`
	Forge    string `yaml:"forge,omitempty"`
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

// host is the host part of p's origin, such as github.com.
func (p *Project) host() string {
	host, _, _ := strings.Cut(p.Remote, "/")
	return host
}

// forgeEnv is the environment p's forge CLI needs: the host's token, when
// the manifest gives a token_cmd, plus whatever the forge sets always.
func (p *Project) forgeEnv() ([]string, error) {
	token := ""
	if hc, ok := p.hosts[p.host()]; ok && hc.TokenCmd != "" {
		var err error
		if token, err = hostToken(p.host(), hc); err != nil {
			return nil, err
		}
	}
	return forgeFor(p).env(p.host(), token), nil
}

// forgeStep runs a step that calls the forge CLI, with forgeEnv added. A
// dry run prints the step and leaves token_cmd unrun.
func forgeStep(r *Runner, p *Project, dir, shell string) error {
	if r.DryRun {
		return r.Step(dir, shell)
	}
	env, err := p.forgeEnv()
	if err != nil {
		return err
	}
	rr := *r
	rr.Env = append(append([]string{}, r.Env...), env...)
	return rr.Step(dir, shell)
}

// forgeRun runs a forge CLI command in p's folder with forgeEnv added.
func forgeRun(p *Project, name string, args ...string) (string, error) {
	env, err := p.forgeEnv()
	if err != nil {
		return "", err
	}
	return run(p.Dir, env, name, args...)
}

package dagbump

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newGitLabFixture is newPRFixture with a fake glab in place of gh. It
// answers from files in its state folder: project (GET /projects/:id), mr
// (GET .../merge_requests/7), jobs (GET .../pipelines/3/jobs) and
// releases (GET .../releases). Its mr
// merge does a real --no-ff merge into the bare remote's main.
func newGitLabFixture(t *testing.T) *prFixture {
	f := newPRFixture(t)
	f.log = filepath.Join(f.state, "glab.log")
	f.set(t, "project", `{"merge_method":"merge"}`)
	f.set(t, "mr", `{"iid":7,"head_pipeline":{"id":3,"status":"success"}}`)
	script := `#!/bin/sh
S=` + f.state + `
echo "$GLAB_NO_PROMPT $*" >> $S/glab.log
case "$1 $2" in
"api projects/acme%2Fbase") cat $S/project ;;
"api projects/acme%2Fbase/merge_requests/7") cat $S/mr ;;
"api projects/acme%2Fbase/pipelines/3/jobs") cat $S/jobs ;;
"api projects/acme%2Fbase/releases?per_page=100") cat $S/releases ;;
"mr list") if [ -f $S/pr ]; then echo '[{"iid":7}]'; else echo '[]'; fi ;;
"mr create")
  prev=""; for a in "$@"; do [ "$prev" = "--source-branch" ] && echo "$a" > $S/head; prev="$a"; done
  touch $S/pr ;;
"mr merge")
  bare=$(git remote get-url origin); tmp=$(mktemp -d)
  git clone -q "$bare" "$tmp" && cd "$tmp" &&
    git -c user.name=t -c user.email=t@t merge -q --no-ff "origin/$(cat $S/head)" -m "Merge branch" &&
    git push -q origin HEAD:main && rm -f $S/pr ;;
esac
`
	must(t, os.WriteFile(filepath.Join(f.state, "glab"), []byte(script), 0o755))
	return f
}

func (f *prFixture) releaseOn(t *testing.T, remote string) error {
	g, err := BuildGraph(f.m)
	must(t, err)
	u, err := g.Get("base")
	must(t, err)
	u.Project.Remote = remote
	_, err = g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Version: "v0.2.0", PR: &PROptions{Timeout: time.Second}})
	return err
}

func TestGitLabPRModeRelease(t *testing.T) {
	f := newGitLabFixture(t)
	must(t, f.releaseOn(t, "gitlab.com/acme/base"))
	for _, want := range []string{
		"1 mr create --source-branch dagbump/base-v0.2.0 --target-branch main --title",
		"1 mr merge 7 --yes --auto-merge=false",
		"1 release create v0.2.0 --name v0.2.0",
	} {
		if f.calls(t, want) != 1 {
			t.Errorf("no %q in glab calls:\n%s", want, readText(t, f.log))
		}
	}
	if _, err := os.Stat(filepath.Join(f.state, "gh.log")); err == nil {
		t.Errorf("a gitlab.com repo called gh:\n%s", readText(t, filepath.Join(f.state, "gh.log")))
	}
	if _, err := git(f.bare, "merge-base", "--is-ancestor", "v0.2.0", "main"); err != nil {
		t.Errorf("v0.2.0 is not on the remote main: %v", err)
	}
	if parents := strings.Fields(gitOut(t, f.bare, "rev-list", "--parents", "-n", "1", "main")); len(parents) != 3 {
		t.Errorf("remote main is not a merge commit: %v", parents)
	}
}

func TestGitLabFailedPipeline(t *testing.T) {
	f := newGitLabFixture(t)
	f.set(t, "mr", `{"iid":7,"head_pipeline":{"id":3,"status":"failed"}}`)
	f.set(t, "jobs", `[{"name":"build","status":"success"},{"name":"test","status":"failed"}]`)
	err := f.releaseOn(t, "gitlab.com/acme/base")
	if err == nil || !strings.Contains(err.Error(), "checks failed on https://gitlab.com/acme/base/-/merge_requests/7: test") {
		t.Fatalf("err = %v", err)
	}
	if f.calls(t, "1 mr merge") != 0 {
		t.Errorf("merged after a failed pipeline:\n%s", readText(t, f.log))
	}
}

func TestGitLabFastForwardOnly(t *testing.T) {
	f := newGitLabFixture(t)
	f.set(t, "project", `{"merge_method":"ff"}`)
	err := f.releaseOn(t, "gitlab.com/acme/base")
	if err == nil || !strings.Contains(err.Error(), "fast-forward only") {
		t.Fatalf("err = %v", err)
	}
}

func TestForgeForHost(t *testing.T) {
	hosts := map[string]HostConfig{
		"git.corp.example": {Forge: "gitlab", TokenCmd: "echo corp-token"},
		"ghe.example.com":  {TokenCmd: "echo ent"},
	}
	resetHostTokens()
	for remote, want := range map[string]string{
		"github.com/acme/kit":           "GitHub",
		"gitlab.com/acme/kit":           "GitLab",
		"git.corp.example/team/sub/kit": "GitLab",
		"ghe.example.com/acme/kit":      "GitHub",
	} {
		if got := forgeFor(&Project{Remote: remote, hosts: hosts}).Name(); got != want {
			t.Errorf("%s: forge %s, want %s", remote, got, want)
		}
	}
	p := &Project{Name: "kit", Remote: "git.corp.example/team/sub/kit", hosts: hosts}
	env, err := p.forgeEnv()
	must(t, err)
	if got := strings.Join(env, " "); got != "GLAB_NO_PROMPT=1 GITLAB_TOKEN=corp-token GITLAB_HOST=git.corp.example" {
		t.Errorf("env = %q", got)
	}
	if repo, _ := (gitlab{}).Repo(p); repo != "team/sub/kit" {
		t.Errorf("repo = %q, want the full subgroup path", repo)
	}
	if got := (gitlab{}).PRURL(p, "7"); got != "https://git.corp.example/team/sub/kit/-/merge_requests/7" {
		t.Errorf("url = %q", got)
	}
}

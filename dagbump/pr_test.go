package dagbump

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// prFixture is base at v0.1.0 plus one unreleased commit, pushed to a bare
// remote, with a fake gh on PATH. The fake answers from files in its state
// folder: allow (the repo allows merge commits), checks (gh pr checks
// lines), merge_fail (refuse the merge) and releases (one tag a line;
// release create adds to it and copies its notes file to notes). Its pr merge does a real
// --no-ff merge of the PR branch into the bare remote's main.
type prFixture struct {
	m          *Manifest
	dir, bare  string
	state, log string
}

func newPRFixture(t *testing.T) *prFixture {
	root := t.TempDir()
	dir := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base"), "VERSION": "v0.1.0\n"}, "v0.1.0")
	commitFile(t, dir, "f.go", "fix: something")
	m := manifestFor(t, root)
	bare := filepath.Join(root, "remotes", "base.git")
	sh(t, root, "git init -q --bare -b main "+bare)
	sh(t, dir, "git remote set-url origin "+bare+" && git push -q origin main --tags && git fetch -q origin && git remote set-head origin main")

	f := &prFixture{m: m, dir: dir, bare: bare, state: t.TempDir()}
	f.log = filepath.Join(f.state, "gh.log")
	f.set(t, "allow", "true")
	f.set(t, "checks", "pass test")
	script := `#!/bin/sh
S=` + f.state + `
echo "$*" >> $S/gh.log
case "$1 $2" in
"api "*) cat $S/allow ;;
"pr list") cat $S/pr 2>/dev/null; true ;;
"pr create")
  prev=""; for a in "$@"; do [ "$prev" = "--head" ] && echo "$a" > $S/head; prev="$a"; done
  echo 7 > $S/pr; echo https://github.com/acme/base/pull/7 ;;
"pr checks") cat $S/checks ;;
"release list") cat $S/releases 2>/dev/null; true ;;
"release view") grep -qx "$3" $S/releases 2>/dev/null ;;
"release create")
  echo "$3" >> $S/releases
  prev=""; for a in "$@"; do [ "$prev" = "--notes-file" ] && cp "$a" $S/notes; prev="$a"; done ;;
"pr merge")
  [ -f $S/merge_fail ] && { echo "review required" >&2; exit 1; }
  bare=$(git remote get-url origin); tmp=$(mktemp -d)
  git clone -q "$bare" "$tmp" && cd "$tmp" &&
    git -c user.name=t -c user.email=t@t merge -q --no-ff "origin/$(cat $S/head)" -m "Merge pull request 7" &&
    git push -q origin HEAD:main && rm -f $S/pr ;;
esac
`
	must(t, os.WriteFile(filepath.Join(f.state, "gh"), []byte(script), 0o755))
	t.Setenv("PATH", f.state+string(os.PathListSeparator)+os.Getenv("PATH"))
	oldPoll, oldGrace := prPollInterval, noChecksGrace
	prPollInterval, noChecksGrace = 10*time.Millisecond, 0
	t.Cleanup(func() { prPollInterval, noChecksGrace = oldPoll, oldGrace })
	return f
}

func (f *prFixture) set(t *testing.T, name, body string) {
	must(t, os.WriteFile(filepath.Join(f.state, name), []byte(body+"\n"), 0o644))
}

// release loads the graph and releases base v0.2.0 in PR mode. The bare
// remote's path hides the github.com owner, so the test restores it.
func (f *prFixture) release(t *testing.T) error {
	g, err := BuildGraph(f.m)
	must(t, err)
	u, err := g.Get("base")
	must(t, err)
	u.Project.Remote = "github.com/acme/base"
	_, err = g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Version: "v0.2.0", PR: &PROptions{Timeout: time.Second}})
	return err
}

func (f *prFixture) calls(t *testing.T, prefix string) int {
	data, _ := os.ReadFile(f.log)
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

func TestPRModeRelease(t *testing.T) {
	f := newPRFixture(t)
	must(t, f.release(t))

	if f.calls(t, "pr create --base main --head dagbump/base-v0.2.0") != 1 || f.calls(t, "pr merge 7 --merge") != 1 {
		t.Errorf("gh calls:\n%s", readText(t, f.log))
	}
	if got := gitOut(t, f.bare, "tag", "-l", "v0.2.0"); got != "v0.2.0" {
		t.Fatalf("tag not pushed: %q", got)
	}
	if _, err := git(f.bare, "merge-base", "--is-ancestor", "v0.2.0", "main"); err != nil {
		t.Errorf("v0.2.0 is not on the remote main: %v", err)
	}
	if parents := strings.Fields(gitOut(t, f.bare, "rev-list", "--parents", "-n", "1", "main")); len(parents) != 3 {
		t.Errorf("remote main is not a merge commit: %v", parents)
	}
	if gitOut(t, f.dir, "rev-parse", "HEAD") != gitOut(t, f.bare, "rev-parse", "main") {
		t.Errorf("local main did not fast-forward to the merge")
	}
}

// A red check stops the release and puts the clone back; a rerun after the
// checks go green reuses the PR's commits instead of pushing new ones.
func TestPRModeFailedChecksThenResume(t *testing.T) {
	f := newPRFixture(t)
	before := gitOut(t, f.dir, "rev-parse", "HEAD")
	f.set(t, "checks", "pass build\nfail test")
	err := f.release(t)
	if err == nil || !strings.Contains(err.Error(), "checks failed on https://github.com/acme/base/pull/7: test") {
		t.Fatalf("err = %v", err)
	}
	if got := gitOut(t, f.dir, "tag", "-l", "v0.2.0"); got != "" {
		t.Errorf("local tag left behind: %q", got)
	}
	if got := gitOut(t, f.dir, "rev-parse", "HEAD"); got != before {
		t.Errorf("local main not reset: %s, want %s", got, before)
	}
	if got := gitOut(t, f.bare, "tag", "-l"); got != "v0.1.0" {
		t.Errorf("remote tags = %q", got)
	}
	pushed := gitOut(t, f.bare, "rev-parse", "dagbump/base-v0.2.0")

	// Different dates make the rebuilt commits differ from the pushed ones.
	t.Setenv("GIT_AUTHOR_DATE", "2030-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2030-01-01T00:00:00Z")
	f.set(t, "checks", "pass build\npass test")
	must(t, f.release(t))
	if n := f.calls(t, "pr create"); n != 1 {
		t.Errorf("opened %d PRs, want 1", n)
	}
	if got := gitOut(t, f.bare, "rev-parse", "dagbump/base-v0.2.0"); got != pushed {
		t.Errorf("rerun pushed new commits to the PR branch: %s, want %s", got, pushed)
	}
	if got := gitOut(t, f.bare, "rev-parse", "v0.2.0^{commit}"); got != pushed {
		t.Errorf("v0.2.0 is on %s, want the PR's commit %s", got, pushed)
	}
}

func TestPRModeStops(t *testing.T) {
	t.Run("merge commits off", func(t *testing.T) {
		f := newPRFixture(t)
		f.set(t, "allow", "false")
		err := f.release(t)
		if err == nil || !strings.Contains(err.Error(), "Allow merge commits") {
			t.Fatalf("err = %v", err)
		}
		if _, err := git(f.bare, "rev-parse", "-q", "--verify", "dagbump/base-v0.2.0"); err == nil {
			t.Errorf("pushed a PR branch to a repo that cannot merge it")
		}
	})
	t.Run("merge refused", func(t *testing.T) {
		f := newPRFixture(t)
		before := gitOut(t, f.dir, "rev-parse", "HEAD")
		f.set(t, "merge_fail", "")
		err := f.release(t)
		if err == nil || !strings.Contains(err.Error(), "could not merge https://github.com/acme/base/pull/7") {
			t.Fatalf("err = %v", err)
		}
		if got := gitOut(t, f.dir, "rev-parse", "HEAD"); got != before {
			t.Errorf("local main not reset")
		}
		if got := gitOut(t, f.dir, "tag", "-l", "v0.2.0"); got != "" {
			t.Errorf("local tag left behind")
		}
	})
	t.Run("checks time out", func(t *testing.T) {
		f := newPRFixture(t)
		f.set(t, "checks", "pending test")
		err := f.release(t)
		if err == nil || !strings.Contains(err.Error(), "checks still running") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestPRModeMakePathRefuses(t *testing.T) {
	root := t.TempDir()
	dir := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base"), "Makefile": "tag:\n\tgit tag $(V)\n"}, "v0.1.0")
	commitFile(t, dir, "f.go", "fix: something")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	u, _ := g.Get("base")
	_, err = g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Bump: "patch", PR: &PROptions{}})
	if err == nil || !strings.Contains(err.Error(), "PR mode needs dagbump to run base's release steps") {
		t.Fatalf("err = %v", err)
	}
	if got := gitOut(t, dir, "log", "-1", "--format=%s"); got != "fix: something" {
		t.Errorf("refusal still committed: %q", got)
	}
}

func TestPRModeDryRun(t *testing.T) {
	m := cascadeFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	base, _ := g.Get("base")
	out := &bytes.Buffer{}
	_, err = g.Release(base, &Runner{DryRun: true, Out: out}, ReleaseOptions{Bump: "minor", PR: &PROptions{}})
	must(t, err)
	for _, want := range []string{"$ git push --force-with-lease origin HEAD:refs/heads/dagbump/base-v0.2.0",
		"$ gh pr create --base main --head dagbump/base-v0.2.0 --title 'release: base v0.2.0'", "$ gh pr merge <n> --merge", "$ git push origin v0.2.0"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("release dry run lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "git push origin HEAD:main") {
		t.Errorf("PR mode still pushes main directly:\n%s", out)
	}

	sh(t, ExpandPath(m.Find("base").Path), "git tag v0.2.0")
	g, err = BuildGraph(m)
	must(t, err)
	mid, _ := g.Get("mid")
	out.Reset()
	_, err = g.Update(mid, &Runner{DryRun: true, Out: out}, UpdateOptions{Push: true, PR: &PROptions{}})
	must(t, err)
	if !strings.Contains(out.String(), "--head dagbump/mid-deps") || strings.Contains(out.String(), "git push origin HEAD:main") {
		t.Errorf("update dry run:\n%s", out)
	}
}

func TestPRModeFromRepoConfig(t *testing.T) {
	p := &Project{Config: &RepoConfig{PR: true, PRTimeout: 45 * time.Minute}}
	if got := prOptionsFor(p, nil); got == nil || got.Timeout != 45*time.Minute {
		t.Errorf("pr: true gave %+v", got)
	}
	if got := prOptionsFor(&Project{Config: &RepoConfig{}}, nil); got != nil {
		t.Errorf("no pr: gave %+v", got)
	}
	flag := &PROptions{Timeout: time.Minute}
	if got := prOptionsFor(p, flag); got != flag {
		t.Errorf("--pr did not win over the config")
	}
}

func readText(t *testing.T, path string) string {
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}

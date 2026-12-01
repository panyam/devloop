package dagbump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// base: v0.2.0 plus one unreleased commit. mid requires base v0.1.0, so it
// lags. app has an uncommitted change.
func statusFixture(t *testing.T) *Manifest {
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "a.go", "feat: first")
	sh(t, base, "git tag v0.2.0")
	commitFile(t, base, "b.go", "fix: second")
	repo(t, root, "mid", map[string]string{
		"go.mod":     gomod("example.com/mid", "example.com/base v0.1.0"),
		"cmd/go.mod": gomod("example.com/mid/cmd", "example.com/base v0.1.0"),
	}, "v0.3.0")
	app := repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.3.0")})
	must(t, os.WriteFile(filepath.Join(app, "go.mod"), []byte(gomod("example.com/app", "example.com/mid v0.3.0")+"\n// wip\n"), 0o644))
	return manifestFor(t, root)
}

func TestStatus(t *testing.T) {
	g, err := BuildGraph(statusFixture(t))
	must(t, err)
	s, err := g.Status()
	must(t, err)
	if len(s.Unreleased) != 1 || s.Unreleased[0].Unit != "base" || len(s.Unreleased[0].Commits) != 1 {
		t.Errorf("unreleased = %+v", s.Unreleased)
	}
	if len(s.Lagging) != 1 || s.Lagging[0].Unit != "mid" || strings.Join(s.Lagging[0].Deps, "; ") != "base v0.1.0 -> v0.2.0" {
		t.Errorf("lagging = %+v", s.Lagging)
	}
	if len(s.Warnings) != 1 || s.Warnings[0].Project != "app" || s.Warnings[0].Text != "has uncommitted changes" {
		t.Errorf("warnings = %+v", s.Warnings)
	}
	if s.Releases != 2 || s.Waves != 3 {
		t.Errorf("plan --changed: %d releases in %d waves, want 2 in 3", s.Releases, s.Waves)
	}

	var text strings.Builder
	s.WriteText(&text)
	for _, want := range []string{"1 library has unreleased commits", "base", "v0.2.0", "fix: second",
		"mid: base v0.1.0 -> v0.2.0", "app: has uncommitted changes", "would release 2 units in 3 waves", "Next: dagbump plan --changed --write"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, text.String())
		}
	}
	var md strings.Builder
	s.WriteMarkdown(&md)
	for _, want := range []string{"| base | v0.2.0 | 1 | fix: second |", "| mid | base v0.1.0 -> v0.2.0 |",
		"- app: has uncommitted changes", "<details>", "wave 1", "release  base", "Next: `dagbump plan --changed --write`"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown lacks %q:\n%s", want, md.String())
		}
	}
}

func TestStatusBehindOrigin(t *testing.T) {
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	m := manifestFor(t, root)
	bare := filepath.Join(root, "remotes", "base.git")
	sh(t, root, "git init -q --bare -b main "+bare)
	sh(t, base, "git remote set-url origin "+bare+" && git push -q origin main --tags && git fetch -q origin && git remote set-head origin main")
	other := filepath.Join(root, "other")
	sh(t, root, "git clone -q "+bare+" "+other+" && cd "+other+" && git -c user.email=a@b -c user.name=a commit -q --allow-empty -m 'fix: elsewhere' && git push -q origin main && git tag v0.2.0 && git push -q origin v0.2.0")

	behind := func() []StatusWarning {
		g, err := BuildGraph(m)
		must(t, err)
		s, err := g.Status()
		must(t, err)
		return s.Warnings
	}
	if w := behind(); len(w) != 0 {
		t.Fatalf("before fetch: warnings = %+v", w)
	}
	FetchAll(m)
	w := behind()
	if len(w) != 1 || w[0].Project != "base" || w[0].Text != "1 commit(s) behind origin/main" {
		t.Errorf("after fetch: warnings = %+v", w)
	}
	if out := gitOut(t, base, "tag", "-l", "v0.2.0"); out != "v0.2.0" {
		t.Errorf("FetchAll did not fetch tags: %q", out)
	}
	if out := gitOut(t, base, "rev-list", "--count", "HEAD"); out != "1" {
		t.Errorf("FetchAll moved the working tree: %s commits", out)
	}
}

// fakeGh puts a gh on PATH that logs each call to the returned log file and
// copies any --body-file to body.md beside it. "issue list" prints the next
// line of list.txt.
func fakeGh(t *testing.T, listReplies ...string) (log, body string) {
	dir := t.TempDir()
	log, body = filepath.Join(dir, "gh.log"), filepath.Join(dir, "body.md")
	must(t, os.WriteFile(filepath.Join(dir, "list.txt"), []byte(strings.Join(listReplies, "\n")+"\n"), 0o644))
	script := `#!/bin/sh
echo "$*" >> ` + log + `
prev=""
for a in "$@"; do
  [ "$prev" = "--body-file" ] && cp "$a" ` + body + `
  prev="$a"
done
if [ "$1 $2" = "issue list" ]; then
  head -n 1 ` + dir + `/list.txt
  tail -n +2 ` + dir + `/list.txt > ` + dir + `/list.tmp && mv ` + dir + `/list.tmp ` + dir + `/list.txt
fi
`
	must(t, os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log, body
}

func readFile(t *testing.T, path string) string {
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}

func TestPostStatus(t *testing.T) {
	r := func() *Runner { return &Runner{Out: &strings.Builder{}} }

	t.Run("named issue", func(t *testing.T) {
		log, body := fakeGh(t)
		num, err := PostStatus("acme/ops#7", "report\n", r())
		must(t, err)
		if num != "7" {
			t.Errorf("num = %q", num)
		}
		if got := readFile(t, log); !strings.HasPrefix(got, "issue edit 7 -R acme/ops --body-file ") || strings.Count(got, "\n") != 1 {
			t.Errorf("gh calls:\n%s", got)
		}
		if got := readFile(t, body); got != "report\n" {
			t.Errorf("body = %q", got)
		}
	})

	t.Run("existing status issue", func(t *testing.T) {
		log, _ := fakeGh(t, "12")
		num, err := PostStatus("acme/ops", "report\n", r())
		must(t, err)
		calls := strings.Split(strings.TrimSpace(readFile(t, log)), "\n")
		if num != "12" || len(calls) != 2 || !strings.HasPrefix(calls[0], "issue list -R acme/ops") || !strings.HasPrefix(calls[1], "issue edit 12 -R acme/ops") {
			t.Errorf("num = %q, gh calls:\n%s", num, strings.Join(calls, "\n"))
		}
	})

	t.Run("creates and pins", func(t *testing.T) {
		log, body := fakeGh(t, "", "13")
		num, err := PostStatus("acme/ops", "report\n", r())
		must(t, err)
		calls := strings.Split(strings.TrimSpace(readFile(t, log)), "\n")
		if num != "13" || len(calls) != 4 || !strings.HasPrefix(calls[1], "issue create -R acme/ops --title dagbump status --body-file") || calls[3] != "issue pin 13 -R acme/ops" {
			t.Errorf("num = %q, gh calls:\n%s", num, strings.Join(calls, "\n"))
		}
		if got := readFile(t, body); got != "report\n" {
			t.Errorf("body = %q", got)
		}
	})

	t.Run("dry run", func(t *testing.T) {
		log, _ := fakeGh(t)
		out := &strings.Builder{}
		_, err := PostStatus("acme/ops#7", "report\n", &Runner{DryRun: true, Out: out})
		must(t, err)
		if _, err := os.Stat(log); err == nil {
			t.Errorf("dry run called gh:\n%s", readFile(t, log))
		}
		if !strings.Contains(out.String(), "$ gh issue edit 7 -R acme/ops --body-file") {
			t.Errorf("dry run printed:\n%s", out)
		}
	})

	for _, bad := range []string{"ops", "acme/ops/x", "/ops", "acme/"} {
		if _, err := PostStatus(bad, "x", r()); err == nil {
			t.Errorf("PostStatus(%q) accepted a bad target", bad)
		}
	}
}

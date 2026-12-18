package dagbump

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// devNpmFixture: web depends on @acme/kit ^1.0.0 and is in dev mode, linked
// to kit's clone. kit publishes straight to npm and has a pushed commit
// since dev on. The fake npm and gh log their calls to the returned file;
// npm install pins package.json and replaces the node_modules link, as a
// package manager does.
func devNpmFixture(t *testing.T) (g *Graph, web, kit, log string) {
	t.Helper()
	root := t.TempDir()
	kit = repo(t, root, "kit", map[string]string{
		"package.json": `{"name": "@acme/kit", "version": "1.0.0"}` + "\n",
		RepoConfigFile: "npm: [.]\npublish: {npm: direct}\n",
	}, "v1.0.0")
	web = repo(t, root, "web", map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
		".gitignore":   "node_modules\n",
	})
	m := manifestFor(t, root)
	bareRemote(t, kit)
	bareRemote(t, web)
	must(t, os.MkdirAll(filepath.Join(web, "node_modules", "@acme", "kit"), 0o755))

	bin := t.TempDir()
	log = filepath.Join(bin, "log")
	npm := `#!/bin/sh
echo "npm $*" >> ` + log + `
case "$1" in
whoami) echo acme;;
view) echo "${2##*@}";;
install) v=${2##*@}; sed -i.bak "s/\"@acme\/kit\": \"[^\"]*\"/\"@acme\/kit\": \"$v\"/" package.json && rm package.json.bak
  rm -rf node_modules/@acme/kit && mkdir -p node_modules/@acme/kit;;
esac
exit 0
`
	gh := "#!/bin/sh\necho \"gh $*\" >> " + log + "\n[ \"$1 $2\" = \"release view\" ] && exit 1\nexit 0\n"
	must(t, os.WriteFile(filepath.Join(bin, "npm"), []byte(npm), 0o755))
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	g, err := BuildGraph(m)
	must(t, err)
	plan, err := g.DevLinks("web", nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	commitFile(t, kit, "index.js", "feat: what web needs")
	sh(t, kit, "git push -q origin main")
	return g, web, kit, log
}

func TestDevPinCutsADevPrereleaseForAMovedNpmPackage(t *testing.T) {
	g, web, kit, log := devNpmFixture(t)
	head, _ := git(kit, "rev-parse", "HEAD")
	out := &strings.Builder{}
	subject, err := g.DevPin(g.Project("web"), &Runner{Out: out}, DevPinOptions{})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if subject != "Pin dev deps" {
		t.Fatalf("subject = %q\n%s", subject, out)
	}

	if branch, _ := git(kit, "symbolic-ref", "--short", "HEAD"); branch != "main" {
		t.Errorf("kit is on %q after the dev release, want main", branch)
	}
	if now, _ := git(kit, "rev-parse", "HEAD"); now != head {
		t.Errorf("kit's main moved from %s to %s; the dev release belongs off the branch", head, now)
	}
	if remote, _ := git(kit, "ls-remote", "origin", "refs/heads/main"); !strings.HasPrefix(remote, head) {
		t.Errorf("origin's main = %q, want %s", remote, head)
	}
	if remote, _ := git(kit, "ls-remote", "--tags", "origin", "v1.0.1-dev.1"); remote == "" {
		t.Error("origin lacks the tag v1.0.1-dev.1")
	}
	if pkg, _ := git(kit, "show", "v1.0.1-dev.1:package.json"); !strings.Contains(pkg, `"version": "1.0.1-dev.1"`) {
		t.Errorf("the tag's package.json = %s", pkg)
	}
	if base, _ := git(kit, "merge-base", "v1.0.1-dev.1", "HEAD"); base != head {
		t.Errorf("the dev release was cut from %s, want kit's HEAD %s", base, head)
	}
	calls := readLog(t, log)
	for _, want := range []string{"npm publish --tag dev", "gh release create v1.0.1-dev.1", "--prerelease", "npm install @acme/kit@1.0.1-dev.1"} {
		if !strings.Contains(calls, want) {
			t.Errorf("calls lack %q:\n%s", want, calls)
		}
	}

	if body, _ := git(web, "log", "-1", "--format=%s%n%b"); !strings.Contains(body, "@acme/kit 1.0.1-dev.1") {
		t.Errorf("web's commit = %q", body)
	}
	if pkg, _ := os.ReadFile(filepath.Join(web, "package.json")); !strings.Contains(string(pkg), `"@acme/kit": "1.0.1-dev.1"`) {
		t.Errorf("web's package.json = %s", pkg)
	}
	if target, err := os.Readlink(filepath.Join(web, "node_modules", "@acme", "kit")); err != nil || target != kit {
		t.Errorf("web's node_modules entry = %q, %v; want the link to %s back", target, err, kit)
	}

	g, err = BuildGraph(g.Manifest)
	must(t, err)
	if err := g.DevCheck(g.Project("web")); err != nil {
		t.Fatalf("web pins the dev release of kit's HEAD, yet DevCheck = %v", err)
	}

	commitFile(t, kit, "more.js", "feat: and more")
	sh(t, kit, "git push -q origin main")
	g, err = BuildGraph(g.Manifest)
	must(t, err)
	out.Reset()
	if _, err := g.DevPin(g.Project("web"), &Runner{Out: out}, DevPinOptions{}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if pkg, _ := os.ReadFile(filepath.Join(web, "package.json")); !strings.Contains(string(pkg), `"@acme/kit": "1.0.1-dev.2"`) {
		t.Errorf("after kit moved again, web's package.json = %s", pkg)
	}
}

// A dev release moves every module of the unit, so the repo's Go requires
// on it pin to the dev tag, not to a pseudo-version of HEAD.
func TestDevPinPinsGoRequiresToTheDevRelease(t *testing.T) {
	root := t.TempDir()
	mid := repo(t, root, "mid", map[string]string{
		"go.mod":       gomod("example.com/mid"),
		"package.json": `{"name": "@acme/mid", "version": "0.2.0"}` + "\n",
		RepoConfigFile: "npm: [.]\npublish: {npm: direct}\n",
	}, "v0.2.0")
	app := repo(t, root, "app", map[string]string{
		"go.mod":       gomod("example.com/app", "example.com/mid v0.2.0"),
		"package.json": `{"name": "app", "private": true, "dependencies": {"@acme/mid": "^0.2.0"}}` + "\n",
	})
	m := manifestFor(t, root)
	bareRemote(t, mid)
	bareRemote(t, app)
	must(t, os.MkdirAll(filepath.Join(app, "node_modules", "@acme", "mid"), 0o755))
	g, err := BuildGraph(m)
	must(t, err)
	plan, err := g.DevLinks("app", nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	commitFile(t, mid, "f.go", "feat: new api")
	sh(t, mid, "git push -q origin main && git tag v0.2.1-dev.1 HEAD~1")

	out := &strings.Builder{}
	_, err = g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{})
	must(t, err)
	for _, want := range []string{"dev release mid v0.2.1-dev.2", "git push origin v0.2.1-dev.2", "go get example.com/mid@v0.2.1-dev.2", "@acme/mid@0.2.1-dev.2"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("steps lack %q:\n%s", want, out)
		}
	}
}

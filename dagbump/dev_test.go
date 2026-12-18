package dagbump

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevLinksTheWholeChain(t *testing.T) {
	g, err := BuildGraph(cascadeFixture(t))
	must(t, err)
	plan, err := g.DevLinks("app", nil)
	must(t, err)
	var names []string
	for _, l := range plan.Links {
		names = append(names, l.Project)
	}
	if got := strings.Join(names, ","); got != "base,mid" {
		t.Fatalf("links = %s, want base,mid", got)
	}
	if plan.WorkFile != "go.work" {
		t.Fatalf("work file = %s", plan.WorkFile)
	}
	work := string(plan.GoWork)
	for _, want := range []string{
		"go 1.22",
		"use .",
		"example.com/base => " + g.Project("base").Dir,
		"example.com/mid => " + g.Project("mid").Dir,
	} {
		if !strings.Contains(work, want) {
			t.Errorf("go.work lacks %q:\n%s", want, work)
		}
	}
}

func TestDevLinksToAnotherClone(t *testing.T) {
	g, err := BuildGraph(cascadeFixture(t))
	must(t, err)
	other := t.TempDir()
	must(t, os.WriteFile(filepath.Join(other, "go.mod"), []byte(gomod("example.com/base")), 0o644))
	plan, err := g.DevLinks("app", map[string]string{"base": other})
	must(t, err)
	if !strings.Contains(string(plan.GoWork), "example.com/base => "+other) {
		t.Fatalf("go.work does not point base at %s:\n%s", other, plan.GoWork)
	}
	if _, err := g.DevLinks("mid", map[string]string{"app": other}); err == nil || !strings.Contains(err.Error(), "does not depend on it") {
		t.Fatalf("--to on a project mid doesn't depend on: err = %v", err)
	}
}

func TestDevLinksKeepATrackedGoWork(t *testing.T) {
	root := t.TempDir()
	repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	repo(t, root, "app", map[string]string{
		"go.mod":     gomod("example.com/app", "example.com/base v0.1.0"),
		"cmd/go.mod": gomod("example.com/app/cmd"),
		"go.work":    "go 1.22\n\nuse (\n\t.\n\t./cmd\n)\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	plan, err := g.DevLinks("app", nil)
	must(t, err)
	if plan.WorkFile != "dev.go.work" {
		t.Fatalf("work file = %s, want dev.go.work beside the tracked go.work", plan.WorkFile)
	}
	if work := string(plan.GoWork); !strings.Contains(work, "./cmd") || !strings.Contains(work, "example.com/base => ") {
		t.Fatalf("dev.go.work should keep the tracked uses and add the replace:\n%s", work)
	}
}

func TestDevLinksFindTheInstalledPackage(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json":    `{"name": "web", "private": true, "workspaces": ["ui"]}` + "\n",
		"ui/package.json": `{"name": "ui", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	web := g.Project("web").Dir
	plan, err := g.DevLinks("web", nil)
	must(t, err)
	if len(plan.Npm) != 0 || len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "@acme/kit is not installed") {
		t.Fatalf("before install: npm = %v, warnings = %v", plan.Npm, plan.Warnings)
	}

	entry := filepath.Join(web, "node_modules", "@acme", "kit")
	must(t, os.MkdirAll(entry, 0o755))
	plan, err = g.DevLinks("web", nil)
	must(t, err)
	if len(plan.Npm) != 1 || plan.Npm[0].Path != entry || plan.Npm[0].Target != g.Project("kit").Dir {
		t.Fatalf("npm links = %+v, want %s -> kit's clone", plan.Npm, entry)
	}
	if plan.GoWork != nil {
		t.Fatalf("no Go module is linked, yet go.work = %s", plan.GoWork)
	}
}

func TestDevOnAndOff(t *testing.T) {
	g, err := BuildGraph(cascadeFixture(t))
	must(t, err)
	app := g.Project("app").Dir
	plan, err := g.DevLinks("app", nil)
	must(t, err)
	out := &strings.Builder{}
	_, err = plan.Apply(&Runner{Out: out})
	must(t, err)

	if st, _ := git(app, "status", "--porcelain"); st != "" {
		t.Fatalf("dev on left git status non-empty:\n%s", st)
	}
	cmd := exec.Command("go", "list", "-m", "example.com/base")
	cmd.Dir = app
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOPROXY=off", "GOWORK=")
	got, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(got), "=> "+g.Project("base").Dir) {
		t.Fatalf("go list -m example.com/base in dev mode = %s, %v; want the local clone", got, err)
	}
	if s, err := ReadDevState(app); err != nil || s == nil || len(s.Links) != 2 {
		t.Fatalf("state = %+v, %v", s, err)
	}

	s, err := DevOff(app, &Runner{Out: out})
	must(t, err)
	if s == nil {
		t.Fatal("DevOff found no state")
	}
	if _, err := os.Stat(filepath.Join(app, "go.work")); !os.IsNotExist(err) {
		t.Fatalf("go.work still there after dev off: %v", err)
	}
	if s, err := ReadDevState(app); err != nil || s != nil {
		t.Fatalf("state after dev off = %+v, %v", s, err)
	}
}

func TestDevOnRefusesAForeignGoWork(t *testing.T) {
	g, err := BuildGraph(cascadeFixture(t))
	must(t, err)
	app := g.Project("app").Dir
	must(t, os.WriteFile(filepath.Join(app, "go.work"), []byte("go 1.22\n\nuse .\n"), 0o644))
	plan, err := g.DevLinks("app", nil)
	must(t, err)
	if _, err := plan.Apply(&Runner{Out: io.Discard}); err == nil || !strings.Contains(err.Error(), "dev mode did not write it") {
		t.Fatalf("err = %v", err)
	}
}

func TestDevOnPointsAnInstalledPackageAtTheClone(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	web, kit := g.Project("web").Dir, g.Project("kit").Dir
	store := filepath.Join(web, "node_modules", ".pnpm", "kit")
	must(t, os.MkdirAll(store, 0o755))
	entry := filepath.Join(web, "node_modules", "@acme", "kit")
	must(t, os.MkdirAll(filepath.Dir(entry), 0o755))
	must(t, os.Symlink("../.pnpm/kit", entry))

	plan, err := g.DevLinks("web", nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	if to, _ := os.Readlink(entry); to != kit {
		t.Fatalf("entry points at %q, want %s", to, kit)
	}
	_, err = DevOff(web, &Runner{Out: io.Discard})
	must(t, err)
	if to, _ := os.Readlink(entry); to != "../.pnpm/kit" {
		t.Fatalf("after dev off the entry points at %q, want ../.pnpm/kit", to)
	}
}

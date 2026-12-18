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

func bareRemote(t *testing.T, dir string) {
	t.Helper()
	bare := t.TempDir()
	sh(t, bare, "git init -q --bare")
	sh(t, dir, "git remote set-url origin "+bare+" && git push -q origin main --tags")
}

// devPinFixture: app requires mid v0.2.0, which requires base v0.1.0. Each
// has a bare remote, and app is in dev mode. mid gets an unpushed commit
// before dev on when ahead is set, and after it when moved is set.
func devPinFixture(t *testing.T, ahead, moved bool) (*Graph, string) {
	t.Helper()
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	mid := repo(t, root, "mid", map[string]string{"go.mod": gomod("example.com/mid", "example.com/base v0.1.0")}, "v0.2.0")
	app := repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.2.0")})
	m := manifestFor(t, root)
	for _, d := range []string{base, mid, app} {
		bareRemote(t, d)
	}
	if ahead {
		commitFile(t, mid, "g.go", "feat: more")
	}
	g, err := BuildGraph(m)
	must(t, err)
	plan, err := g.DevLinks("app", nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	if moved {
		commitFile(t, mid, "h.go", "feat: change for app")
	}
	return g, mid
}

func TestDevPinRefusesAnUnpushedClone(t *testing.T) {
	g, _ := devPinFixture(t, false, true)
	_, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: io.Discard}, DevPinOptions{})
	if err == nil || !strings.Contains(err.Error(), "mid") || !strings.Contains(err.Error(), "push HEAD") {
		t.Fatalf("err = %v", err)
	}
}

func TestDevPinGoGetsThePushedHead(t *testing.T) {
	g, mid := devPinFixture(t, false, true)
	sh(t, mid, "git push -q origin main")
	head, _ := git(mid, "rev-parse", "HEAD")
	out := &strings.Builder{}
	subject, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{})
	must(t, err)
	if subject != "Pin dev deps" {
		t.Fatalf("subject = %q", subject)
	}
	for _, want := range []string{"go get example.com/mid@" + head, "go mod tidy", "git commit"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("steps lack %q:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "example.com/base@") {
		t.Errorf("app does not require base, yet it was pinned:\n%s", out)
	}
}

func TestDevPinLeavesARequireAtHead(t *testing.T) {
	g, _ := devPinFixture(t, false, false)
	out := &strings.Builder{}
	subject, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{All: true})
	must(t, err)
	if subject != "" || strings.Contains(out.String(), "go get") {
		t.Fatalf("mid v0.2.0 is mid's HEAD, yet DevPin = %q:\n%s", subject, out)
	}
}

func TestDevPinPicksClonesThatMovedSinceDevOn(t *testing.T) {
	g, mid := devPinFixture(t, true, false)
	sh(t, mid, "git push -q origin main")
	out := &strings.Builder{}
	subject, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{})
	must(t, err)
	if subject != "" {
		t.Fatalf("mid was ahead of v0.2.0 before dev on and has not moved, yet DevPin = %q:\n%s", subject, out)
	}
	for _, opts := range []DevPinOptions{{All: true}, {Only: []string{"mid"}}} {
		out.Reset()
		subject, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, opts)
		must(t, err)
		if subject == "" || !strings.Contains(out.String(), "go get example.com/mid@") {
			t.Fatalf("%+v: DevPin = %q:\n%s", opts, subject, out)
		}
	}
	if _, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{Only: []string{"nope"}}); err == nil {
		t.Fatal("--only on a project that is not linked should fail")
	}
}

func TestDevPinRefusesAnUnreleasedNpmPackage(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	web := g.Project("web").Dir
	must(t, os.MkdirAll(filepath.Join(web, "node_modules", "@acme", "kit"), 0o755))
	plan, err := g.DevLinks("web", nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	_, err = g.DevPin(g.Project("web"), &Runner{DryRun: true, Out: io.Discard}, DevPinOptions{Only: []string{"kit"}})
	if err == nil || !strings.Contains(err.Error(), "@acme/kit has 1 commit(s) since v1.0.0") {
		t.Fatalf("err = %v", err)
	}
}

func TestDevPinNeedsDevMode(t *testing.T) {
	g, err := BuildGraph(cascadeFixture(t))
	must(t, err)
	if _, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: io.Discard}, DevPinOptions{}); err == nil || !strings.Contains(err.Error(), "not in dev mode") {
		t.Fatalf("err = %v", err)
	}
}

func TestDevOnAgainKeepsTheHeadsItRecorded(t *testing.T) {
	g, mid := devPinFixture(t, false, true)
	sh(t, mid, "git push -q origin main")
	plan, err := g.DevLinks("app", nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	out := &strings.Builder{}
	if _, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{}); err != nil || !strings.Contains(out.String(), "go get example.com/mid@") {
		t.Fatalf("after a second dev on, mid no longer counts as moved: %v\n%s", err, out)
	}
}

func TestDevReleaseSeedsTheMovedClones(t *testing.T) {
	for _, moved := range []bool{false, true} {
		g, _ := devPinFixture(t, false, moved)
		g, err := BuildGraph(g.Manifest)
		must(t, err)
		seeds, err := g.DevReleaseSeeds(g.Project("app"), DevPinOptions{})
		must(t, err)
		var names []string
		for _, u := range seeds {
			names = append(names, u.Name)
		}
		want := "app"
		if moved {
			want = "app,mid"
		}
		if got := strings.Join(names, ","); got != want {
			t.Errorf("moved=%v: seeds = %s, want %s", moved, got, want)
		}
	}
}

func TestDevPinPinsAMovedCloneBeforeItsUsers(t *testing.T) {
	g, mid := devPinFixture(t, false, true)
	base := g.Project("base").Dir
	commitFile(t, base, "b.go", "feat: change mid needs")
	sh(t, base, "git push -q origin main")
	sh(t, mid, "git push -q origin main")
	baseHead, _ := git(base, "rev-parse", "HEAD")
	out := &strings.Builder{}
	_, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{})
	must(t, err)
	steps := out.String()
	order := []string{
		"pin mid",
		"go get example.com/base@" + baseHead,
		"git push",
		"pin app",
		"go get example.com/mid@<mid HEAD after its pin>",
	}
	at := 0
	for _, want := range order {
		i := strings.Index(steps[at:], want)
		if i < 0 {
			t.Fatalf("steps lack %q after offset %d:\n%s", want, at, steps)
		}
		at += i + len(want)
	}
}

func TestDevOnWarnsAboutASecondCopyOfAPeer(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	web, kit := g.Project("web").Dir, g.Project("kit").Dir
	must(t, os.WriteFile(filepath.Join(kit, "package.json"), []byte(`{"name": "@acme/kit", "version": "1.0.0", "peerDependencies": {"solid-js": "^1", "react": "^19"}}`+"\n"), 0o644))
	for _, d := range []string{"node_modules/@acme/kit", "node_modules/solid-js", "node_modules/react"} {
		must(t, os.MkdirAll(filepath.Join(web, d), 0o755))
	}
	plan, err := g.DevLinks("web", nil)
	must(t, err)
	got := strings.Join(plan.Warnings, "\n")
	if !strings.Contains(got, "can't find its peer react") || !strings.Contains(got, "can't find its peer solid-js") {
		t.Fatalf("the clone has no node_modules, yet warnings = %q", got)
	}

	must(t, os.MkdirAll(filepath.Join(kit, "node_modules", "solid-js"), 0o755))
	must(t, os.Symlink(filepath.Join(web, "node_modules", "react"), filepath.Join(kit, "node_modules", "react")))
	plan, err = g.DevLinks("web", nil)
	must(t, err)
	got = strings.Join(plan.Warnings, "\n")
	if !strings.Contains(got, "two copies of solid-js") || strings.Contains(got, "react") {
		t.Fatalf("warnings = %q, want only solid-js loading twice", got)
	}
}

func TestDevWatchRunsEachLinkedPackagesWatchScript(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	web, kit := g.Project("web").Dir, g.Project("kit").Dir
	must(t, os.MkdirAll(filepath.Join(web, "node_modules", "@acme", "kit"), 0o755))
	plan, err := g.DevLinks("web", nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)

	cmds, none, err := g.DevWatch(g.Project("web"))
	must(t, err)
	if len(cmds) != 0 || strings.Join(none, ",") != "@acme/kit" {
		t.Fatalf("kit has no scripts: cmds = %+v, none = %v", cmds, none)
	}
	must(t, os.WriteFile(filepath.Join(kit, "package.json"), []byte(`{"name": "@acme/kit", "version": "1.0.0", "scripts": {"build": "tsup", "dev": "tsup --watch"}}`+"\n"), 0o644))
	cmds, _, err = g.DevWatch(g.Project("web"))
	must(t, err)
	if len(cmds) != 1 || cmds[0].Command != "npm run dev" || cmds[0].Dir != kit {
		t.Fatalf("cmds = %+v, want npm run dev in kit", cmds)
	}
}

func TestApplyUsesTheClonesThePlanWasWrittenFrom(t *testing.T) {
	m := cascadeFixture(t)
	app := m.Find("app")
	worktree := filepath.Join(t.TempDir(), "app-feature")
	sh(t, ExpandPath(app.Path), "git worktree add -q "+worktree)
	m2 := *m
	m2.Projects = nil
	for _, s := range m.Projects {
		c := *s
		if c.Name == "app" {
			c.Path = worktree
		}
		m2.Projects = append(m2.Projects, &c)
	}
	g, err := BuildGraph(&m2)
	must(t, err)
	base, _ := g.Get("base")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{base}})
	must(t, err)
	pf, err := g.NewPlanFile(plan, []string{"base"}, false)
	must(t, err)

	notes := pf.usePlanPaths(m)
	if len(notes) != 1 || !strings.Contains(notes[0], "app: using") {
		t.Fatalf("notes = %v", notes)
	}
	if ExpandPath(m.Find("app").Path) != worktree {
		t.Fatalf("app path = %s, want the worktree %s", m.Find("app").Path, worktree)
	}
}

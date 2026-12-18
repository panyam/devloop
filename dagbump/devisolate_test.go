package dagbump

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isoFixture: web1 and web2 both require kit's Go module. kit's origin is a
// local bare repo, so origin/main exists and a push needs no network.
func isoFixture(t *testing.T) (g *Graph, kit string) {
	t.Helper()
	root := t.TempDir()
	kit = repo(t, root, "kit", map[string]string{"go.mod": gomod("example.com/kit")}, "v0.1.0")
	for _, name := range []string{"web1", "web2"} {
		repo(t, root, name, map[string]string{"go.mod": gomod("example.com/"+name, "example.com/kit v0.1.0")})
	}
	var err error
	g, err = BuildGraph(manifestFor(t, root))
	must(t, err)
	sh(t, kit, "git init -q --bare ../origin.git && git remote set-url origin ../origin.git && git push -q origin main")
	return g, kit
}

// devOnIso runs dev on as the command does, and returns the plan.
func devOnIso(t *testing.T, g *Graph, name string) (*DevPlan, []*Isolation) {
	t.Helper()
	isos, err := g.DevIsolations(name, nil)
	must(t, err)
	plan, err := g.DevLinksIsolated(name, nil, isos, &Runner{Out: io.Discard})
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	return plan, isos
}

func linkFor(t *testing.T, plan *DevPlan, project string) *DevLink {
	t.Helper()
	for _, l := range plan.Links {
		if l.Project == project {
			return l
		}
	}
	t.Fatalf("no link for %s", project)
	return nil
}

func TestDevOnGivesASecondRepoItsOwnWorktree(t *testing.T) {
	g, kit := isoFixture(t)
	plan1, isos := devOnIso(t, g, "web1")
	if len(isos) != 0 || linkFor(t, plan1, "kit").Dir != kit {
		t.Fatalf("web1, the first repo in dev mode, isolated %+v; want it linked to %s", isos, kit)
	}
	if isos, _ := g.DevIsolations("web2", nil); len(isos) != 0 {
		t.Fatalf("web2 isolated %+v, though web1 only links kit; want kit shared", isos)
	}
	commitFile(t, kit, "fix.go", "package kit\n")

	plan2, isos := devOnIso(t, g, "web2")
	want := filepath.Join(filepath.Dir(kit), "dev-web2-main")
	if len(isos) != 1 || !strings.Contains(isos[0].Reason, "web1 works in it") {
		t.Fatalf("web2 isolations = %+v, want kit, because web1 works in it", isos)
	}
	l := linkFor(t, plan2, "kit")
	if realDir(l.Dir) != realDir(want) || !l.Worktree {
		t.Fatalf("web2 links kit at %s (worktree %v), want its own worktree %s", l.Dir, l.Worktree, want)
	}
	if b, _ := git(l.Dir, "symbolic-ref", "--short", "HEAD"); b != "dev/web2-main" {
		t.Fatalf("worktree branch = %q, want dev/web2-main", b)
	}
	if !strings.Contains(string(plan2.GoWork), "example.com/kit => "+l.Dir) {
		t.Fatalf("web2's go.work does not point kit at its worktree:\n%s", plan2.GoWork)
	}

	// dev on again keeps the worktree, though web1 links the clone.
	plan2, isos = devOnIso(t, g, "web2")
	if len(isos) != 1 || !isos[0].Exists || linkFor(t, plan2, "kit").Dir != l.Dir {
		t.Fatalf("dev on again: isolations = %+v, want the same worktree kept", isos)
	}
}

func TestDevOnIsolatesADirtyOrOffBranchClone(t *testing.T) {
	for _, tc := range []struct {
		name, setup, reason string
	}{
		{"dirty", "echo '// edit' >> go.mod", "uncommitted changes"},
		{"off branch", "git checkout -q -b feature", "on feature, not main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, kit := isoFixture(t)
			sh(t, kit, tc.setup)
			isos, err := g.DevIsolations("web1", nil)
			must(t, err)
			if len(isos) != 1 || !strings.Contains(isos[0].Reason, tc.reason) {
				t.Fatalf("isolations = %+v, want kit: %s", isos, tc.reason)
			}
			isos, err = g.DevIsolations("web1", map[string]string{"kit": kit})
			must(t, err)
			if len(isos) != 0 {
				t.Fatalf("--to kit still isolated it: %+v", isos)
			}
		})
	}
}

func TestDevOffRemovesAWorktreeWithNothingUnpushed(t *testing.T) {
	g, kit := isoFixture(t)
	devOnIso(t, g, "web1")
	commitFile(t, kit, "fix.go", "package kit\n")
	sh(t, kit, "git push -q origin main")
	plan, _ := devOnIso(t, g, "web2")
	wt := linkFor(t, plan, "kit").Dir
	web2 := g.Project("web2").Dir

	s, err := DevOff(web2, &Runner{Out: io.Discard})
	must(t, err)
	g.RemoveDevWorktrees(s, &Runner{Out: io.Discard})
	if isDir(wt) {
		t.Fatalf("dev off left %s, which held nothing", wt)
	}
	if _, err := git(kit, "rev-parse", "-q", "--verify", "refs/heads/dev/web2-main"); err == nil {
		t.Error("dev off kept dev/web2-main, which has no commits past main")
	}

	plan, _ = devOnIso(t, g, "web2")
	wt = linkFor(t, plan, "kit").Dir
	commitFile(t, wt, "fix2.go", "package kit\n")
	s, err = DevOff(web2, &Runner{Out: io.Discard})
	must(t, err)
	var out strings.Builder
	g.RemoveDevWorktrees(s, &Runner{Out: &out})
	if !isDir(wt) || !strings.Contains(out.String(), "commits on no remote branch") {
		t.Fatalf("dev off with an unpushed commit: worktree kept = %v, said %q", isDir(wt), out.String())
	}

	sh(t, wt, "git push -q origin dev/web2-main")
	g.RemoveDevWorktrees(s, &Runner{Out: io.Discard})
	if isDir(wt) {
		t.Fatal("dev off kept the worktree after its commit was pushed")
	}
	if _, err := git(kit, "rev-parse", "-q", "--verify", "refs/heads/dev/web2-main"); err != nil {
		t.Error("dev off deleted dev/web2-main, whose commit may still need merging")
	}
	if _, err := os.Stat(filepath.Join(kit, "go.mod")); err != nil {
		t.Fatal("the clone itself is gone")
	}
}

// A new worktree of a clone with npm packages needs an install and a build
// before a link to it serves anything.
func TestPrepareNpmInstallsOnceAndBuildsEachPackage(t *testing.T) {
	root := t.TempDir()
	repo(t, root, "kit", map[string]string{
		"pnpm-lock.yaml":    "lockfileVersion: '9.0'\n",
		"package.json":      `{"name": "kit", "private": true}` + "\n",
		"core/package.json": `{"name": "@acme/core", "version": "1.0.0", "scripts": {"build": "tsc"}}` + "\n",
		"ui/package.json":   `{"name": "@acme/ui", "version": "1.0.0"}` + "\n",
		RepoConfigFile:      "npm: [core, ui]\n",
	}, "v1.0.0")
	repo(t, root, "web", map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/core": "^1.0.0", "@acme/ui": "^1.0.0"}}` + "\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	wt := filepath.Join(root, "kit", "main")
	var out strings.Builder
	must(t, g.PrepareNpm(&Isolation{Project: "kit", Dir: wt}, "web", &Runner{DryRun: true, Out: &out}))
	got := out.String()
	if strings.Count(got, "pnpm install --frozen-lockfile") != 1 || strings.Count(got, "run build") != 1 || !strings.Contains(got, "core) pnpm run build") {
		t.Fatalf("steps:\n%s\nwant one pnpm install at the root and one build, in core", got)
	}
}

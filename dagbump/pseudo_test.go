package dagbump

import (
	"bytes"
	"strings"
	"testing"
)

// mid pins base to an untagged commit, as dagbump dev push does.
func pseudoFixture(t *testing.T) *Graph {
	t.Helper()
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "f.go", "feat: new api")
	mid := repo(t, root, "mid", map[string]string{"go.mod": gomod("example.com/mid", "example.com/base v0.1.1-0.20261218000000-abcdefabcdef")}, "v0.2.0")
	commitFile(t, mid, "g.go", "feat: use the new api")
	repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.2.0")})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	return g
}

func TestReleaseRefusesAPseudoVersionRequire(t *testing.T) {
	g := pseudoFixture(t)
	mid, _ := g.Get("mid")
	_, err := g.Release(mid, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Bump: "patch", NoPush: true})
	if err == nil || !strings.Contains(err.Error(), "example.com/base v0.1.1-0.20261218000000-abcdefabcdef") {
		t.Fatalf("err = %v, want a refusal naming the pseudo-version", err)
	}
}

func TestPlanReleasesWhatAPseudoVersionPins(t *testing.T) {
	g := pseudoFixture(t)
	mid, _ := g.Get("mid")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{mid}})
	must(t, err)
	if got, want := planString(plan), "1:base:release 2:mid:release 3:app:update"; got != want {
		t.Fatalf("plan = %q, want %q", got, want)
	}
}

func TestPlanToStopsAtTheTarget(t *testing.T) {
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "f.go", "feat: new api")
	repo(t, root, "mid", map[string]string{"go.mod": gomod("example.com/mid", "example.com/base v0.1.0")}, "v0.2.0")
	repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.2.0")})
	repo(t, root, "other", map[string]string{"go.mod": gomod("example.com/other", "example.com/base v0.1.0")})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	b, _ := g.Get("base")
	a, _ := g.Get("app")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{b}})
	must(t, err)
	if got := planString(plan); !strings.Contains(got, "other") {
		t.Fatalf("without a target the plan should reach other: %s", got)
	}
	plan, err = g.Plan(PlanOptions{Seeds: []*Unit{b}, Target: []*Unit{a}})
	must(t, err)
	if got, want := planString(plan), "1:base:release 2:mid:release 3:app:update"; got != want {
		t.Fatalf("plan = %q, want %q", got, want)
	}
}

// mid pins base to v0.1.1-dev.1, a prerelease dagbump dev push cut.
func devTagFixture(t *testing.T) *Graph {
	t.Helper()
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "f.go", "feat: new api")
	sh(t, base, "git tag v0.1.1-dev.1")
	mid := repo(t, root, "mid", map[string]string{"go.mod": gomod("example.com/mid", "example.com/base v0.1.1-dev.1")}, "v0.2.0")
	commitFile(t, mid, "g.go", "feat: use the new api")
	repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.2.0")})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	return g
}

func TestReleaseRefusesADevPrereleaseRequire(t *testing.T) {
	g := devTagFixture(t)
	mid, _ := g.Get("mid")
	_, err := g.Release(mid, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Bump: "patch", NoPush: true})
	if err == nil || !strings.Contains(err.Error(), "example.com/base v0.1.1-dev.1") {
		t.Fatalf("err = %v, want a refusal naming the dev prerelease", err)
	}
}

func TestPlanReleasesWhatADevPrereleasePins(t *testing.T) {
	g := devTagFixture(t)
	mid, _ := g.Get("mid")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{mid}})
	must(t, err)
	if got, want := planString(plan), "1:base:release 2:mid:release 3:app:update"; got != want {
		t.Fatalf("plan = %q, want %q", got, want)
	}
	if base, _ := g.Get("base"); base.Version != "v0.1.0" {
		t.Errorf("base's version = %s, want v0.1.0: a dev prerelease isn't a release", base.Version)
	}
}

func TestPlanReleasesWhatADevNpmPrereleasePins(t *testing.T) {
	root := t.TempDir()
	kit := repo(t, root, "kit", map[string]string{"package.json": `{"name": "@acme/kit", "version": "1.0.0"}` + "\n"}, "v1.0.0")
	commitFile(t, kit, "index.js", "exports.x = 1;\n")
	sh(t, kit, "git tag v1.0.1-dev.1")
	repo(t, root, "web", map[string]string{
		"package.json": `{"name": "@acme/web", "version": "0.1.0", "dependencies": {"@acme/kit": "1.0.1-dev.1"}}` + "\n",
	}, "v0.1.0")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	web, _ := g.Get("web")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{web}})
	must(t, err)
	if got, want := planString(plan), "1:kit:release 2:web:release"; got != want {
		t.Fatalf("plan = %q, want %q", got, want)
	}
}

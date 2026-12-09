package dagbump

import (
	"fmt"
	"strings"
	"testing"
)

// npmAppFixture: lib kit publishes @acme/kit and has an unreleased commit;
// consumer holds the given files, and depends on kit through them.
func npmAppFixture(t *testing.T, consumer map[string]string, consumerTags ...string) *Graph {
	t.Helper()
	root := t.TempDir()
	kit := repo(t, root, "kit", map[string]string{"package.json": `{"name": "@acme/kit", "version": "1.0.0"}` + "\n"}, "v1.0.0")
	commitFile(t, kit, "index.js", "exports.x = 1;\n")
	repo(t, root, "web", consumer, consumerTags...)
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	return g
}

// planActions renders a plan from kit as "wave:unit:action" in wave order.
func planActions(t *testing.T, g *Graph) string {
	t.Helper()
	seeds, err := g.SeedsFor("kit")
	must(t, err)
	plan, err := g.Plan(PlanOptions{Seeds: seeds})
	must(t, err)
	var out []string
	for _, n := range plan.Nodes {
		out = append(out, fmt.Sprintf("%d:%s:%s", n.Wave, n.Unit.Name, n.Action))
	}
	return strings.Join(out, " ")
}

func TestPlanIncludesPrivateNpmApp(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	if got, want := planActions(t, g), "1:kit:release 2:web:update"; got != want {
		t.Fatalf("plan = %s, want %s", got, want)
	}
	web, _ := g.Get("web")
	if got := strings.Join(g.DependsOn(web), ","); got != "kit" {
		t.Fatalf("web depends on %q, want kit", got)
	}
}

func TestNpmDevDependencies(t *testing.T) {
	dev := `"devDependencies": {"@acme/kit": "^1.0.0"}`
	app := `{"name": "web", "private": true, ` + dev + `}` + "\n"
	lib := `{"name": "@acme/web", "version": "1.0.0", ` + dev + `}` + "\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		tags  []string
		want  string
	}{
		{"app default", map[string]string{"package.json": app}, nil, "1:kit:release 2:web:update"},
		{"app opts out", map[string]string{"package.json": app, RepoConfigFile: "npm_dev_deps: false\n"}, nil, "1:kit:release"},
		{"lib default", map[string]string{"package.json": lib}, []string{"v1.0.0"}, "1:kit:release"},
		{"lib opts in", map[string]string{"package.json": lib, RepoConfigFile: "npm_dev_deps: true\n"}, []string{"v1.0.0"}, "1:kit:release 2:web:release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := planActions(t, npmAppFixture(t, tc.files, tc.tags...)); got != tc.want {
				t.Fatalf("plan = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestPrivateNpmInLibDoesNotForceRelease(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json":          `{"name": "@acme/web", "version": "1.0.0"}` + "\n",
		"examples/package.json": `{"name": "demo", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	}, "v1.0.0")
	if got, want := planActions(t, g), "1:kit:release"; got != want {
		t.Fatalf("plan = %s, want %s", got, want)
	}
}

func TestUnfilled(t *testing.T) {
	pf := &PlanFile{Units: []*PlanUnit{
		{Unit: "a", Action: "release", Bump: "minor", Notes: "n\n"},
		{Unit: "b", Action: "release", Bump: "minor"},
		{Unit: "c", Action: "release", Notes: "n\n"},
		{Unit: "d", Action: "release", Version: "v1.0.0", Notes: "n\n"},
		{Unit: "e", Action: "release", Skip: true},
		{Unit: "f", Action: "release", Status: "done"},
		{Unit: "g", Action: "update"},
	}}
	if got := pf.Unfilled(); got != 2 {
		t.Fatalf("Unfilled = %d, want 2", got)
	}
}

// peerAndDev is a lib whose package.json lists @acme/kit as both a peer and
// a dev dependency, as massrelay does with servicekit-client (issue 87).
func peerAndDev(peer, dev string) map[string]string {
	return map[string]string{"package.json": `{"name": "@acme/web", "version": "1.0.0", "peerDependencies": {"@acme/kit": "` +
		peer + `"}, "devDependencies": {"@acme/kit": "` + dev + `"}}` + "\n"}
}

func kitEdge(t *testing.T, g *Graph) *Edge {
	t.Helper()
	web, err := g.Get("web")
	must(t, err)
	for _, e := range g.Deps[web] {
		if e.Module == "@acme/kit" {
			return e
		}
	}
	t.Fatal("no edge from web to @acme/kit")
	return nil
}

func TestNpmPeerAndDevKeepsBothRanges(t *testing.T) {
	root := t.TempDir()
	kit := repo(t, root, "kit", map[string]string{"package.json": `{"name": "@acme/kit", "version": "1.0.0"}` + "\n"}, "v1.0.0")
	commitFile(t, kit, "index.js", "exports.x = 1;\n")
	repo(t, root, "web", peerAndDev("^0.9.0", "^1.0.0"), "v1.0.0")
	m := manifestFor(t, root)
	// Go map order is random, so load several times: each load must see the peer range.
	for i := 0; i < 10; i++ {
		g, err := BuildGraph(m)
		must(t, err)
		e := kitEdge(t, g)
		if !e.Lagging || !e.Propagates || e.Required != "^0.9.0" {
			t.Fatalf("load %d: lagging %v propagates %v required %q, want a lagging, propagating edge on ^0.9.0", i, e.Lagging, e.Propagates, e.Required)
		}
	}

	g, err := BuildGraph(m)
	must(t, err)
	web, _ := g.Get("web")
	out := &strings.Builder{}
	_, err = g.Update(web, &Runner{DryRun: true, Out: out}, UpdateOptions{NoBuild: true})
	must(t, err)
	inOrder(t, out.String(), "npm install '@acme/kit@^1.0.0' --save-dev", "npm install '@acme/kit@^1.0.0' --save-peer")
}

func TestNpmPeerAndDevAtLatestDoesNotLag(t *testing.T) {
	for i := 0; i < 5; i++ {
		g := npmAppFixture(t, peerAndDev("^1.0.0", "^1.0.0"), "v1.0.0")
		if e := kitEdge(t, g); e.Lagging || !e.Propagates {
			t.Fatalf("lagging %v propagates %v, want a propagating edge that does not lag", e.Lagging, e.Propagates)
		}
		if got, want := planActions(t, g), "1:kit:release 2:web:release"; got != want {
			t.Fatalf("plan = %s, want %s", got, want)
		}
	}
}

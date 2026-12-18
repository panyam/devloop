package dagbump

import (
	"fmt"
	"strings"
	"testing"
)

// In mid's dev mode, a plan from base keeps to base and mid: app, above
// mid, is left for a sweep.
func TestDevScopeKeepsAPlanToTheRepoInDevMode(t *testing.T) {
	g, err := BuildGraph(cascadeFixture(t))
	must(t, err)
	units := func(name string) []*Unit {
		us, err := g.SeedsFor(name)
		must(t, err)
		return us
	}
	mid := g.Project("mid")
	target := g.DevScope(mid, units("base"))
	if len(target) == 0 || target[0].Project != mid {
		t.Fatalf("DevScope(mid, base) = %v, want mid's units", target)
	}
	plan, err := g.Plan(PlanOptions{Seeds: units("base"), Target: target})
	must(t, err)
	var got []string
	for _, n := range plan.Nodes {
		got = append(got, fmt.Sprintf("%s:%s", n.Unit.Name, n.Action))
	}
	if s := strings.Join(got, " "); s != "base:release mid:release" {
		t.Fatalf("plan = %s, want base and mid only", s)
	}

	if target := g.DevScope(mid, units("app")); target != nil {
		t.Fatalf("DevScope(mid, app) = %v; app is above mid, so want no target", target)
	}
	if target := g.DevScope(mid, nil); target != nil {
		t.Fatalf("DevScope with no seeds = %v, want none, as for plan --changed", target)
	}
}

func TestDevDependentsListsEachRepoLinkingAFolder(t *testing.T) {
	g, kit := isoFixture(t)
	devOnIso(t, g, "web1")
	commitFile(t, kit, "fix.go", "package kit\n")
	plan, _ := devOnIso(t, g, "web2")
	wt := linkFor(t, plan, "kit").Dir

	got := g.DevDependents(g.Project("kit"))
	if len(got) != 2 {
		t.Fatalf("dependents = %+v, want web1 and web2", got)
	}
	byRepo := map[string]DevDependent{}
	for _, d := range got {
		byRepo[d.Repo] = d
	}
	if d := byRepo["web1"]; d.Dir != kit || !d.Moved || d.Worktree {
		t.Errorf("web1 = %+v, want the clone, moved, no worktree", d)
	}
	if d := byRepo["web2"]; d.Dir != wt || d.Moved || !d.Worktree {
		t.Errorf("web2 = %+v, want its own worktree %s, not moved", d, wt)
	}
}

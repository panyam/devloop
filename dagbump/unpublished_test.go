package dagbump

import (
	"testing"
)

// web requires @acme/kit ^1.0.0 while kit is tagged v1.1.0. A plan from web
// moves it to 1.1.0 without releasing kit, so npm must already serve 1.1.0.
func TestPlanFlagsAnNpmUpdateNpmDoesNotServe(t *testing.T) {
	root := t.TempDir()
	repo(t, root, "kit", map[string]string{"package.json": `{"name": "@acme/kit", "version": "1.1.0"}` + "\n"}, "v1.0.0", "v1.1.0")
	repo(t, root, "web", map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	seeds, err := g.SeedsFor("web")
	must(t, err)
	plan, err := g.Plan(PlanOptions{Seeds: seeds, Target: seeds})
	must(t, err)

	var asked []string
	got := g.UnpublishedNpm(plan, func(spec string) bool { asked = append(asked, spec); return false })
	if len(got) != 1 || got[0].Unit != "web" || got[0].Package != "@acme/kit" || got[0].Version != "v1.1.0" || got[0].Upstream.Name != "kit" {
		t.Fatalf("UnpublishedNpm = %+v, want web needing @acme/kit v1.1.0 from kit", got)
	}
	if len(asked) != 1 || asked[0] != "@acme/kit@1.1.0" {
		t.Fatalf("asked npm for %v, want [@acme/kit@1.1.0]", asked)
	}
	if got := g.UnpublishedNpm(plan, func(string) bool { return true }); len(got) != 0 {
		t.Fatalf("UnpublishedNpm = %+v with every version on npm, want none", got)
	}
}

func TestPlanSkipsAnNpmUpdateItsPlanReleases(t *testing.T) {
	g := npmAppFixture(t, map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	seeds, err := g.SeedsFor("kit")
	must(t, err)
	plan, err := g.Plan(PlanOptions{Seeds: seeds})
	must(t, err)
	got := g.UnpublishedNpm(plan, func(spec string) bool {
		t.Fatalf("asked npm for %s, which this plan releases", spec)
		return false
	})
	if len(got) != 0 {
		t.Fatalf("UnpublishedNpm = %+v, want none", got)
	}
}

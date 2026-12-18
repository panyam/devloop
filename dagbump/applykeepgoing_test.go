package dagbump

import (
	"path/filepath"
	"strings"
	"testing"
)

// base fails because it moved since the plan. mid waits for base, so it is
// held back. solo depends on neither, so it still releases.
func TestApplyGoesOnPastAFailureToUnitsItDoesNotBlock(t *testing.T) {
	m, root, base, _ := applyFixture(t)
	soloRoot := t.TempDir()
	solo := repo(t, soloRoot, "solo", map[string]string{"go.mod": gomod("example.com/solo"), "solo.go": "package solo\n"}, "v0.1.0")
	commitFile(t, solo, "more.go", "package solo\n\nfunc New() {}\n")
	m.Projects = append(m.Projects, manifestFor(t, soloRoot).Projects...)
	bare := filepath.Join(root, "remotes", "solo.git")
	sh(t, root, "git init -q --bare -b main "+bare)
	sh(t, solo, "git remote set-url origin "+bare+" && git push -q origin main --tags && git fetch -q origin && git remote set-head origin main")

	g, err := BuildGraph(m)
	must(t, err)
	var seeds []*Unit
	for _, name := range []string{"base", "solo"} {
		us, err := g.SeedsFor(name)
		must(t, err)
		seeds = append(seeds, us...)
	}
	plan, err := g.Plan(PlanOptions{Seeds: seeds})
	must(t, err)
	pf, err := g.NewPlanFile(plan, []string{"base", "solo"}, false)
	must(t, err)
	path := filepath.Join(t.TempDir(), DefaultPlanFile)
	must(t, pf.Save(path))
	pf, err = LoadPlanFile(path)
	must(t, err)
	for _, pu := range pf.Units {
		pu.Bump, pu.Notes = "patch", "notes\n"
	}
	commitFile(t, base, "late.go", "package base\n")
	sh(t, base, "git push -q origin main")

	err = Apply(m, pf, ApplyOptions{Out: &strings.Builder{}})
	if err == nil || !strings.Contains(err.Error(), "base: base moved") || !strings.Contains(err.Error(), "held back 1 unit") {
		t.Fatalf("err = %v, want base's failure, holding back mid", err)
	}
	pf, _ = LoadPlanFile(path)
	got := map[string]*PlanUnit{}
	for _, pu := range pf.Units {
		got[pu.Unit] = pu
	}
	if pu := got["solo"]; pu.Status != "done" || pu.Released != "v0.1.1" {
		t.Errorf("solo: status %s released %q, want done at v0.1.1", pu.Status, pu.Released)
	}
	if pu := got["base"]; pu.Status != "failed" {
		t.Errorf("base: status %s, want failed", pu.Status)
	}
	if pu := got["mid"]; pu.Status != "pending" || !strings.Contains(pu.Error, "waits for base") {
		t.Errorf("mid: status %s error %q, want pending, waiting for base", pu.Status, pu.Error)
	}
}

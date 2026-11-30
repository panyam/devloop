package dagbump

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFillNotesOmitsSkippedUnits(t *testing.T) {
	m, _, _, _ := applyFixture(t)
	pf, _ := writePlan(t, m, "base")
	pf.Units[0].Skip, pf.Units[0].Bump = true, "minor"
	dir := t.TempDir()
	agent := `cp "$DAGBUMP_CONTEXT" ` + dir + `/"$DAGBUMP_UNIT".json; echo notes`
	must(t, FillNotes(pf, NotesOptions{Agent: agent, Out: &strings.Builder{}}))
	if _, err := os.Stat(filepath.Join(dir, "base.json")); err == nil {
		t.Errorf("the agent ran for the skipped unit")
	}
	data, err := os.ReadFile(filepath.Join(dir, "mid.json"))
	must(t, err)
	var ctx struct {
		Planned  map[string]string `json:"planned_versions"`
		WaitsFor []string          `json:"waits_for"`
	}
	must(t, json.Unmarshal(data, &ctx))
	if _, ok := ctx.Planned["base"]; ok || len(ctx.WaitsFor) != 0 {
		t.Errorf("mid's context still expects base: planned %v, waits_for %v", ctx.Planned, ctx.WaitsFor)
	}
}

// base <- mid <- app, with unreleased commits in base and mid.
func holdFixture(t *testing.T) *Manifest {
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "f.go", "feat: base")
	mid := repo(t, root, "mid", map[string]string{"go.mod": gomod("example.com/mid", "example.com/base v0.1.0")}, "v0.2.0")
	commitFile(t, mid, "f.go", "feat: mid")
	repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.2.0")})
	return manifestFor(t, root)
}

func TestPlanHoldCountsUnitAtItsTag(t *testing.T) {
	m := holdFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	base, _ := g.Get("base")
	mid, _ := g.Get("mid")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{base, mid}, Hold: map[string]bool{"base": true}})
	must(t, err)
	if got := planString(plan); got != "1:base:release 2:mid:release 3:app:update" {
		t.Fatalf("plan = %q", got)
	}
	if !plan.Nodes[0].Held {
		t.Errorf("base is not marked held")
	}
	if got := strings.Join(plan.Nodes[1].Reasons, "; "); strings.Contains(got, "base") || len(plan.Nodes[1].Updates) != 0 {
		t.Errorf("mid still waits on base: reasons %q, updates %d", got, len(plan.Nodes[1].Updates))
	}
	pf, err := g.NewPlanFile(plan, nil, false)
	must(t, err)
	if !pf.Units[0].Skip || len(pf.Units[1].WaitsFor) != 0 {
		t.Errorf("plan file: base skip %v, mid waits_for %v", pf.Units[0].Skip, pf.Units[1].WaitsFor)
	}

	// Held alone, base pulls nothing in.
	plan, err = g.Plan(PlanOptions{Seeds: []*Unit{base}, Hold: map[string]bool{"base": true}})
	must(t, err)
	if got := planString(plan); got != "1:base:release" {
		t.Fatalf("held seed plan = %q", got)
	}
}

func TestCarryPlan(t *testing.T) {
	m, _, base, _ := applyFixture(t)
	old, _ := writePlan(t, m, "base")
	notes := "Why this exists.\n\n### Added\n\n- one\n\n```\ncode\n\nmore\n```\n"
	old.Units[0].Bump, old.Units[0].Notes = "minor", notes
	old.Units[1].Version, old.Units[1].Notes, old.Units[1].Skip = "v0.3.0", "mid notes\n", true

	commitFile(t, base, "late.go", "package base\n")
	g, err := BuildGraph(m)
	must(t, err)
	if held := old.Held(g); !held["mid"] || held["base"] {
		t.Errorf("held = %v", held)
	}
	pf, _ := writePlan(t, m, "base")
	msgs := strings.Join(pf.CarryFrom(old, "old.plan"), "\n")
	b, mid := pf.Units[0], pf.Units[1]
	if b.Notes != notes || b.Bump != "minor" {
		t.Errorf("base notes not carried byte for byte: bump %q\n%q", b.Bump, b.Notes)
	}
	if !strings.Contains(strings.Join(b.Warnings, "\n"), "package base") || !strings.Contains(msgs, "base: carried") {
		t.Errorf("base's new commit is not flagged: warnings %v\n%s", b.Warnings, msgs)
	}
	if mid.Notes != "mid notes\n" || mid.Version != "v0.3.0" || !mid.Skip {
		t.Errorf("mid not carried: %+v", mid)
	}

	// A commit the old plan saw is gone: carry nothing.
	old.Units[0].Commits = append(old.Units[0].Commits, "deadbeef gone")
	pf, _ = writePlan(t, m, "base")
	msgs = strings.Join(pf.CarryFrom(old, "old.plan"), "\n")
	if pf.Units[0].Notes != "" || !strings.Contains(msgs, "base: not carried") {
		t.Errorf("base carried across a changed commit set: %q\n%s", pf.Units[0].Notes, msgs)
	}

	// Released since: the current version moved.
	old.Units[1].Current = "v0.0.9"
	pf, _ = writePlan(t, m, "base")
	if pf.CarryFrom(old, "old.plan"); pf.Units[1].Notes != "" || old.Held(g)["mid"] {
		t.Errorf("mid carried across a release")
	}
}

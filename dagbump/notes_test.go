package dagbump

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNotesNextAndSet(t *testing.T) {
	m, _, _, _ := applyFixture(t)
	pf, path := writePlan(t, m, "base")
	pu := pf.NextForNotes()
	if pu == nil || pu.Unit != "base" {
		t.Fatalf("next = %+v, want base", pu)
	}
	prompt, _, err := pf.NotesPrompt("base")
	must(t, err)
	if !strings.Contains(prompt, strings.Fields(pu.Commits[0])[0]) {
		t.Errorf("base prompt lacks its commit:\n%s", prompt)
	}
	must(t, pf.SetNotes("base", "---\nbump: minor\n---\nBase notes.\n"))
	disk, err := LoadPlanFile(path)
	must(t, err)
	if disk.Units[0].Bump != "minor" || disk.Units[0].Notes != "Base notes.\n" {
		t.Fatalf("base on disk: bump %q notes %q", disk.Units[0].Bump, disk.Units[0].Notes)
	}

	if pu = pf.NextForNotes(); pu == nil || pu.Unit != "mid" {
		t.Fatalf("next = %+v, want mid", pu)
	}
	_, ctx, err := pf.NotesPrompt("mid")
	must(t, err)
	var c struct {
		Planned map[string]string `json:"planned_versions"`
	}
	must(t, json.Unmarshal(ctx, &c))
	if c.Planned["base"] != "v0.2.0" {
		t.Errorf("mid's planned_versions = %v", c.Planned)
	}
	must(t, pf.SetNotes("mid", "Mid notes.\n"))
	if pu = pf.NextForNotes(); pu != nil {
		t.Fatalf("next = %s, want none", pu.Unit)
	}
	if p := pf.Resolve(false); len(p) != 1 || !strings.Contains(p[0], "mid: needs bump") {
		t.Errorf("problems = %v", p)
	}
}

func TestSetNotesRefuses(t *testing.T) {
	m, _, _, _ := applyFixture(t)
	pf, _ := writePlan(t, m, "base")
	pf.Units[1].Skip = true
	for unit, reply := range map[string]string{
		"nosuch": "x",
		"mid":    "x",
		"base":   "---\nbump: huge\n---\nx",
	} {
		if err := pf.SetNotes(unit, reply); err == nil {
			t.Errorf("SetNotes(%s) accepted %q", unit, reply)
		}
	}
	if pf.Units[0].Notes != "" || pf.Units[0].Bump != "" {
		t.Errorf("a refused reply changed base: %+v", pf.Units[0])
	}
}

func TestNotesContextCountsCommits(t *testing.T) {
	m, _, base, _ := applyFixture(t)
	for i := 0; i < 9; i++ {
		commitFile(t, base, "f"+string(rune('a'+i))+".go", "fix: thing "+string(rune('a'+i)))
	}
	commitFile(t, base, "README.md", "docs: readme")
	commitFile(t, base, "x.txt", "chore: tidy")
	commitFile(t, base, "y.txt", "deps: bump other v1.2.0")
	pf, _ := writePlan(t, m, "base")
	prompt, ctx, err := pf.NotesPrompt("base")
	must(t, err)
	var c struct {
		Counted int `json:"counted_commits"`
	}
	must(t, json.Unmarshal(ctx, &c))
	if c.Counted != 10 {
		t.Errorf("counted_commits = %d, want 10 (13 commits, 3 not counted)", c.Counted)
	}
	if !strings.Contains(prompt, "counted_commits is more than 10") {
		t.Errorf("prompt lacks the commit-count rule:\n%s", prompt)
	}
}

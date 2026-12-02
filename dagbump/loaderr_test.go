package dagbump

import (
	"path/filepath"
	"strings"
	"testing"
)

// base releases fine; kit's .dagbump.yaml has a regex with no capture group,
// so kit fails to load and gets no units.
func loadErrFixture(t *testing.T) *Graph {
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "a.go", "feat: first")
	repo(t, root, "kit", kitFiles("modules: [.]\nversion_files: [{file: Dockerfile, match: 'VERSION=\\S+'}]\n"), "v0.1.0")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	return g
}

func TestNotLoadedProjectsAreReported(t *testing.T) {
	g := loadErrFixture(t)
	const want = "one capture group"

	var names []string
	for _, p := range g.NotLoaded() {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "kit" {
		t.Errorf("NotLoaded = %v, want [kit]", names)
	}

	s, err := g.Status()
	must(t, err)
	found := false
	for _, w := range s.Warnings {
		if w.Project == "kit" && strings.Contains(w.Text, "load error") && strings.Contains(w.Text, want) {
			found = true
		}
	}
	if !found {
		t.Errorf("status warnings have no load error for kit: %+v", s.Warnings)
	}

	plan, err := g.Plan(PlanOptions{Changed: true})
	must(t, err)
	pf, err := g.NewPlanFile(plan, nil, true)
	must(t, err)
	path := filepath.Join(t.TempDir(), "dagbump.plan")
	must(t, pf.Save(path))
	back, err := LoadPlanFile(path)
	must(t, err)
	if len(back.NotLoaded) != 1 || !strings.HasPrefix(back.NotLoaded[0], "kit: ") || !strings.Contains(back.NotLoaded[0], want) {
		t.Errorf("not_loaded = %q, want one entry for kit", back.NotLoaded)
	}
}

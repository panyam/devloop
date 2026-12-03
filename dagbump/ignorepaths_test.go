package dagbump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func unreleasedSubjects(t *testing.T, m *Manifest, unit string) []string {
	t.Helper()
	g, err := BuildGraph(m)
	must(t, err)
	u, err := g.Get(unit)
	must(t, err)
	var s []string
	for _, c := range u.Unreleased {
		s = append(s, c.Subject)
	}
	return s
}

func TestIgnorePathsDropDocsOnlyCommits(t *testing.T) {
	root := t.TempDir()
	dir := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, dir, "NEXTSTEPS.md", "Checkpoint: notes")
	commitFile(t, dir, "docs/guide/README.md", "docs: guide")
	commitFile(t, dir, ".gitattributes", "Checkpoint: union merge")
	m := manifestFor(t, root)

	if got := unreleasedSubjects(t, m, "base"); len(got) != 3 {
		t.Fatalf("without ignore_paths: unreleased = %q, want 3 commits", got)
	}

	m.IgnorePaths = []string{"**/*.md", ".gitattributes"}
	if got := unreleasedSubjects(t, m, "base"); len(got) != 0 {
		t.Fatalf("docs-only commits still unreleased: %q", got)
	}

	// A commit that touches code and docs still counts.
	must(t, os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("x\n"), 0o644))
	commitFile(t, dir, "f.go", "Checkpoint: fix and docs")
	if got := strings.Join(unreleasedSubjects(t, m, "base"), ","); got != "Checkpoint: fix and docs" {
		t.Fatalf("mixed commit: unreleased = %q", got)
	}
}

func TestRepoConfigIgnorePathsAddToManifest(t *testing.T) {
	root := t.TempDir()
	dir := repo(t, root, "base", map[string]string{
		"go.mod":       gomod("example.com/base"),
		RepoConfigFile: "ignore_paths: ['notes/**']\n",
	}, "v0.1.0")
	commitFile(t, dir, "notes/2026/today.txt", "notes: today")
	commitFile(t, dir, "README.md", "docs: readme")
	m := manifestFor(t, root)
	m.IgnorePaths = []string{"*.md"}
	if got := unreleasedSubjects(t, m, "base"); len(got) != 0 {
		t.Fatalf("unreleased = %q, want none", got)
	}
}

func TestIgnorePathsInModuleChanged(t *testing.T) {
	m, dir := kitRepo(t, "versioning: changed\nmodules: [., ext/*]\n")
	commitFile(t, dir, "ext/a/README.md", "docs: a")
	m.IgnorePaths = []string{"**/*.md"}
	g, err := BuildGraph(m)
	must(t, err)
	p := g.Project("kit")
	for _, mod := range p.Modules {
		if mod.Dir != "ext/a" {
			continue
		}
		changed, err := p.ModuleChanged(mod)
		must(t, err)
		if changed {
			t.Error("ext/a counts as changed after a docs-only commit")
		}
	}
}

func TestIgnorePathsValidation(t *testing.T) {
	for body, want := range map[string]string{
		"ignore_paths: ['/abs/*.md']\n": "relative to the repo root",
		"ignore_paths: [':(top)x']\n":   "relative to the repo root",
		"ignore_paths: ['']\n":          "empty",
		"ignore_paths: ['[a-']\n":       "[a-",
	} {
		path := filepath.Join(t.TempDir(), "m.yml")
		must(t, os.WriteFile(path, []byte(body+"projects: []\n"), 0o644))
		if _, err := LoadManifest(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("manifest %s: err = %v, want %q", strings.TrimSpace(body), err, want)
		}
	}

	root := t.TempDir()
	repo(t, root, "base", map[string]string{
		"go.mod":       gomod("example.com/base"),
		RepoConfigFile: "ignore_paths: ['/abs']\n",
	}, "v0.1.0")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	nl := g.NotLoaded()
	if len(nl) != 1 || !strings.Contains(nl[0].LoadErr.Error(), "ignore_paths") {
		t.Fatalf("bad repo ignore_paths: not loaded = %v", nl)
	}
}

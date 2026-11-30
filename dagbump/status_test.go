package dagbump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// base: v0.2.0 plus one unreleased commit. mid requires base v0.1.0, so it
// lags. app has an uncommitted change.
func statusFixture(t *testing.T) *Manifest {
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "a.go", "feat: first")
	sh(t, base, "git tag v0.2.0")
	commitFile(t, base, "b.go", "fix: second")
	repo(t, root, "mid", map[string]string{
		"go.mod":     gomod("example.com/mid", "example.com/base v0.1.0"),
		"cmd/go.mod": gomod("example.com/mid/cmd", "example.com/base v0.1.0"),
	}, "v0.3.0")
	app := repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.3.0")})
	must(t, os.WriteFile(filepath.Join(app, "go.mod"), []byte(gomod("example.com/app", "example.com/mid v0.3.0")+"\n// wip\n"), 0o644))
	return manifestFor(t, root)
}

func TestStatus(t *testing.T) {
	g, err := BuildGraph(statusFixture(t))
	must(t, err)
	s, err := g.Status()
	must(t, err)
	if len(s.Unreleased) != 1 || s.Unreleased[0].Unit != "base" || len(s.Unreleased[0].Commits) != 1 {
		t.Errorf("unreleased = %+v", s.Unreleased)
	}
	if len(s.Lagging) != 1 || s.Lagging[0].Unit != "mid" || strings.Join(s.Lagging[0].Deps, "; ") != "base v0.1.0 -> v0.2.0" {
		t.Errorf("lagging = %+v", s.Lagging)
	}
	if len(s.Warnings) != 1 || s.Warnings[0].Project != "app" || s.Warnings[0].Text != "has uncommitted changes" {
		t.Errorf("warnings = %+v", s.Warnings)
	}
	if s.Releases != 2 || s.Waves != 3 {
		t.Errorf("plan --changed: %d releases in %d waves, want 2 in 3", s.Releases, s.Waves)
	}

	var text strings.Builder
	s.WriteText(&text)
	for _, want := range []string{"1 library has unreleased commits", "base", "v0.2.0", "fix: second",
		"mid: base v0.1.0 -> v0.2.0", "app: has uncommitted changes", "would release 2 units in 3 waves"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, text.String())
		}
	}
	var md strings.Builder
	s.WriteMarkdown(&md)
	for _, want := range []string{"| base | v0.2.0 | 1 | fix: second |", "| mid | base v0.1.0 -> v0.2.0 |",
		"- app: has uncommitted changes", "<details>", "wave 1", "release  base"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown lacks %q:\n%s", want, md.String())
		}
	}
}

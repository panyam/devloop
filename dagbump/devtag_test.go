package dagbump

import (
	"io"
	"strings"
	"testing"
)

func TestDevTagCutsTheNextPatchsDevPrerelease(t *testing.T) {
	g, _ := devPinFixture(t, false, false)
	app := g.Project("app").Dir
	sh(t, app, "git tag v0.3.0 && git push -q origin main --tags")
	g, err := BuildGraph(g.Manifest)
	must(t, err)
	out := &strings.Builder{}
	vers, err := g.DevTag(g.Project("app"), &Runner{DryRun: true, Out: out})
	must(t, err)
	if vers["app"] != "v0.3.1-dev.1" || !strings.Contains(out.String(), "dev release app v0.3.1-dev.1") {
		t.Fatalf("versions = %v, want app at v0.3.1-dev.1:\n%s", vers, out)
	}
}

// mid moved since dev on, and dagbump push hasn't pinned it. A tag now
// would build against a link CI doesn't have.
func TestDevTagRefusesUntilDevCheckPasses(t *testing.T) {
	g, _ := devPinFixture(t, false, true)
	app := g.Project("app").Dir
	sh(t, app, "git tag v0.3.0 && git push -q origin main --tags")
	_, err := g.DevTag(g.Project("app"), &Runner{DryRun: true, Out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "run dagbump push first") {
		t.Fatalf("err = %v", err)
	}
}

func TestDevTagNeedsDevMode(t *testing.T) {
	g, err := BuildGraph(cascadeFixture(t))
	must(t, err)
	_, err = g.DevTag(g.Project("mid"), &Runner{DryRun: true, Out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "not in dev mode") {
		t.Fatalf("err = %v", err)
	}
}

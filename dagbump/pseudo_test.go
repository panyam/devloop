package dagbump

import (
	"bytes"
	"strings"
	"testing"
)

// mid pins base to an untagged commit, as dagbump dev push does.
func pseudoFixture(t *testing.T) *Graph {
	t.Helper()
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base")}, "v0.1.0")
	commitFile(t, base, "f.go", "feat: new api")
	mid := repo(t, root, "mid", map[string]string{"go.mod": gomod("example.com/mid", "example.com/base v0.1.1-0.20261218000000-abcdefabcdef")}, "v0.2.0")
	commitFile(t, mid, "g.go", "feat: use the new api")
	repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app", "example.com/mid v0.2.0")})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	return g
}

func TestReleaseRefusesAPseudoVersionRequire(t *testing.T) {
	g := pseudoFixture(t)
	mid, _ := g.Get("mid")
	_, err := g.Release(mid, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Bump: "patch", NoPush: true})
	if err == nil || !strings.Contains(err.Error(), "example.com/base v0.1.1-0.20261218000000-abcdefabcdef") {
		t.Fatalf("err = %v, want a refusal naming the pseudo-version", err)
	}
}

func TestPlanReleasesWhatAPseudoVersionPins(t *testing.T) {
	g := pseudoFixture(t)
	mid, _ := g.Get("mid")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{mid}})
	must(t, err)
	if got, want := planString(plan), "1:base:release 2:mid:release 3:app:update"; got != want {
		t.Fatalf("plan = %q, want %q", got, want)
	}
}

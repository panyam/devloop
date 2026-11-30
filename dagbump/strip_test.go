package dagbump

import (
	"bytes"
	"strings"
	"testing"
)

// ext/a requires the root module with no replace for it, so step 2 adds one.
func stripFixture(t *testing.T) (*Manifest, string) {
	root := t.TempDir()
	dir := repo(t, root, "kit", map[string]string{
		".dagbump.yaml": "modules: [., ext/a]\nnpm: []\nstrip_replaces: true\n",
		"go.mod":        gomod("example.com/kit"),
		"kit.go":        "package kit\n",
		"ext/a/go.mod":  gomod("example.com/kit/ext/a", "example.com/kit v0.1.0"),
		"ext/a/a.go":    "package a\n\nimport _ \"example.com/kit\"\n",
	}, "v0.1.0", "ext/a/v0.1.0")
	commitFile(t, dir, "more.go", "package kit\n")
	return manifestFor(t, root), dir
}

func TestStripReplacesDropsAddedReplace(t *testing.T) {
	m, dir := stripFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("kit")
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor", NoPush: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if gm := gitOut(t, dir, "show", "v0.2.0:ext/a/go.mod"); strings.Contains(gm, "replace") {
		t.Errorf("ext/a/go.mod at the tag keeps a replace:\n%s", gm)
	}
	if gm := gitOut(t, dir, "show", "HEAD:ext/a/go.mod"); !strings.Contains(gm, "replace example.com/kit => ../..") {
		t.Errorf("ext/a/go.mod on the branch lost its replace:\n%s", gm)
	}
}

func TestStripReplacesDryRunListsAddedReplace(t *testing.T) {
	m, _ := stripFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("kit")
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{DryRun: true, Out: out}, ReleaseOptions{Bump: "minor", NoPush: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "-dropreplace=example.com/kit") {
		t.Errorf("dry run does not drop the replace step 2 adds:\n%s", out)
	}
}

func TestStripReplacesDropsHookReplace(t *testing.T) {
	root := t.TempDir()
	dir := repo(t, root, "kit", map[string]string{
		".dagbump.yaml": "modules: [.]\nnpm: []\nstrip_replaces: true\nhooks: {pre_tag: ['go mod edit -replace=example.com/other=../other']}\n",
		"go.mod":        gomod("example.com/kit"),
		"kit.go":        "package kit\n",
	}, "v0.1.0")
	commitFile(t, dir, "more.go", "package kit\n")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	u, _ := g.Get("kit")
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor", NoPush: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if gm := gitOut(t, dir, "show", "v0.2.0:go.mod"); strings.Contains(gm, "replace") {
		t.Errorf("go.mod at the tag keeps the hook's replace:\n%s", gm)
	}
}

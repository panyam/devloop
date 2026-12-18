package dagbump

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// sharedFixture: kit holds core and ui, and ui's own node_modules points
// at a published core. web1 and web2 both use ui and core.
func sharedFixture(t *testing.T) (g *Graph, entry, published, core string) {
	t.Helper()
	root := t.TempDir()
	kit := repo(t, root, "kit", map[string]string{
		"package.json":      `{"name": "kit", "private": true}` + "\n",
		"core/package.json": `{"name": "@acme/core", "version": "1.0.0"}` + "\n",
		"ui/package.json":   `{"name": "@acme/ui", "version": "1.0.0", "devDependencies": {"@acme/core": "^0.1.0"}}` + "\n",
		RepoConfigFile:      "npm: [core, ui]\n",
	}, "v1.0.0")
	for _, name := range []string{"web1", "web2"} {
		web := repo(t, root, name, map[string]string{
			"package.json": `{"name": "` + name + `", "private": true, "dependencies": {"@acme/ui": "^1.0.0", "@acme/core": "^1.0.0"}}` + "\n",
		})
		mkdirs(t, web, "node_modules/@acme/ui", "node_modules/@acme/core")
	}
	var err error
	g, err = BuildGraph(manifestFor(t, root))
	must(t, err)
	published = filepath.Join(kit, "node_modules", ".pnpm", "core@0.1.0")
	mkdirs(t, kit, "node_modules/.pnpm/core@0.1.0", "ui/node_modules/@acme")
	entry = filepath.Join(kit, "ui", "node_modules", "@acme", "core")
	must(t, os.Symlink(published, entry))
	return g, entry, published, filepath.Join(kit, "core")
}

func devOn(t *testing.T, g *Graph, name string) *DevPlan {
	t.Helper()
	plan, err := g.DevLinks(name, nil)
	must(t, err)
	_, err = plan.Apply(&Runner{Out: io.Discard})
	must(t, err)
	return plan
}

func linkOf(t *testing.T, entry string) string {
	t.Helper()
	got, _ := os.Readlink(entry)
	return got
}

func TestDevOnAgainKeepsItsCloneLinks(t *testing.T) {
	g, entry, _, core := sharedFixture(t)
	devOn(t, g, "web1")
	devOn(t, g, "web1")
	if got := linkOf(t, entry); got != core {
		t.Fatalf("after dev on again, ui's core entry = %q, want kit's core", got)
	}
	s, err := ReadDevState(g.Project("web1").Dir)
	must(t, err)
	found := false
	for _, n := range s.Npm {
		found = found || n.Path == entry
	}
	if !found {
		t.Error("after dev on again, web1's state no longer lists ui's core entry, so dev off would leave it linked")
	}
}

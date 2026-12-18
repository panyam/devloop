package dagbump

import (
	"os"
	"path/filepath"
	"testing"
)

func mkdirs(t *testing.T, root string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		must(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
}

// Two of web's packages link @acme/kit, and both resolve solid-js from web's
// root node_modules. The clone loads its own solid-js, so one pair of
// folders loads twice, and the plan lists it once.
func TestDevOnListsEachSecondCopyOnce(t *testing.T) {
	root := t.TempDir()
	repo(t, root, "kit", map[string]string{
		"package.json": `{"name": "@acme/kit", "version": "1.0.0", "peerDependencies": {"solid-js": "^1"}}` + "\n",
	}, "v1.0.0")
	web := repo(t, root, "web", map[string]string{
		"package.json":      `{"name": "web", "private": true}` + "\n",
		"app1/package.json": `{"name": "app1", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
		"app2/package.json": `{"name": "app2", "private": true, "dependencies": {"@acme/kit": "^1.0.0"}}` + "\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	mkdirs(t, web, "app1/node_modules/@acme/kit", "app2/node_modules/@acme/kit", "node_modules/solid-js")
	mkdirs(t, g.Project("kit").Dir, "node_modules/solid-js")
	plan, err := g.DevLinks("web", nil)
	must(t, err)
	if len(plan.Npm) != 2 || len(plan.Dups) != 1 || plan.Dups[0].Peer != "solid-js" {
		t.Fatalf("links = %d, dups = %+v; want 2 links and solid-js once", len(plan.Npm), plan.Dups)
	}
}

// kit's clone already links @acme/base to base's clone. web has its own
// installed copy of @acme/base, which dev on links to base's clone too. Once
// the links are made, both resolve the same folder, so no copy loads twice.
func TestDevOnPeerCheckSeesThePlannedLinks(t *testing.T) {
	root := t.TempDir()
	base := repo(t, root, "base", map[string]string{
		"package.json": `{"name": "@acme/base", "version": "1.0.0"}` + "\n",
	}, "v1.0.0")
	kit := repo(t, root, "kit", map[string]string{
		"package.json": `{"name": "@acme/kit", "version": "1.0.0", "peerDependencies": {"@acme/base": "^1"}}` + "\n",
	}, "v1.0.0")
	web := repo(t, root, "web", map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/kit": "^1.0.0", "@acme/base": "^1.0.0"}}` + "\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	mkdirs(t, web, "node_modules/@acme/kit", "node_modules/@acme/base")
	mkdirs(t, kit, "node_modules/@acme")
	must(t, os.Symlink(base, filepath.Join(kit, "node_modules", "@acme", "base")))
	plan, err := g.DevLinks("web", nil)
	must(t, err)
	if len(plan.Dups) != 0 {
		t.Fatalf("web and kit both load base's clone after dev on, yet dups = %+v", plan.Dups)
	}
}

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

// kit holds two packages. ui devDepends on core ^0.1.0, so ui's own
// node_modules points at a published core. web links both, and dev on
// links ui's entry to kit's core too; dev off puts it back.
func TestDevOnLinksAClonesOwnDepOnALinkedSibling(t *testing.T) {
	root := t.TempDir()
	kit := repo(t, root, "kit", map[string]string{
		"package.json":      `{"name": "kit", "private": true}` + "\n",
		"core/package.json": `{"name": "@acme/core", "version": "1.0.0"}` + "\n",
		"ui/package.json":   `{"name": "@acme/ui", "version": "1.0.0", "peerDependencies": {"@acme/core": "^1"}, "devDependencies": {"@acme/core": "^0.1.0"}}` + "\n",
		RepoConfigFile:      "npm: [core, ui]\n",
	}, "v1.0.0")
	web := repo(t, root, "web", map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/ui": "^1.0.0", "@acme/core": "^1.0.0"}}` + "\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	mkdirs(t, web, "node_modules/@acme/ui", "node_modules/@acme/core")
	published := filepath.Join(kit, "node_modules", ".pnpm", "core@0.1.0")
	mkdirs(t, kit, "node_modules/.pnpm/core@0.1.0", "ui/node_modules/@acme")
	entry := filepath.Join(kit, "ui", "node_modules", "@acme", "core")
	must(t, os.Symlink(published, entry))

	plan, err := g.DevLinks("web", nil)
	must(t, err)
	if len(plan.Dups) != 0 {
		t.Errorf("ui loads kit's core once linked, yet dups = %+v", plan.Dups)
	}
	_, err = plan.Apply(&Runner{Out: os.Stderr})
	must(t, err)
	if got, _ := os.Readlink(entry); got != filepath.Join(kit, "core") {
		t.Fatalf("ui's core entry = %q, want kit's core", got)
	}
	_, err = DevOff(web, &Runner{Out: os.Stderr})
	must(t, err)
	if got, _ := os.Readlink(entry); got != published {
		t.Fatalf("after dev off, ui's core entry = %q, want %s back", got, published)
	}
}

func writeJSON(t *testing.T, dir, body string) {
	t.Helper()
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(body+"\n"), 0o644))
}

func TestDevOnSummaryGroupsLinksByFolder(t *testing.T) {
	root := t.TempDir()
	kit := repo(t, root, "kit", map[string]string{
		"package.json":      `{"name": "kit", "private": true}` + "\n",
		"core/package.json": `{"name": "@acme/core", "version": "1.0.0"}` + "\n",
		"ui/package.json":   `{"name": "@acme/ui", "version": "1.0.0", "peerDependencies": {"@acme/core": "^1", "solid-js": "^1"}}` + "\n",
		RepoConfigFile:      "npm: [core, ui]\n",
	}, "v1.0.0")
	web := repo(t, root, "web", map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"@acme/ui": "^1.0.0", "@acme/core": "^1.0.0"}}` + "\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	mkdirs(t, web, "node_modules/@acme/ui", "node_modules/@acme/core")
	writeJSON(t, filepath.Join(web, "node_modules", "solid-js"), `{"name": "solid-js", "version": "1.9.18"}`)
	writeJSON(t, filepath.Join(kit, "node_modules", "solid-js"), `{"name": "solid-js", "version": "1.9.17"}`)
	writeJSON(t, filepath.Join(kit, "ui", "node_modules", "@acme", "core"), `{"name": "@acme/core", "version": "0.1.0"}`)

	plan, err := g.DevLinks("web", nil)
	must(t, err)
	want := `dev on web: 1 project(s) linked

  npm    ./       @acme/core → kit/core
                  @acme/ui   → kit/ui
         kit/ui/  @acme/core → kit/core
  hook   wrote .git/hooks/pre-push to run the dev guard
`
	if got := plan.Summary("wrote .git/hooks/pre-push to run the dev guard"); got != want {
		t.Errorf("summary:\n%s\nwant:\n%s", got, want)
	}
	want = `  ! two copies load; have the bundler dedupe them (Vite: resolve.dedupe)
      solid-js  web 1.9.18  kit/ui 1.9.17
`
	if got := plan.Problems(); got != want {
		t.Errorf("problems:\n%s\nwant:\n%s", got, want)
	}
}

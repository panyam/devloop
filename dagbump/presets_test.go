package dagbump

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for f, body := range files {
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755))
		must(t, os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644))
	}
}

func TestExtendsMergesPresets(t *testing.T) {
	shared := t.TempDir()
	writeFiles(t, shared, map[string]string{
		"lib.yaml": "extends: [inner/notes.yaml]\nmodules: [ext/*]\nnpm: [ts]\n" +
			"publish: {npm: none, github_release: false}\nhooks: {pre_tag: [echo lib]}\n",
		"inner/notes.yaml": "notes: {changelog: none}\nhooks: {post_tag: [echo inner]}\n",
	})
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		RepoConfigFile: "extends: [" + filepath.Join(shared, "lib.yaml") + "]\nmodules: [.]\nnpm: []\npublish: {npm: ci}\n",
	})
	c, err := LoadRepoConfig(dir)
	must(t, err)
	if strings.Join(c.Modules, ",") != "." {
		t.Errorf("modules = %v, want the repo's [.]", c.Modules)
	}
	if c.Npm == nil || len(c.Npm) != 0 {
		t.Errorf("npm = %#v, want the repo's explicit []", c.Npm)
	}
	if c.Publish.Npm != "ci" || c.Publish.GitHubRelease == nil || *c.Publish.GitHubRelease {
		t.Errorf("publish = %+v, want npm ci from the repo and github_release false from lib.yaml", c.Publish)
	}
	if !reflect.DeepEqual(c.Hooks, HooksConfig{PreTag: []string{"echo lib"}, PostTag: []string{"echo inner"}}) {
		t.Errorf("hooks = %+v", c.Hooks)
	}
	if c.Notes.Changelog != "none" {
		t.Errorf("notes = %+v, want changelog none from inner/notes.yaml", c.Notes)
	}
	var paths []string
	for _, p := range c.Presets() {
		paths = append(paths, p.Path)
	}
	want := []string{filepath.Join(shared, "lib.yaml"), filepath.Join(shared, "inner", "notes.yaml")}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("presets = %v, want %v", paths, want)
	}
}

func TestExtendsRelativeToRepo(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		RepoConfigFile:   "extends: [presets/a.yaml]\n",
		"presets/a.yaml": "extends: [b.yaml]\n",
		"presets/b.yaml": "versioning: changed\n",
	})
	c, err := LoadRepoConfig(dir)
	must(t, err)
	if c.Versioning != "changed" {
		t.Errorf("versioning = %q, want changed from presets/b.yaml", c.Versioning)
	}
}

func TestExtendsErrors(t *testing.T) {
	deep := map[string]string{RepoConfigFile: "extends: [p1.yaml]\n"}
	for i := 1; i <= 6; i++ {
		deep[filepathf("p%d.yaml", i)] = "extends: [" + filepathf("p%d.yaml", i+1) + "]\n"
	}
	deep["p7.yaml"] = "kind: lib\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"missing": {map[string]string{RepoConfigFile: "extends: [nope.yaml]\n"}, []string{"nope.yaml"}},
		"cycle": {map[string]string{
			RepoConfigFile: "extends: [a.yaml]\n", "a.yaml": "extends: [b.yaml]\n", "b.yaml": "extends: [a.yaml]\n",
		}, []string{"a.yaml", "cycle"}},
		"too deep": {deep, []string{"deeper than"}},
		"bad field": {map[string]string{
			RepoConfigFile: "extends: [a.yaml]\n", "a.yaml": "modules: {x: 1}\n",
		}, []string{"a.yaml"}},
		"bad value": {map[string]string{
			RepoConfigFile: "extends: [a.yaml]\n", "a.yaml": "versioning: sometimes\n",
		}, []string{"a.yaml", "versioning"}},
		"units and modules across files": {map[string]string{
			RepoConfigFile: "extends: [a.yaml]\nmodules: [.]\n", "a.yaml": "units: [{modules: [.]}]\n",
		}, []string{RepoConfigFile, "not both"}},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, tc.files)
		_, err := LoadRepoConfig(dir)
		for _, w := range tc.want {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%s: err = %v, want %q", name, err, w)
			}
		}
	}
}

func filepathf(format string, a ...any) string { return fmt.Sprintf(format, a...) }

func TestReleaseUsesPresetVersionFiles(t *testing.T) {
	root := t.TempDir()
	files := kitFiles("extends: [.dagbump/preset.yaml]\nmodules: [., ext/*]\nnpm: []\n")
	files[".dagbump/preset.yaml"] = "version_files: [VERSION, {file: Dockerfile, match: 'VERSION=(\\S+)'}]\n"
	files["Dockerfile"] = "ARG VERSION=0.1.0\n"
	dir := repo(t, root, "kit", files, "v0.1.0", "ext/a/v0.1.0", "ext/b/v0.1.0")
	commitFile(t, dir, "kit2.go", "package kit\n")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	u, err := g.Get("kit")
	must(t, err)
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor", NoPush: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := gitOut(t, dir, "show", "v0.2.0:Dockerfile"); got != "ARG VERSION=0.2.0" {
		t.Errorf("Dockerfile at the tag = %q", got)
	}
}

func TestApplyRefusesChangedPreset(t *testing.T) {
	m, _, base, _ := applyFixture(t)
	preset := filepath.Join(t.TempDir(), "preset.yaml")
	must(t, os.WriteFile(preset, []byte("notes: {changelog: none}\n"), 0o644))
	commitFile(t, base, RepoConfigFile, "extends: ["+preset+"]\n")
	sh(t, base, "git push -q origin main")
	pf, path := writePlan(t, m, "base")
	if pu := pf.Units[0]; len(pu.Presets) != 1 || pu.Presets[preset] == "" {
		t.Fatalf("base presets in the plan = %v", pu.Presets)
	}
	for _, pu := range pf.Units {
		pu.Bump, pu.Notes = "patch", "notes\n"
	}
	must(t, os.WriteFile(preset, []byte("notes: {changelog: CHANGES.md}\n"), 0o644))
	err := Apply(m, pf, ApplyOptions{Out: &strings.Builder{}})
	if err == nil || !strings.Contains(err.Error(), preset) || !strings.Contains(err.Error(), "changed since the plan") {
		t.Fatalf("err = %v", err)
	}
	pf, _ = LoadPlanFile(path)
	if pf.Units[0].Status != "failed" {
		t.Errorf("base: status %s", pf.Units[0].Status)
	}
}

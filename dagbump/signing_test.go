package dagbump

import (
	"bytes"
	"strings"
	"testing"
)

func dryRelease(t *testing.T, config string) string {
	t.Helper()
	m, dir := kitRepo(t, config)
	commitFile(t, dir, "kit2.go", "package kit\n")
	g, err := BuildGraph(m)
	must(t, err)
	u, err := g.Get("kit")
	must(t, err)
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{Out: out, DryRun: true}, ReleaseOptions{Bump: "minor"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return out.String()
}

func TestReleaseSignsTagsAndCommits(t *testing.T) {
	out := dryRelease(t, "modules: [., ext/*]\nnpm: []\nstrip_replaces: true\nsigning: {tags: true, commits: true}\n")
	for _, want := range []string{
		"git commit -S -q -m 'release: v0.2.0'",
		"git commit -S -q -a -m",
		"git tag -s v0.2.0 -m v0.2.0",
		"git tag -s ext/a/v0.2.0 -m ext/a/v0.2.0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("release steps have no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "git tag -a") || strings.Contains(out, "git commit -q") {
		t.Errorf("release steps still have an unsigned tag or commit:\n%s", out)
	}
	plain := dryRelease(t, "modules: [., ext/*]\nnpm: []\n")
	if strings.Contains(plain, " -S ") || strings.Contains(plain, "git tag -s") {
		t.Errorf("an unsigned config signs:\n%s", plain)
	}
}

func TestUpdateSignsCommit(t *testing.T) {
	m := statusFixture(t)
	mid := ExpandPath(m.Find("mid").Path)
	commitFile(t, mid, RepoConfigFile, "signing: {commits: true}\n")
	g, err := BuildGraph(m)
	must(t, err)
	u, err := g.Get("mid")
	must(t, err)
	out := &bytes.Buffer{}
	if _, err := g.Update(u, &Runner{Out: out, DryRun: true}, UpdateOptions{}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "git commit -S -q -m") {
		t.Errorf("update steps have no signed commit:\n%s", out)
	}
}

func TestReleaseNpmProvenance(t *testing.T) {
	out := dryRelease(t, "modules: [., ext/*]\nnpm: [ts]\npublish: {npm: direct, npm_provenance: true}\n")
	if !strings.Contains(out, "npm publish --provenance") {
		t.Errorf("release steps have no npm publish --provenance:\n%s", out)
	}
}

func TestPlanWarnsAboutProvenance(t *testing.T) {
	for config, want := range map[string]string{
		"publish: {npm: direct, npm_provenance: true}\n": "needs a CI run with OIDC",
		"publish: {npm: ci, npm_provenance: true}\n":     "add --provenance to the workflow",
	} {
		t.Setenv("GITHUB_ACTIONS", "")
		m, dir := kitRepo(t, "modules: [., ext/*]\nnpm: [ts]\n"+config)
		commitFile(t, dir, "kit2.go", "package kit\n")
		pf, _ := writePlan(t, m, "kit")
		if w := strings.Join(pf.Units[0].Warnings, ";"); !strings.Contains(w, want) {
			t.Errorf("%s: warnings = %q, want %q", strings.TrimSpace(config), w, want)
		}
	}
}

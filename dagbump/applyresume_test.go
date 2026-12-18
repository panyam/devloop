package dagbump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A pre-push hook refuses base's release push, as dagbump dev check did for
// agni. The commit and tag are made, and only here. A rerun pushes them and
// finishes the release, without releasing again.
func TestApplyResumesAReleaseItTaggedButCouldNotPush(t *testing.T) {
	m, root, base, _ := applyFixture(t)
	pf, path := writePlan(t, m, "base")
	for _, pu := range pf.Units {
		pu.Bump, pu.Notes = "patch", "notes\n"
		if pu.Unit != "base" {
			pu.Skip = true
		}
	}
	must(t, pf.Save(path))
	allow := filepath.Join(t.TempDir(), "allow")
	hook := filepath.Join(base, ".git", "hooks", "pre-push")
	must(t, os.WriteFile(hook, []byte("#!/bin/sh\n[ -f "+allow+" ] || { echo 'dev check: refused' >&2; exit 1; }\n"), 0o755))

	if err := Apply(m, pf, ApplyOptions{Out: &strings.Builder{}}); err == nil {
		t.Fatal("apply pushed through a hook that refuses")
	}
	remote := filepath.Join(root, "remotes", "base.git")
	if _, err := git(remote, "rev-parse", "-q", "--verify", "refs/tags/v0.1.1"); err == nil {
		t.Fatal("v0.1.1 reached origin despite the hook")
	}
	tagged := gitOut(t, base, "rev-parse", "v0.1.1^{commit}")

	must(t, os.WriteFile(allow, nil, 0o644))
	pf, err := LoadPlanFile(path)
	must(t, err)
	out := &strings.Builder{}
	if err := Apply(m, pf, ApplyOptions{Out: out}); err != nil {
		t.Fatalf("rerun: %v\n%s", err, out)
	}
	pf, _ = LoadPlanFile(path)
	if pu := pf.Units[0]; pu.Status != "done" || pu.Released != "v0.1.1" {
		t.Errorf("base after the rerun: status %s released %q, want done at v0.1.1", pu.Status, pu.Released)
	}
	if got := gitOut(t, remote, "rev-parse", "v0.1.1^{commit}"); got != tagged {
		t.Errorf("origin's v0.1.1 = %s, want the commit tagged before, %s", got, tagged)
	}
	if got := gitOut(t, remote, "rev-parse", "main"); got != gitOut(t, base, "rev-parse", "HEAD") {
		t.Errorf("origin's main = %s, want base's HEAD", got)
	}
	if got := gitOut(t, base, "rev-parse", "HEAD"); got != tagged {
		t.Errorf("base's HEAD = %s, want the tagged commit %s: the rerun released again", got, tagged)
	}
}

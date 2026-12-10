package dagbump

import (
	"bytes"
	"strings"
	"testing"
)

func (f *prFixture) releaseWith(t *testing.T, opts ReleaseOptions) (*ReleasePlan, string, error) {
	t.Helper()
	g, err := BuildGraph(f.m)
	must(t, err)
	u, err := g.Get("base")
	must(t, err)
	u.Project.Remote = "github.com/acme/base"
	out := &bytes.Buffer{}
	rp, err := g.Release(u, &Runner{Out: out}, opts)
	return rp, out.String(), err
}

func TestNextPatch(t *testing.T) {
	f := newPRFixture(t)
	rp, _, err := f.releaseWith(t, ReleaseOptions{NextPatch: true})
	must(t, err)
	if rp == nil || rp.Version != "v0.1.1" {
		t.Fatalf("plan = %+v, want v0.1.1", rp)
	}
	if got := gitOut(t, f.bare, "tag", "-l"); got != "v0.1.0\nv0.1.1" {
		t.Fatalf("remote tags = %q", got)
	}

	rp, out, err := f.releaseWith(t, ReleaseOptions{NextPatch: true})
	if err != nil || rp != nil {
		t.Fatalf("second pass: plan %+v, err %v", rp, err)
	}
	if !strings.Contains(out, "nothing to tag: base has nothing unreleased since v0.1.1") {
		t.Errorf("second pass output:\n%s", out)
	}
	if got := gitOut(t, f.bare, "tag", "-l"); got != "v0.1.0\nv0.1.1" {
		t.Errorf("second pass tagged: %q", got)
	}

	if _, _, err := f.releaseWith(t, ReleaseOptions{NextPatch: true, Bump: "minor"}); err == nil || !strings.Contains(err.Error(), "leave out bump and version") {
		t.Errorf("next-patch with bump: err = %v", err)
	}
}

func TestNoGitHubRelease(t *testing.T) {
	f := newPRFixture(t)
	_, out, err := f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	if n := f.calls(t, "release"); n != 0 {
		t.Errorf("gh release ran %d times:\n%s", n, readText(t, f.log))
	}
	if got := gitOut(t, f.bare, "tag", "-l", "v0.1.1"); got != "v0.1.1" {
		t.Errorf("tag not pushed: %q", got)
	}
	if !strings.Contains(out, "no GitHub release for v0.1.1") {
		t.Errorf("output:\n%s", out)
	}
}

func TestNoGitHubReleaseMakePath(t *testing.T) {
	root := t.TempDir()
	dir := repo(t, root, "base", map[string]string{"go.mod": gomod("example.com/base"), "Makefile": "tag:\n\tgit tag -a $(V) -m $(V)\n"}, "v0.1.0")
	commitFile(t, dir, "f.go", "fix: something")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	u, _ := g.Get("base")
	out := &bytes.Buffer{}
	_, err = g.Release(u, &Runner{DryRun: true, Out: out}, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	if strings.Contains(out.String(), "gh release") || !strings.Contains(out.String(), "git push origin v0.1.1") {
		t.Errorf("dry run:\n%s", out)
	}
}

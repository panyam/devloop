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

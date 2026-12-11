package dagbump

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// npmFixture is a repo publishing @acme/pkg straight to npm, with a commit
// after v0.1.0 and a bare origin. The fake npm and gh log their calls to
// the returned file. npm whoami prints the contents of bin/whoami, npm
// publish fails while bin/fail-publish exists, and npm view answers once
// bin/published exists. gh logs the notes file it is given.
func npmFixture(t *testing.T) (m *Manifest, root, dir, bin, log string) {
	root = t.TempDir()
	dir = repo(t, root, "pkg", map[string]string{
		"package.json": `{"name": "@acme/pkg", "version": "0.1.0"}` + "\n",
		RepoConfigFile: "npm: [.]\npublish: {npm: direct}\n",
	}, "v0.1.0")
	commitFile(t, dir, "feat.txt", "feat: more")
	m = manifestFor(t, root)
	bare := filepath.Join(root, "remotes", "pkg.git")
	sh(t, root, "git init -q --bare -b main "+bare)
	sh(t, dir, "git remote set-url origin "+bare+" && git push -q origin main --tags && git fetch -q origin && git remote set-head origin main")
	bin = t.TempDir()
	log = filepath.Join(bin, "log")
	npm := `#!/bin/sh
echo "npm $*" >> ` + log + `
case "$1" in
whoami) cat ` + filepath.Join(bin, "whoami") + ` 2>/dev/null;;
publish) [ -f ` + filepath.Join(bin, "fail-publish") + ` ] && exit 1; touch ` + filepath.Join(bin, "published") + `;;
view) [ -f ` + filepath.Join(bin, "published") + ` ] || exit 1; echo 0.2.0;;
esac
exit 0
`
	gh := `#!/bin/sh
echo "gh $*" >> ` + log + `
[ "$1 $2" = "release view" ] && exit 1
for a; do [ -f "$a" ] && cat "$a" >> ` + log + `; done
exit 0
`
	must(t, os.WriteFile(filepath.Join(bin, "npm"), []byte(npm), 0o755))
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o755))
	must(t, os.WriteFile(filepath.Join(bin, "whoami"), []byte("acme\n"), 0o644))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return m, root, dir, bin, log
}

func readLog(t *testing.T, log string) string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func pkgPlan(t *testing.T, m *Manifest) (*PlanFile, string) {
	t.Helper()
	pf, path := writePlan(t, m, "pkg")
	must(t, pf.SetNotes("pkg", "---\nbump: minor\n---\nNotes for pkg.\n"))
	must(t, pf.Save(""))
	return pf, path
}

func TestReleaseStopsBeforeTagWhenNpmLoggedOut(t *testing.T) {
	m, root, dir, bin, _ := npmFixture(t)
	must(t, os.Remove(filepath.Join(bin, "whoami")))
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("pkg")
	head := gitOut(t, dir, "rev-parse", "HEAD")
	out := &bytes.Buffer{}
	_, err = g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor"})
	if err == nil || !strings.Contains(err.Error(), "not logged in to npm") || !strings.Contains(err.Error(), "npm login") {
		t.Fatalf("release with no npm login: err = %v\n%s", err, out)
	}
	if got := gitOut(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("release committed before failing the login check")
	}
	if tags := gitOut(t, filepath.Join(root, "remotes", "pkg.git"), "tag", "-l", "v0.2.0"); tags != "" {
		t.Errorf("origin got %s", tags)
	}
}

func TestPnpmLoginErrorNamesPnpmConfig(t *testing.T) {
	m, _, _, bin, _ := npmFixture(t)
	must(t, os.WriteFile(filepath.Join(bin, "pnpm"), []byte("#!/bin/sh\necho 'ERR_PNPM_WHOAMI_FAILED 401 Unauthorized' >&2\nexit 1\n"), 0o755))
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("pkg")
	u.Npm[0].Manager = "pnpm"
	err = checkNpmLogin(u.Project, &Runner{Out: &bytes.Buffer{}}, u.Npm)
	if err == nil || !strings.Contains(err.Error(), "401 Unauthorized") || !strings.Contains(err.Error(), "pnpm login") {
		t.Fatalf("err = %v", err)
	}
}

// apply checks the npm login of every release before its first unit runs.
func TestApplyChecksNpmLoginFirst(t *testing.T) {
	m, _, _, bin, _ := npmFixture(t)
	pf, _ := pkgPlan(t, m)
	must(t, os.WriteFile(filepath.Join(bin, "whoami"), nil, 0o644))
	out := &strings.Builder{}
	err := Apply(m, pf, ApplyOptions{Out: out})
	if err == nil || !strings.Contains(err.Error(), "printed no user") {
		t.Fatalf("apply with no npm login: err = %v\n%s", err, out)
	}
	if strings.Contains(out.String(), "== wave") {
		t.Errorf("apply started a unit before the login check:\n%s", out)
	}
}

// A publish that fails after the push leaves the unit failed; the next
// apply resumes it instead of refusing the moved repo (issue 76).
func TestApplyResumesAfterFailedPublish(t *testing.T) {
	m, root, dir, bin, log := npmFixture(t)
	pf, path := pkgPlan(t, m)
	must(t, os.WriteFile(filepath.Join(bin, "fail-publish"), nil, 0o644))
	if err := Apply(m, pf, ApplyOptions{Out: &strings.Builder{}}); err == nil || !strings.Contains(err.Error(), "npm publish") {
		t.Fatalf("apply with a failing publish: err = %v", err)
	}
	remote := filepath.Join(root, "remotes", "pkg.git")
	tagged := gitOut(t, remote, "rev-parse", "v0.2.0^{commit}")
	must(t, os.Remove(filepath.Join(bin, "fail-publish")))

	pf, err := LoadPlanFile(path)
	must(t, err)
	if pf.Units[0].Status != "failed" {
		t.Fatalf("status after the failed publish = %q", pf.Units[0].Status)
	}
	out := &strings.Builder{}
	if err := Apply(m, pf, ApplyOptions{Out: out}); err != nil {
		t.Fatalf("rerun of apply: %v\n%s", err, out)
	}
	pf, err = LoadPlanFile(path)
	must(t, err)
	if pu := pf.Units[0]; pu.Status != "done" || pu.Released != "v0.2.0" || strings.Join(pu.Tags, " ") != "v0.2.0" {
		t.Errorf("unit after resume: status %s released %s tags %v", pu.Status, pu.Released, pu.Tags)
	}
	if got := gitOut(t, remote, "rev-parse", "v0.2.0^{commit}"); got != tagged {
		t.Errorf("resume moved the tag from %s to %s", tagged, got)
	}
	if n := strings.Count(gitOut(t, dir, "log", "--format=%s"), "release: v0.2.0"); n != 1 {
		t.Errorf("%d release commits, want 1", n)
	}
	l := readLog(t, log)
	if n := strings.Count(l, "npm publish"); n != 2 {
		t.Errorf("%d npm publish calls, want 2 (the failed one and the resume):\n%s", n, l)
	}
	if !strings.Contains(l, "gh release create v0.2.0") || !strings.Contains(l, "Notes for pkg.") {
		t.Errorf("no GitHub release with the tag's notes:\n%s", l)
	}
}

func TestReleaseResume(t *testing.T) {
	m, _, dir, bin, log := npmFixture(t)
	must(t, os.WriteFile(filepath.Join(bin, "fail-publish"), nil, 0o644))
	notes := filepath.Join(t.TempDir(), "notes.md")
	must(t, os.WriteFile(notes, []byte("Why it exists,\nwrapped over two lines.\n\n### Added\n\n- more\n"), 0o644))
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("pkg")
	if _, err := g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Bump: "minor", Notes: notes}); err == nil {
		t.Fatal("release with a failing publish succeeded")
	}
	// Someone published by hand; resume skips npm and makes the GitHub release.
	must(t, os.WriteFile(filepath.Join(bin, "published"), nil, 0o644))
	must(t, os.WriteFile(log, nil, 0o644))
	g, err = BuildGraph(m)
	must(t, err)
	u, _ = g.Get("pkg")
	out := &bytes.Buffer{}
	rp, err := g.Resume(u, &Runner{Out: out}, ReleaseOptions{})
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	if rp.Version != "v0.2.0" || len(rp.Npm) != 1 {
		t.Errorf("resume plan = %+v", rp)
	}
	l := readLog(t, log)
	if strings.Contains(l, "npm publish") || !strings.Contains(out.String(), "@acme/pkg@0.2.0 is already on npm") {
		t.Errorf("resume published a version npm already has:\n%s\n%s", l, out)
	}
	if !strings.Contains(l, "gh release create v0.2.0") || !strings.Contains(l, "Why it exists,\nwrapped over two lines.\n\n### Added") {
		t.Errorf("GitHub release lacks the tag's notes as written:\n%s", l)
	}
	if strings.Contains(gitOut(t, dir, "status", "--porcelain"), "M") {
		t.Errorf("resume left changes in the tree")
	}
}

func TestResumeRefusesUnpushedTag(t *testing.T) {
	m, _, _, _, _ := npmFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("pkg")
	_, err = g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Bump: "minor", NoPush: true})
	must(t, err)
	g, err = BuildGraph(m)
	must(t, err)
	u, _ = g.Get("pkg")
	if _, err := g.Resume(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{}); err == nil || !strings.Contains(err.Error(), "not on origin") {
		t.Fatalf("resume of a local tag: err = %v", err)
	}
	if _, err := g.Resume(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Version: "v0.9.0"}); err == nil || !strings.Contains(err.Error(), "no tag at v0.9.0") {
		t.Fatalf("resume of a missing version: err = %v", err)
	}
}

func TestNpmPublishOTP(t *testing.T) {
	m, _, _, _, _ := npmFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("pkg")
	for _, tc := range []struct {
		otp, cmd, want string
	}{
		{"123456", "op item get npm --otp", "$ npm publish --otp=123456"},
		{"", "op item get npm --otp", `$ npm publish --otp="$(op item get npm --otp)"`},
	} {
		g.Manifest.NpmOtpCmd = tc.cmd
		out := &bytes.Buffer{}
		if _, err := g.Release(u, &Runner{Out: out, DryRun: true}, ReleaseOptions{Bump: "minor", OTP: tc.otp}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("otp %q, cmd %q: no %q in\n%s", tc.otp, tc.cmd, tc.want, out)
		}
	}
}

// A tag-only release, as make tag-next runs from a CI worker with no npm login, leaves a direct
// npm publish to dagbump publish, which checks the login and publishes.
func TestTagOnlyReleaseLeavesNpmToPublish(t *testing.T) {
	m, root, _, bin, log := npmFixture(t)
	must(t, os.Remove(filepath.Join(bin, "whoami")))
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("pkg")
	out := &bytes.Buffer{}
	rp, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	if err != nil || rp == nil || rp.Version != "v0.1.1" {
		t.Fatalf("tag-only release with no npm login: plan %+v, err %v\n%s", rp, err, out)
	}
	if got := gitOut(t, filepath.Join(root, "remotes", "pkg.git"), "tag", "-l", "v0.1.1"); got != "v0.1.1" {
		t.Errorf("origin lacks v0.1.1: %q", got)
	}
	if l := readLog(t, log); strings.Contains(l, "npm whoami") || strings.Contains(l, "npm publish") {
		t.Errorf("a tag-only release ran npm:\n%s", l)
	}
	if !strings.Contains(out.String(), "dagbump publish") {
		t.Errorf("output doesn't say npm waits for dagbump publish:\n%s", out)
	}

	must(t, os.WriteFile(filepath.Join(bin, "whoami"), []byte("acme\n"), 0o644))
	g, err = BuildGraph(m)
	must(t, err)
	u, _ = g.Get("pkg")
	out.Reset()
	if _, err := g.Publish(u, &Runner{Out: out}, ReleaseOptions{}); err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	if l := readLog(t, log); !strings.Contains(l, "npm whoami") || !strings.Contains(l, "npm publish") || !strings.Contains(l, "gh release create v0.1.1") {
		t.Errorf("publish didn't check the login, publish to npm and create the release:\n%s", l)
	}
}

package dagbump

import (
	"bytes"
	"path/filepath"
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
	if got := gitOut(t, f.dir, "tag", "-l", "--format=%(contents)", "v0.1.1"); got != "v0.1.1" {
		t.Errorf("a release with a forge release got generated notes: %q", got)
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

func TestTagOnlyNotes(t *testing.T) {
	f := newPRFixture(t)
	commitFile(t, f.dir, "CHANGELOG.md", "# Changes")
	sh(t, f.dir, `git checkout -q -b feat && echo x > feat.go && git add feat.go && git commit -q -m "feat: inner commit" &&
		git checkout -q main && git merge -q --no-ff feat -m "Merge pull request #12 from acme/feat" -m "Add foo" &&
		echo y > g.go && git add g.go && git commit -q -m "release: not counted"`)
	_, _, err := f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	want := "## Merged\n\n- #12 Add foo\n\n## Commits\n\n"
	got := gitOut(t, f.dir, "tag", "-l", "--format=%(contents)", "v0.1.1")
	if !strings.HasPrefix(got, want) || !strings.Contains(got, "- fix: something (") || !strings.Contains(got, "- # Changes (") {
		t.Errorf("annotation:\n%s", got)
	}
	for _, not := range []string{"inner commit", "release: not counted"} {
		if strings.Contains(got, not) {
			t.Errorf("annotation lists %q:\n%s", not, got)
		}
	}
	if cl := gitOut(t, f.dir, "show", "v0.1.1:CHANGELOG.md"); cl != "# Changes" {
		t.Errorf("generated notes went into the changelog:\n%s", cl)
	}
}

func TestReleaseBefore(t *testing.T) {
	tags := []string{"v0.2.0", "v0.10.0", "v0.11.0-rc.1", "ext/a/v0.12.0", "latest", "v0.9.0"}
	stable := stableReleases(tags, "")
	if got := strings.Join(stable, " "); got != "v0.2.0 v0.10.0 v0.9.0" {
		t.Errorf("stable root releases: %q", got)
	}
	for v, want := range map[string]string{"v0.11.0": "v0.10.0", "v0.10.0": "v0.9.0", "v0.2.0": ""} {
		if got := releaseBefore(stable, "", v); got != want {
			t.Errorf("before %s: %q, want %q", v, got, want)
		}
	}
	if got := releaseBefore(stableReleases(tags, "ext/a"), "ext/a", "v0.13.0"); got != "ext/a/v0.12.0" {
		t.Errorf("ext/a: %q", got)
	}
}

func TestReleases(t *testing.T) {
	f := newPRFixture(t)
	g, err := BuildGraph(f.m)
	must(t, err)
	u, _ := g.Get("base")
	p := u.Project

	p.Remote = "github.com/acme/base"
	f.set(t, "releases", "v0.1.0\nv0.0.9")
	if got, err := forgeFor(p).Releases(p, ""); err != nil || strings.Join(got, " ") != "v0.1.0 v0.0.9" {
		t.Errorf("GitHub: %q, %v", got, err)
	}
	if f.calls(t, "release list --exclude-drafts --exclude-pre-releases") != 1 {
		t.Errorf("gh calls:\n%s", readText(t, f.log))
	}

	gl := newGitLabFixture(t)
	g, err = BuildGraph(gl.m)
	must(t, err)
	u, _ = g.Get("base")
	p = u.Project
	p.Remote = "gitlab.com/acme/base"
	gl.set(t, "releases", `[{"tag_name":"v0.3.0-rc.1"},{"tag_name":"v0.2.0"}]`)
	if got, err := forgeFor(p).Releases(p, ""); err != nil || strings.Join(got, " ") != "v0.2.0" {
		t.Errorf("GitLab: %q, %v", got, err)
	}
}

func (f *prFixture) publish(t *testing.T, version string) (string, error) {
	t.Helper()
	g, err := BuildGraph(f.m)
	must(t, err)
	u, err := g.Get("base")
	must(t, err)
	u.Project.Remote = "github.com/acme/base"
	out := &bytes.Buffer{}
	_, err = g.Publish(u, &Runner{Out: out}, ReleaseOptions{Version: version})
	return out.String(), err
}

// Two tag-only releases after v0.1.0's GitHub release: publish gives the
// newest one a release whose notes cover both.
func TestPublish(t *testing.T) {
	f := newPRFixture(t)
	f.set(t, "releases", "v0.1.0")
	_, _, err := f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	sh(t, f.dir, `git checkout -q -b feat && echo x > feat.go && git add feat.go && git commit -q -m "feat: inner" &&
		git checkout -q main && git merge -q --no-ff feat -m "Merge pull request #12 from acme/feat" -m "Add foo"`)
	_, _, err = f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	if n := f.calls(t, "release create"); n != 0 {
		t.Fatalf("tag-only releases created %d releases", n)
	}

	out, err := f.publish(t, "")
	must(t, err)
	if f.calls(t, "release create v0.1.2 --verify-tag") != 1 {
		t.Fatalf("gh calls:\n%s\noutput:\n%s", readText(t, f.log), out)
	}
	notes := readText(t, f.state+"/notes")
	if !strings.Contains(notes, "- #12 Add foo") || !strings.Contains(notes, "- fix: something (") || strings.Contains(notes, "release:") {
		t.Errorf("notes:\n%s", notes)
	}

	out, err = f.publish(t, "")
	must(t, err)
	if n := f.calls(t, "release create"); n != 1 || !strings.Contains(out, "v0.1.2 already has a GitHub release") {
		t.Errorf("second publish: %d creates, output:\n%s", n, out)
	}
}

func TestPublishOlderTagAndRefusals(t *testing.T) {
	f := newPRFixture(t)
	f.set(t, "releases", "v0.1.0")
	_, _, err := f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	commitFile(t, f.dir, "g.go", "fix: later")
	_, _, err = f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)

	_, err = f.publish(t, "")
	must(t, err)
	_, err = f.publish(t, "v0.1.1")
	must(t, err)
	if f.calls(t, "release create v0.1.1 ") != 1 || f.calls(t, "release create v0.1.2 ") != 1 {
		t.Errorf("gh calls:\n%s", readText(t, f.log))
	}
	if notes := readText(t, f.state+"/notes"); !strings.Contains(notes, "fix: something") || strings.Contains(notes, "fix: later") {
		t.Errorf("v0.1.1 notes:\n%s", notes)
	}
	out, err := f.publish(t, "v0.1.1")
	must(t, err)
	if f.calls(t, "release create v0.1.1 ") != 1 || !strings.Contains(out, "v0.1.1 already has a GitHub release") {
		t.Errorf("republishing an older release: output:\n%s", out)
	}

	sh(t, f.dir, "git tag -a v0.1.3 -m v0.1.3")
	if _, err := f.publish(t, "v0.1.3"); err == nil || !strings.Contains(err.Error(), "not on origin") {
		t.Errorf("local-only tag: err = %v", err)
	}
	if _, err := f.publish(t, "v9.9.9"); err == nil || !strings.Contains(err.Error(), "no tag at v9.9.9") {
		t.Errorf("missing tag: err = %v", err)
	}
}

// A CI runner releases from a worktree detached at the green commit, since the clone has the
// default branch checked out already.
func TestReleaseFromDetachedHead(t *testing.T) {
	f := newPRFixture(t)
	wt := filepath.Join(t.TempDir(), "wt")
	sh(t, f.dir, "git worktree add -q --detach "+wt+" origin/main")
	detached := func(as string) (*Graph, *Unit) {
		m := &Manifest{path: f.m.path, IgnoreCommits: defaultIgnoreCommits,
			Projects: []*ProjectSpec{{Name: "base", Path: wt, DetachedAs: as}}}
		g, err := BuildGraph(m)
		must(t, err)
		u, err := g.Get("base")
		must(t, err)
		u.Project.Remote = "github.com/acme/base"
		return g, u
	}

	if _, u := detached(""); Preflight(u.Project, true) == nil {
		t.Fatal("a detached HEAD without DetachedAs passed preflight")
	}

	g, u := detached("main")
	must(t, Preflight(u.Project, true))
	rp, err := g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	if rp == nil || rp.Version != "v0.1.1" {
		t.Fatalf("plan = %+v, want v0.1.1", rp)
	}
	if got := gitOut(t, f.bare, "tag", "-l", "v0.1.1"); got != "v0.1.1" {
		t.Errorf("v0.1.1 isn't on origin: %q", got)
	}
	if head, tagged := gitOut(t, f.bare, "rev-parse", "main"), gitOut(t, f.bare, "rev-parse", "v0.1.1^{commit}"); head != tagged {
		t.Errorf("origin's main is %s, not the tagged commit %s", head, tagged)
	}

	// origin moves on, and the worktree's HEAD is now behind it.
	sh(t, f.dir, "git fetch -q origin && git merge -q --ff-only origin/main")
	commitFile(t, f.dir, "g.go", "fix: another")
	sh(t, f.dir, "git push -q origin main && git fetch -q origin")
	sh(t, wt, "git checkout -q --detach v0.1.1")
	if _, u := detached("main"); Preflight(u.Project, false) == nil || !strings.Contains(Preflight(u.Project, false).Error(), "isn't origin/main") {
		t.Errorf("a HEAD behind origin/main: preflight = %v", Preflight(u.Project, false))
	}
}

// publish adds the version's changelog entry from the same notes as the release, in a
// "release: notes for" commit, and leaves a version that has an entry alone.
func TestPublishAddsTheChangelogEntry(t *testing.T) {
	setup := func(t *testing.T) *prFixture {
		f := newPRFixture(t)
		sh(t, f.dir, `printf '# Changelog\n\n## [v0.1.0] - 2026-01-01\n\nFirst.\n' > CHANGELOG.md && git add CHANGELOG.md && git commit -q -m "docs: changelog" && git push -q origin main`)
		f.set(t, "releases", "v0.1.0")
		_, _, err := f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
		must(t, err)
		sh(t, f.dir, `git checkout -q -b feat && echo x > feat.go && git add feat.go && git commit -q -m "feat: inner" &&
			git checkout -q main && git merge -q --no-ff feat -m "Merge pull request #12 from acme/feat" -m "Add foo"`)
		_, _, err = f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
		must(t, err)
		return f
	}

	t.Run("adds it", func(t *testing.T) {
		f := setup(t)
		out, err := f.publish(t, "")
		must(t, err)
		if got := gitOut(t, f.bare, "log", "-1", "--format=%s", "main"); got != "release: notes for v0.1.2" {
			t.Fatalf("origin main is %q, want the notes commit; output:\n%s", got, out)
		}
		changelog := gitOut(t, f.bare, "show", "main:CHANGELOG.md")
		entry := changelog[strings.Index(changelog, "## [v0.1.2]"):]
		if !strings.HasPrefix(changelog, "# Changelog\n\n## [v0.1.2] - ") || !strings.Contains(entry, "- #12 Add foo") || !strings.Contains(changelog, "## [v0.1.0]") {
			t.Errorf("CHANGELOG.md on origin:\n%s", changelog)
		}
		if f.calls(t, "release create v0.1.2 --verify-tag") != 1 {
			t.Errorf("gh calls:\n%s", readText(t, f.log))
		}
	})

	t.Run("leaves an entry alone", func(t *testing.T) {
		f := setup(t)
		sh(t, f.dir, `printf '# Changelog\n\n## [v0.1.2] - 2026-02-02\n\nWritten by hand.\n\n## [v0.1.0] - 2026-01-01\n\nFirst.\n' > CHANGELOG.md && git commit -q -am "docs: v0.1.2 notes" && git push -q origin main`)
		before := gitOut(t, f.bare, "rev-parse", "main")
		out, err := f.publish(t, "")
		must(t, err)
		if after := gitOut(t, f.bare, "rev-parse", "main"); after != before {
			t.Errorf("publish pushed %s over an existing entry; output:\n%s", after, out)
		}
		if f.calls(t, "release create v0.1.2 --verify-tag") != 1 {
			t.Errorf("gh calls:\n%s", readText(t, f.log))
		}
	})
}

// devci's tag worktree shares refs with a clone whose local main can lag origin. A release from
// the detached HEAD counts what HEAD has, not the clone's main.
func TestDetachedReleaseCountsFromHead(t *testing.T) {
	f := newPRFixture(t)
	_, _, err := f.releaseWith(t, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	commitFile(t, f.dir, "g.go", "fix: after v0.1.1")
	sh(t, f.dir, "git push -q origin main && git reset -q --hard v0.1.1")
	wt := filepath.Join(t.TempDir(), "wt")
	sh(t, f.dir, "git worktree add -q --detach "+wt+" origin/main")

	m := &Manifest{path: f.m.path, IgnoreCommits: defaultIgnoreCommits, Projects: []*ProjectSpec{{Name: "base", Path: wt, DetachedAs: "main"}}}
	g, err := BuildGraph(m)
	must(t, err)
	u, err := g.Get("base")
	must(t, err)
	u.Project.Remote = "github.com/acme/base"
	if len(u.Unreleased) != 1 || u.Unreleased[0].Subject != "fix: after v0.1.1" {
		t.Fatalf("unreleased = %+v, want the commit after v0.1.1", u.Unreleased)
	}
	rp, err := g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{NextPatch: true, NoForgeRelease: true})
	must(t, err)
	if rp == nil || rp.Version != "v0.1.2" {
		t.Fatalf("plan = %+v, want v0.1.2", rp)
	}
}

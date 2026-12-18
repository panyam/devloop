package dagbump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/module"
)

func TestDevCheckPassesOutsideDevMode(t *testing.T) {
	g, _ := devPinFixture(t, false, true)
	app := g.Project("app")
	_, err := DevOff(app.Dir, &Runner{Out: os.Stderr})
	must(t, err)
	if err := g.DevCheck(app); err != nil {
		t.Fatalf("app is not in dev mode, yet DevCheck = %v", err)
	}
}

func TestDevCheckRefusesAMovedCloneUntilItIsPinned(t *testing.T) {
	g, mid := devPinFixture(t, false, true)
	sh(t, mid, "git push -q origin main")
	head, _ := git(mid, "rev-parse", "HEAD")
	// A sub-module's tag at HEAD doesn't make the repo tagged.
	sh(t, mid, "git tag sub/v9.0.0")
	err := g.DevCheck(g.Project("app"))
	if err == nil {
		t.Fatal("mid moved since dev on and app still requires v0.2.0, yet DevCheck passed")
	}
	for _, want := range []string{
		"go get example.com/mid@" + head,
		"mid (", head[:12] + ", untagged, 1 commit past v0.2.0",
		"dagbump dev push", "dagbump dev off --release", "dagbump dev off, then git push",
		"git push --no-verify",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err lacks %q:\n%v", want, err)
		}
	}

	app := g.Project("app").Dir
	pseudo := module.PseudoVersion("v0", "v0.2.0", time.Now(), head[:12])
	must(t, os.WriteFile(filepath.Join(app, "go.mod"), []byte(gomod("example.com/app", "example.com/mid "+pseudo)), 0o644))
	sh(t, app, "git commit -qam 'Pin dev deps'")
	g, err = BuildGraph(g.Manifest)
	must(t, err)
	if err := g.DevCheck(g.Project("app")); err != nil {
		t.Fatalf("app pins mid's HEAD, yet DevCheck = %v", err)
	}
}

func TestDevCheckRefusesAnUnpushedClone(t *testing.T) {
	g, _ := devPinFixture(t, false, true)
	err := g.DevCheck(g.Project("app"))
	if err == nil || !strings.Contains(err.Error(), "push HEAD") {
		t.Fatalf("err = %v", err)
	}
}

func TestDevCheckRefusesAnUncommittedChangeInAnUnmovedClone(t *testing.T) {
	g, _ := devPinFixture(t, false, false)
	base := g.Project("base").Dir
	must(t, os.WriteFile(filepath.Join(base, "go.mod"), []byte(gomod("example.com/base")+"// wip\n"), 0o644))
	err := g.DevCheck(g.Project("app"))
	if err == nil || !strings.Contains(err.Error(), "base") || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("base has an uncommitted change app built against, yet err = %v", err)
	}
}

func TestDevCheckIgnoresUncommittedChangesInTheRepo(t *testing.T) {
	g, _ := devPinFixture(t, false, false)
	app := g.Project("app").Dir
	must(t, os.WriteFile(filepath.Join(app, "go.mod"), []byte(gomod("example.com/app", "example.com/mid v0.2.0")+"// wip\n"), 0o644))
	g, err := BuildGraph(g.Manifest)
	must(t, err)
	if err := g.DevCheck(g.Project("app")); err != nil {
		t.Fatalf("a push sends only commits, yet DevCheck = %v", err)
	}
}

func TestClipLinesKeepsAShortListAndCutsALongOne(t *testing.T) {
	if got := clipLines("a\nb", 3, "more"); got != "a\nb" {
		t.Errorf("short list = %q", got)
	}
	if got := clipLines("a\nb\nc\nd\ne", 3, "see --dry-run"); got != "a\nb\nc\n... 2 more lines; see --dry-run" {
		t.Errorf("long list = %q", got)
	}
}

func TestDevCheckSaysToPullACloneBehindItsRelease(t *testing.T) {
	g, mid := devPinFixture(t, false, true)
	sh(t, mid, "git push -q origin main")
	commitFile(t, mid, "i.go", "feat: released after")
	sh(t, mid, "git tag v0.3.0 && git push -q origin main v0.3.0 && git reset -q --hard HEAD~1")
	err := g.DevCheck(g.Project("app"))
	if err == nil || !strings.Contains(err.Error(), "origin/main is 1 commit ahead and has v0.3.0: pull it") {
		t.Fatalf("mid is behind origin's v0.3.0, yet err = %v", err)
	}
}

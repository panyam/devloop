package dagbump

import (
	"path/filepath"
	"strings"
	"testing"
)

// movedTagFixture is a clone with tags v0.1.0 and latest, pushed to a bare
// origin, and a second clone of that origin that can move tags on it.
func movedTagFixture(t *testing.T) (dir, other string) {
	root := t.TempDir()
	dir = repo(t, root, "app", map[string]string{"a.txt": "a\n"}, "v0.1.0")
	sh(t, dir, "git tag latest")
	bare := filepath.Join(root, "remotes", "app.git")
	sh(t, root, "git init -q --bare -b main "+bare)
	sh(t, dir, "git remote set-url origin "+bare+" && git push -q origin main --tags")
	other = filepath.Join(root, "other")
	sh(t, root, "git clone -q "+bare+" "+other+" && git -C "+other+" -c user.name=t -c user.email=t@t commit -q --allow-empty -m next")
	return dir, other
}

func TestFetchTagsTakesMovedRollingTag(t *testing.T) {
	dir, other := movedTagFixture(t)
	sh(t, other, "git tag -f latest && git push -q -f origin main latest")

	if err := fetchTags(dir); err != nil {
		t.Fatalf("fetchTags with a moved latest: %v", err)
	}
	local, _ := git(dir, "rev-parse", "latest^{}")
	remote, _ := git(other, "rev-parse", "HEAD")
	if local != remote {
		t.Errorf("latest = %s, want origin's %s", local, remote)
	}
}

func TestFetchTagsRefusesMovedVersionTag(t *testing.T) {
	dir, other := movedTagFixture(t)
	sh(t, other, "git tag -f v0.1.0 && git push -q -f origin main v0.1.0")

	err := fetchTags(dir)
	if err == nil || !strings.Contains(err.Error(), "v0.1.0") {
		t.Fatalf("fetchTags with a moved v0.1.0: err = %v, want one naming v0.1.0", err)
	}
	local, _ := git(dir, "rev-parse", "v0.1.0^{}")
	remote, _ := git(other, "rev-parse", "HEAD")
	if local == remote {
		t.Errorf("v0.1.0 was moved to origin's commit")
	}
}

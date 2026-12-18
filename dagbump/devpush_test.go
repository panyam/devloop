package dagbump

import (
	"io"
	"strings"
	"testing"
)

// mid's change sits on dev/app-main, the branch of a worktree dev on made.
// dev push pushes that branch, then pins app to its HEAD.
func TestDevPushPushesACloneOnADevBranch(t *testing.T) {
	g, mid := devPinFixture(t, false, false)
	sh(t, mid, "git checkout -q -b dev/app-main")
	commitFile(t, mid, "h.go", "feat: change for app")
	head, _ := git(mid, "rev-parse", "HEAD")
	out := &strings.Builder{}
	if _, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: out}, DevPinOptions{}); err != nil {
		t.Fatal(err)
	}
	push := strings.Index(out.String(), "git push -u origin dev/app-main")
	get := strings.Index(out.String(), "go get example.com/mid@"+head)
	if push < 0 || get < 0 || push > get {
		t.Fatalf("want the branch pushed, then app pinned to %s:\n%s", head, out)
	}
}

func TestDevPushRefusesADetachedClone(t *testing.T) {
	g, mid := devPinFixture(t, false, true)
	sh(t, mid, "git checkout -q --detach")
	_, err := g.DevPin(g.Project("app"), &Runner{DryRun: true, Out: io.Discard}, DevPinOptions{})
	if err == nil || !strings.Contains(err.Error(), "push HEAD") || !strings.Contains(err.Error(), "detached") {
		t.Fatalf("err = %v", err)
	}
}

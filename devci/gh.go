package serve

import (
	"fmt"
	"os/exec"
	"strings"
)

// GH is GitHub through the gh CLI, logged in as whoever runs the daemon.
type GH struct{}

// HasCommit asks GitHub for the commit. Any error, such as a 422 before the push lands, is a no.
func (GH) HasCommit(repo, sha string) bool {
	return exec.Command("gh", "api", "repos/"+repo+"/commits/"+sha, "--silent").Run() == nil
}

// Status posts a ci/local commit status.
func (GH) Status(repo, sha, state, description string) error {
	if len(description) > 140 {
		description = description[:140]
	}
	out, err := exec.Command("gh", "api", "-X", "POST", "repos/"+repo+"/statuses/"+sha,
		"-f", "state="+state, "-f", "context="+Context, "-f", "description="+description).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

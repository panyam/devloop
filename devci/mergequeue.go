package devci

import (
	"fmt"
	"os"
	"strings"
)

// QueueLabel is the label that puts a PR in its repo's merge queue (#122).
const QueueLabel = "queue"

// Batch is one merge-queue run: PRs merged onto Base in order, giving SHA. Main moves to SHA
// only once SHA passes, so main never holds a commit that wasn't tested.
type Batch struct {
	Repo string   `json:"repo"`
	Base string   `json:"base"` // the default branch's head the batch started from
	SHA  string   `json:"sha"`  // Base when every PR was dropped
	PRs  []PRInfo `json:"prs"`  // merged into SHA, in this order
	// Dropped lists the PRs that conflicted with Base or with a PR merged before them. They
	// stay queued for the next batch.
	Dropped []PRInfo `json:"dropped,omitempty"`
}

// buildBatch merges each PR's head onto base in a worktree of dir at wt, in order, with a merge
// commit like GitHub's. A PR that conflicts is left out. It fetches each head from origin's
// refs/pull/<n>/head, which GitHub keeps for forks too. The worktree is removed before it returns;
// the commits stay in dir.
func buildBatch(dir, wt, base string, prs []PRInfo) (Batch, error) {
	b := Batch{Base: base, SHA: base}
	for _, pr := range prs {
		if out, err := git(dir, "fetch", "-q", "origin", fmt.Sprintf("refs/pull/%d/head", pr.Number)); err != nil && !hasCommit(dir, pr.Head) {
			return b, fmt.Errorf("fetching #%d: %s", pr.Number, strings.TrimSpace(out))
		}
		if !hasCommit(dir, pr.Head) {
			return b, fmt.Errorf("#%d's head %s isn't in the clone after a fetch", pr.Number, short(pr.Head))
		}
	}
	os.RemoveAll(wt)
	_, _ = git(dir, "worktree", "prune")
	if out, err := git(dir, "worktree", "add", "-q", "--detach", wt, base); err != nil {
		return b, fmt.Errorf("adding a worktree at %s: %s", short(base), strings.TrimSpace(out))
	}
	defer git(dir, "worktree", "remove", "--force", wt)
	ident := identity(dir)
	for _, pr := range prs {
		msg := fmt.Sprintf("Merge pull request #%d from %s\n\n%s", pr.Number, pr.Branch, pr.Title)
		if _, err := git(wt, append(ident, "merge", "-q", "--no-ff", "-m", msg, pr.Head)...); err != nil {
			_, _ = git(wt, "merge", "--abort")
			b.Dropped = append(b.Dropped, pr)
			continue
		}
		b.PRs = append(b.PRs, pr)
	}
	out, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return b, fmt.Errorf("reading the batch's head: %s", strings.TrimSpace(out))
	}
	b.SHA = strings.TrimSpace(out)
	return b, nil
}

// identity returns git -c flags for a committer when dir's git config has none, as on a machine
// with no global identity. Otherwise the merges carry the identity of whoever runs devci.
func identity(dir string) []string {
	if out, err := git(dir, "config", "user.email"); err == nil && strings.TrimSpace(out) != "" {
		return nil
	}
	return []string{"-c", "user.name=devci", "-c", "user.email=devci@localhost"}
}

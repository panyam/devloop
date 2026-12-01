package dagbump

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// PROptions turns on PR mode: commits reach the default branch through a
// pull request that merges once its checks pass, and tags go out only after
// the merge. A nil *PROptions means push straight to the default branch.
type PROptions struct {
	// Timeout bounds the wait for checks. Zero means DefaultPRTimeout.
	Timeout time.Duration
}

// DefaultPRTimeout is how long PR mode waits for a PR's checks.
const DefaultPRTimeout = 30 * time.Minute

// Tests shorten these.
var (
	prPollInterval = 15 * time.Second
	// noChecksGrace is how long a PR may show no checks at all before PR
	// mode treats it as having none, rather than as not started yet.
	noChecksGrace = 60 * time.Second
)

// prOptionsFor returns the PR options in force for p: the caller's, else the
// repo's pr: setting in .dagbump.yaml, else nil.
func prOptionsFor(p *Project, opts *PROptions) *PROptions {
	if opts != nil {
		return opts
	}
	if p.Config != nil && p.Config.PR {
		return &PROptions{Timeout: p.Config.PRTimeout}
	}
	return nil
}

// prBranch is the branch PR mode pushes for a unit: one per release
// version, or one for a dependency update.
func prBranch(u *Unit, v string) string {
	if v == "" {
		return "dagbump/" + u.Name + "-deps"
	}
	return "dagbump/" + u.Name + "-" + v
}

// githubRepo returns owner/name for p's origin on github.com.
func githubRepo(p *Project) (string, error) {
	parts := strings.Split(p.Remote, "/")
	if len(parts) != 3 || parts[0] != "github.com" {
		return "", fmt.Errorf("PR mode needs a github.com origin; %s has %q", p.Name, p.Remote)
	}
	return parts[1] + "/" + parts[2], nil
}

// landViaPR puts the commits between origin's default branch and HEAD on
// the default branch through a PR, in place of a direct push. It pushes them
// to branch, opens a PR (or reuses the open one), waits for the checks,
// merges with a merge commit and fast-forwards the local branch. A merge
// commit keeps the PR's commits, so tags made on them locally stay valid.
//
// When the remote branch already holds commits with the same trees, from a
// run that stopped, it reuses them and moves tags onto them instead of
// force-pushing, so the PR keeps its check results and approvals.
//
// On any failure it deletes tags and resets the local branch to origin's,
// with the PR left open, so a rerun starts from the planned commit.
func landViaPR(p *Project, r *Runner, branch, title, body string, tags []string, opts *PROptions) (err error) {
	gh, err := githubRepo(p)
	if err != nil {
		return err
	}
	base := "origin/" + p.DefaultBranch
	if r.DryRun {
		r.Note("PR mode: push to %s, open a PR into %s, wait for checks, merge with a merge commit", branch, p.DefaultBranch)
		_ = r.Step(p.Dir, "git push --force-with-lease origin HEAD:refs/heads/"+branch)
		_ = r.Step(p.Dir, fmt.Sprintf("gh pr create --base %s --head %s --title %s --body-file <notes>", p.DefaultBranch, branch, shellQuote(title)))
		_ = r.Step(p.Dir, "gh pr merge <n> --merge")
		_ = r.Step(p.Dir, "git merge --ff-only "+base)
		return nil
	}
	defer func() {
		if err == nil {
			return
		}
		for _, t := range tags {
			_, _ = git(p.Dir, "tag", "-d", t)
		}
		if _, rerr := git(p.Dir, "reset", "-q", "--keep", base); rerr != nil {
			err = fmt.Errorf("%w; also could not reset %s to %s: %v", err, p.Name, base, rerr)
			return
		}
		err = fmt.Errorf("%w (reset %s to %s and removed its local tags; rerun to resume)", err, p.Name, base)
	}()

	allow, err := run(p.Dir, nil, "gh", "api", "repos/"+gh, "--jq", ".allow_merge_commit")
	if err != nil {
		return err
	}
	if allow != "true" {
		return fmt.Errorf("PR mode merges with a merge commit, and %s does not allow them; turn on \"Allow merge commits\" in its settings", gh)
	}

	_, _ = git(p.Dir, "fetch", "-q", "origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch)
	reused, err := reuseBranch(p, base, "origin/"+branch, tags)
	if err != nil {
		return err
	}
	if reused {
		r.Note("%s already holds these changes; reusing its commits", branch)
	} else if err := r.Step(p.Dir, "git push -q --force-with-lease origin HEAD:refs/heads/"+branch); err != nil {
		return err
	}

	num, err := findPR(p, branch)
	if err != nil {
		return err
	}
	if num == "" {
		f, err := os.CreateTemp("", "dagbump-pr-*.md")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		if _, err := f.WriteString(body); err != nil {
			return err
		}
		f.Close()
		if err := r.Step(p.Dir, fmt.Sprintf("gh pr create --base %s --head %s --title %s --body-file %s",
			p.DefaultBranch, branch, shellQuote(title), shellQuote(f.Name()))); err != nil {
			return err
		}
		if num, err = findPR(p, branch); err != nil {
			return err
		}
		if num == "" {
			return fmt.Errorf("opened a PR for %s but cannot find it", branch)
		}
	}
	url := fmt.Sprintf("https://github.com/%s/pull/%s", gh, num)
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultPRTimeout
	}
	r.Note("waiting up to %s for checks on %s", timeout, url)
	if err := waitChecks(p, num, url, timeout); err != nil {
		return err
	}
	if err := r.Step(p.Dir, "gh pr merge "+num+" --merge"); err != nil {
		return fmt.Errorf("could not merge %s (does it need an approval?): %w", url, err)
	}
	if _, err := git(p.Dir, "fetch", "-q", "origin", p.DefaultBranch); err != nil {
		return err
	}
	if err := r.Step(p.Dir, "git merge -q --ff-only "+base); err != nil {
		return err
	}
	for _, t := range tags {
		if _, err := git(p.Dir, "merge-base", "--is-ancestor", t, base); err != nil {
			return fmt.Errorf("tag %s is not on %s after merging %s", t, base, url)
		}
	}
	return nil
}

// reuseBranch reports whether remote, an earlier push of this change,
// holds commits with the same trees as base..HEAD, one for one. When it
// does, it moves each tag to the matching remote commit, keeping its
// message, and resets HEAD onto remote.
func reuseBranch(p *Project, base, remote string, tags []string) (bool, error) {
	if _, err := git(p.Dir, "rev-parse", "-q", "--verify", remote); err != nil {
		return false, nil
	}
	local, err := git(p.Dir, "rev-list", "--reverse", base+"..HEAD")
	if err != nil {
		return false, err
	}
	theirs, err := git(p.Dir, "rev-list", "--reverse", base+".."+remote)
	if err != nil {
		return false, err
	}
	l, o := strings.Fields(local), strings.Fields(theirs)
	if len(l) == 0 || len(l) != len(o) {
		return false, nil
	}
	match := map[string]string{}
	for i := range l {
		lt, err1 := git(p.Dir, "rev-parse", l[i]+"^{tree}")
		ot, err2 := git(p.Dir, "rev-parse", o[i]+"^{tree}")
		if err := errors.Join(err1, err2); err != nil {
			return false, err
		}
		if lt != ot {
			return false, nil
		}
		match[l[i]] = o[i]
	}
	for _, t := range tags {
		at, err := git(p.Dir, "rev-parse", t+"^{commit}")
		if err != nil {
			return false, err
		}
		target, ok := match[at]
		if !ok {
			return false, nil
		}
		msg, err := git(p.Dir, "for-each-ref", "--format=%(contents)", "refs/tags/"+t)
		if err != nil {
			return false, err
		}
		if _, err := run(p.Dir, nil, "git", "tag", "-f", "-a", t, "-m", msg, target); err != nil {
			return false, err
		}
	}
	if _, err := git(p.Dir, "reset", "-q", "--keep", remote); err != nil {
		return false, err
	}
	return true, nil
}

// findPR returns the number of the open PR from branch, or "".
func findPR(p *Project, branch string) (string, error) {
	return run(p.Dir, nil, "gh", "pr", "list", "--head", branch, "--state", "open", "--json", "number", "--jq", `.[0].number // ""`)
}

// waitChecks polls the PR's checks until none is pending. A failed or
// cancelled check is an error, and so is a check still pending at timeout.
// A PR with no checks at all after noChecksGrace counts as passing.
func waitChecks(p *Project, num, url string, timeout time.Duration) error {
	start := time.Now()
	for {
		out, err := run(p.Dir, nil, "gh", "pr", "checks", num, "--json", "name,bucket", "--jq", `.[] | .bucket + " " + .name`)
		if err != nil && out == "" && !strings.Contains(err.Error(), "no checks reported") {
			return err
		}
		pending, failed := 0, []string{}
		for _, line := range strings.Split(out, "\n") {
			bucket, name, _ := strings.Cut(strings.TrimSpace(line), " ")
			switch bucket {
			case "fail", "cancel":
				failed = append(failed, name)
			case "pending":
				pending++
			}
		}
		switch {
		case len(failed) > 0:
			return fmt.Errorf("checks failed on %s: %s", url, strings.Join(failed, ", "))
		case out == "" && time.Since(start) >= noChecksGrace:
			return nil
		case out != "" && pending == 0:
			return nil
		case time.Since(start) >= timeout:
			return fmt.Errorf("checks still running on %s after %s", url, timeout)
		}
		time.Sleep(prPollInterval)
	}
}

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
	f := forgeFor(p)
	if _, err := f.Repo(p); err != nil {
		return err
	}
	base := "origin/" + p.DefaultBranch
	if r.DryRun {
		r.Note("PR mode: push to %s, open a PR into %s, wait for checks, merge with a merge commit", branch, p.DefaultBranch)
		_ = r.Step(p.Dir, "git push --force-with-lease origin HEAD:refs/heads/"+branch)
		_ = f.CreatePR(r, p, p.DefaultBranch, branch, title, "<notes>")
		_ = f.MergePR(r, p, "<n>")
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

	if err := f.CheckMergeCommits(p); err != nil {
		return err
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

	num, err := f.FindPR(p, branch)
	if err != nil {
		return err
	}
	if num == "" {
		bf, err := os.CreateTemp("", "dagbump-pr-*.md")
		if err != nil {
			return err
		}
		defer os.Remove(bf.Name())
		if _, err := bf.WriteString(body); err != nil {
			return err
		}
		bf.Close()
		if err := f.CreatePR(r, p, p.DefaultBranch, branch, title, bf.Name()); err != nil {
			return err
		}
		if num, err = f.FindPR(p, branch); err != nil {
			return err
		}
		if num == "" {
			return fmt.Errorf("opened a PR for %s but cannot find it", branch)
		}
	}
	url := f.PRURL(p, num)
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultPRTimeout
	}
	r.Note("waiting up to %s for checks on %s", timeout, url)
	if err := waitChecks(f, p, num, url, timeout); err != nil {
		return err
	}
	if err := f.MergePR(r, p, num); err != nil {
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

// waitChecks polls the PR's checks until none is pending. A failed or
// cancelled check is an error, and so is a check still pending at timeout.
// A PR with no checks at all after noChecksGrace counts as passing.
func waitChecks(f Forge, p *Project, num, url string, timeout time.Duration) error {
	start := time.Now()
	for {
		pending, failed, any, err := f.Checks(p, num)
		if err != nil {
			return err
		}
		switch {
		case len(failed) > 0:
			return fmt.Errorf("checks failed on %s: %s", url, strings.Join(failed, ", "))
		case !any && time.Since(start) >= noChecksGrace:
			return nil
		case any && pending == 0:
			return nil
		case time.Since(start) >= timeout:
			return fmt.Errorf("checks still running on %s after %s", url, timeout)
		}
		time.Sleep(prPollInterval)
	}
}

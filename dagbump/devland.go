package dagbump

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DevLand gets the work of a repo in dev mode onto origin's default branch,
// so apply can release it from there. Say chakra's work sits on chakra/main
// and on goapplib's dev/chakra-main branch. For each picked clone that moved,
// dependencies first, and then for the repo itself, it:
//
//   - leaves a folder on its default branch alone when origin has its HEAD,
//     and refuses one with unpushed commits there, since that push is the
//     user's.
//   - on another branch, merges origin's default branch in, runs the unit's
//     Go checks, pushes the branch, and fast-forwards origin's default
//     branch to it. When origin moved meanwhile, it merges again, up to
//     three times.
//
// A merge conflict aborts the merge and stops. It returns the folders it
// landed, by project.
func (g *Graph) DevLand(p *Project, r *Runner, opts DevPinOptions) (map[string]string, error) {
	s, err := ReadDevState(p.Dir)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("%s is not in dev mode", p.Name)
	}
	picked, err := s.Picked(opts)
	if err != nil {
		return nil, err
	}
	var links []*DevLink
	for _, l := range s.Links {
		if picked[l.Project] {
			links = append(links, l)
		}
	}
	r.Env = g.goEnv()
	landed := map[string]string{}
	for _, l := range g.pinOrder(links) {
		q := g.projectAt(l)
		if q == nil {
			continue
		}
		if err := g.land(q, r); err != nil {
			return landed, err
		}
		landed[l.Project] = l.Dir
	}
	if err := g.land(p, r); err != nil {
		return landed, err
	}
	landed[p.Name] = p.Dir
	return landed, nil
}

func (g *Graph) land(q *Project, r *Runner) error {
	dir := q.Dir
	if _, dirty, _, err := DevLinkHealth(dir); err != nil {
		return err
	} else if dirty {
		return fmt.Errorf("%s (%s) has uncommitted changes", q.Name, CompactPath(dir))
	}
	def := defaultBranch(dir)
	branch, _ := git(dir, "branch", "--show-current")
	if branch == "" {
		return fmt.Errorf("%s (%s): HEAD is detached; check out a branch to land", q.Name, CompactPath(dir))
	}
	if !r.DryRun {
		if _, err := git(dir, "fetch", "--quiet", "origin", def); err != nil {
			return err
		}
	}
	if branch == def {
		if _, err := git(dir, "merge-base", "--is-ancestor", "HEAD", "origin/"+def); err != nil {
			return fmt.Errorf("%s (%s) has commits on %s that origin lacks; push them, since dev release leaves pushes to %s to you", q.Name, CompactPath(dir), def, def)
		}
		r.Note("%s: on %s, which origin has", q.Name, def)
		return nil
	}
	for try := 1; ; try++ {
		if err := r.Step(dir, "git merge --no-edit origin/"+def); err != nil {
			git(dir, "merge", "--abort")
			return fmt.Errorf("%s (%s): merging origin/%s into %s failed; resolve it by hand, then run dev release again: %w", q.Name, CompactPath(dir), def, branch, err)
		}
		if err := g.landChecks(q, r); err != nil {
			return fmt.Errorf("%s (%s): the checks failed after merging origin/%s: %w", q.Name, CompactPath(dir), def, err)
		}
		if err := r.Step(dir, "git push origin HEAD:"+branch); err != nil {
			return err
		}
		err := r.Step(dir, "git push origin HEAD:"+def)
		if err == nil {
			return nil
		}
		if try == 3 {
			return fmt.Errorf("%s: origin/%s kept moving; %w", q.Name, def, err)
		}
		r.Note("%s: origin/%s moved; merging again", q.Name, def)
		if _, ferr := git(dir, "fetch", "--quiet", "origin", def); ferr != nil {
			return ferr
		}
	}
}

// landChecks runs the Go checks of each unit of q, as an update's check step
// does, with GOWORK off, so they build against the go.mod requires.
func (g *Graph) landChecks(q *Project, r *Runner) error {
	for _, u := range q.Units {
		goDirs := map[string]bool{}
		for _, m := range u.Modules {
			goDirs[m.Dir] = true
		}
		steps, err := checkSteps(u, goDirs, nil, "test")
		if err != nil {
			return err
		}
		for _, st := range steps {
			if st[1] == vetBaselineCmd {
				continue
			}
			if err := r.Step(filepath.Join(q.Dir, st[0]), st[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// DevPlanPaths points each manifest spec at the folder dev mode links, and
// the repo's spec at its folder, so a plan written now reads the heads
// DevLand pushed: a worktree dev on made is the one on origin's head, and
// the manifest's clone may lag it.
func DevPlanPaths(m *Manifest, landed map[string]string) {
	for name, dir := range landed {
		if spec := m.Find(name); spec != nil && !strings.EqualFold(ExpandPath(spec.Path), dir) {
			spec.Path = dir
		}
	}
}

// ResetDevHeads records each link's HEAD now as the HEAD dev on saw, after
// dev release shipped what the links held. The next dev push then pins only
// clones that move after the release.
func ResetDevHeads(dir string) error {
	s, err := ReadDevState(dir)
	if err != nil || s == nil {
		return err
	}
	for _, l := range s.Links {
		if head, err := git(l.Dir, "rev-parse", "HEAD"); err == nil {
			l.Head = head
		}
	}
	return writeDevState(dir, s)
}

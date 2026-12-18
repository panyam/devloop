package dagbump

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Isolation is a dependency clone that dev on can't share with the repo
// going into dev mode, and the worktree it links instead. Say chakra and
// agni both link ~/newstack/servicekit/master. A release in that clone then
// moves both their links, and chakra's dev push pins a commit chakra's work
// never made. With its own worktree, chakra's link moves only when chakra's
// work moves it.
type Isolation struct {
	Project string
	// Clone is the manifest's clone of Project, which dev on leaves alone.
	Clone string
	// Dir is the worktree, beside Clone, such as servicekit/dev-chakra-main.
	Dir string
	// Branch is the worktree's branch, such as dev/chakra-main.
	Branch string
	// Base is where a new branch starts: origin's default branch.
	Base string
	// Reason says why the clone can't be shared.
	Reason string
	// Exists is set when the worktree is already there, from an earlier dev on.
	Exists bool
}

// DevIsolations works out which projects below name get their own
// worktree. A clone is shared unless another repo in dev mode works in it
// (it moved since that repo's dev on), it has uncommitted changes to
// tracked files, or it is off its default branch. A clone another repo
// only links is shared: dev on links every project below a repo, so most
// links are clones nobody works in. A project that name's last dev on gave a worktree keeps it. to
// lists the projects --to points elsewhere, which are never isolated.
func (g *Graph) DevIsolations(name string, to map[string]string) ([]*Isolation, error) {
	p := g.Project(name)
	if p == nil {
		return nil, fmt.Errorf("no project %q", name)
	}
	old, err := ReadDevState(p.Dir)
	if err != nil {
		return nil, err
	}
	kept := map[string]string{}
	if old != nil {
		for _, l := range old.Links {
			if l.Worktree {
				kept[l.Project] = l.Dir
			}
		}
	}
	others := g.DevStates(p.Dir)
	slug := devSlug(p)
	var out []*Isolation
	for _, q := range g.below(p) {
		if _, ok := to[q.Name]; ok {
			continue
		}
		iso := &Isolation{Project: q.Name, Clone: q.Dir, Branch: "dev/" + slug}
		if dir, ok := kept[q.Name]; ok && isDir(dir) {
			iso.Dir, iso.Exists, iso.Reason = dir, true, "linked by this repo's last dev on"
			out = append(out, iso)
			continue
		}
		if iso.Reason = shareConflict(q, others); iso.Reason == "" {
			continue
		}
		iso.Dir = worktreeDir(q, slug)
		iso.Exists = isDir(iso.Dir)
		def := defaultBranch(q.Dir)
		iso.Base = def
		if _, err := git(q.Dir, "rev-parse", "-q", "--verify", "refs/remotes/origin/"+def); err == nil {
			iso.Base = "origin/" + def
		}
		out = append(out, iso)
	}
	return out, nil
}

// shareConflict says why q's clone can't be shared, or "" when it can.
func shareConflict(q *Project, others []*DevStateAt) string {
	real := realDir(q.Dir)
	head, _ := git(q.Dir, "rev-parse", "HEAD")
	for _, o := range others {
		for _, l := range o.State.Links {
			if realDir(l.Dir) == real && l.Head != "" && l.Head != head {
				return o.Label() + " works in it in dev mode: it moved since " + o.Project + "'s dev on"
			}
		}
	}
	if out, err := git(q.Dir, "status", "--porcelain", "--untracked-files=no"); err == nil && out != "" {
		return "it has uncommitted changes"
	}
	def := defaultBranch(q.Dir)
	if b, err := git(q.Dir, "symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		if b != def {
			return "it is on " + b + ", not " + def
		}
		return ""
	}
	for _, ref := range []string{"refs/remotes/origin/" + def, "refs/heads/" + def} {
		if at, err := git(q.Dir, "rev-parse", "-q", "--verify", ref); err == nil && at == head {
			return ""
		}
	}
	return "its HEAD is detached off " + def
}

var slugUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// devSlug names a repo in dev mode for its dependencies' worktrees and
// branches: the project and its branch, such as chakra-main.
func devSlug(p *Project) string {
	b, err := git(p.Dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil || b == "" {
		b = "detached"
	}
	return strings.Trim(slugUnsafe.ReplaceAllString(p.Name+"-"+b, "-"), "-")
}

// worktreeDir puts the worktree beside q's clone. In a <repo>/<branch>
// layout, such as servicekit/master, it is servicekit/dev-<slug>. Otherwise
// it is servicekit-dev-<slug>, so worktrees of two projects can't collide.
func worktreeDir(q *Project, slug string) string {
	clone := realDir(q.Dir)
	parent := filepath.Dir(clone)
	if strings.EqualFold(filepath.Base(parent), q.Name) {
		return filepath.Join(parent, "dev-"+slug)
	}
	return filepath.Join(parent, q.Name+"-dev-"+slug)
}

func isDir(dir string) bool {
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}

// Create makes the worktree, unless it exists: on Branch when that branch
// exists, from an earlier dev on, and otherwise on a new Branch from Base
// after a fetch. A failed fetch leaves Base as the clone last fetched it.
func (i *Isolation) Create(r *Runner) error {
	if i.Exists {
		return nil
	}
	if _, err := git(i.Clone, "rev-parse", "-q", "--verify", "refs/heads/"+i.Branch); err == nil {
		r.Note("git -C %s worktree add %s %s", CompactPath(i.Clone), CompactPath(i.Dir), i.Branch)
		if r.DryRun {
			return nil
		}
		_, err := git(i.Clone, "worktree", "add", i.Dir, i.Branch)
		return err
	}
	r.Note("git -C %s worktree add -b %s %s %s", CompactPath(i.Clone), i.Branch, CompactPath(i.Dir), i.Base)
	if r.DryRun {
		return nil
	}
	if strings.HasPrefix(i.Base, "origin/") {
		if _, err := git(i.Clone, "fetch", "-q", "origin", strings.TrimPrefix(i.Base, "origin/")); err != nil {
			r.Note("warning: fetch failed, so %s is as %s last fetched it: %v", i.Base, CompactPath(i.Clone), err)
		}
	}
	_, err := git(i.Clone, "worktree", "add", "-b", i.Branch, i.Dir, i.Base)
	return err
}

// below lists every manifest project p depends on, directly or through
// other manifest projects, sorted by name.
func (g *Graph) below(p *Project) []*Project {
	seen := map[*Project]bool{p: true}
	var out []*Project
	queue := append([]*Unit{}, p.Units...)
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, e := range g.Deps[u] {
			if q := e.To.Project; !seen[q] {
				seen[q] = true
				out = append(out, q)
				queue = append(queue, q.Units...)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PrepareNpm installs and builds a new worktree's public npm packages, when
// the repo going into dev mode uses npm. A fresh worktree has no
// node_modules and no built output, and a linked package serves its built
// output. It runs each lockfile folder's install once, then each package's
// build script.
func (g *Graph) PrepareNpm(i *Isolation, consumer string, r *Runner) error {
	q, p := g.Project(i.Project), g.Project(consumer)
	if q == nil || p == nil || len(p.Npm) == 0 || i.Exists {
		return nil
	}
	installed := map[string]bool{}
	for _, n := range q.Npm {
		if n.Private || n.Name == "" {
			continue
		}
		// Find the lockfile in the clone: a dry run has no worktree yet.
		pkg := filepath.Join(i.Dir, n.Dir)
		mgr, lockDir := findLock(q.Dir, filepath.Join(q.Dir, n.Dir))
		if lockDir == "" {
			lockDir = pkg
		} else if rel, err := filepath.Rel(q.Dir, lockDir); err == nil {
			lockDir = filepath.Join(i.Dir, rel)
		}
		if n.Manager != "" {
			mgr = n.Manager
		} else if mgr == "" {
			mgr = "npm"
		}
		if !installed[lockDir] {
			installed[lockDir] = true
			args := []string{"install", "--frozen-lockfile"}
			if mgr == "npm" {
				args = []string{"ci"}
			}
			if err := runStep(r, lockDir, mgr, args...); err != nil {
				return err
			}
		}
		if hasScript(filepath.Join(q.Dir, n.Dir), "build") {
			if err := runStep(r, pkg, mgr, "run", "build"); err != nil {
				return err
			}
		}
	}
	return nil
}

func runStep(r *Runner, dir, name string, args ...string) error {
	r.Note("(%s) %s %s", CompactPath(dir), name, strings.Join(args, " "))
	if r.DryRun {
		return nil
	}
	_, err := run(dir, nil, name, args...)
	return err
}

func hasScript(pkgDir, script string) bool {
	data, err := os.ReadFile(filepath.Join(pkgDir, "package.json"))
	if err != nil {
		return false
	}
	var pj struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pj) != nil {
		return false
	}
	_, ok := pj.Scripts[script]
	return ok
}

// RemoveDevWorktrees removes the worktrees dev on made for the links in s,
// after dev off. It keeps one that holds uncommitted work, or commits on no
// remote branch, and says why. It deletes a branch with no commits past its
// clone's default branch, and keeps one that has some, since a pushed copy
// may still need merging.
func (g *Graph) RemoveDevWorktrees(s *DevState, r *Runner) {
	for _, l := range s.Links {
		if !l.Worktree || !isDir(l.Dir) {
			continue
		}
		clone := l.Dir
		if q := g.Project(l.Project); q != nil {
			clone = q.Dir
		}
		if out, _ := git(l.Dir, "status", "--porcelain"); out != "" {
			r.Note("keep %s: it has uncommitted changes", CompactPath(l.Dir))
			continue
		}
		if out, _ := git(l.Dir, "rev-list", "-n1", "HEAD", "--not", "--remotes"); out != "" {
			r.Note("keep %s: it has commits on no remote branch; push them, then run dev off again", CompactPath(l.Dir))
			continue
		}
		branch, _ := git(l.Dir, "symbolic-ref", "-q", "--short", "HEAD")
		r.Note("git -C %s worktree remove %s", CompactPath(clone), CompactPath(l.Dir))
		if r.DryRun {
			continue
		}
		if _, err := git(clone, "worktree", "remove", l.Dir); err != nil {
			r.Note("warning: %v", err)
			continue
		}
		if branch == "" {
			continue
		}
		def := defaultBranch(clone)
		base := "origin/" + def
		if _, err := git(clone, "rev-parse", "-q", "--verify", "refs/remotes/"+base); err != nil {
			base = def
		}
		if out, _ := git(clone, "rev-list", "-n1", branch, "--not", base); out == "" {
			r.Note("git -C %s branch -D %s", CompactPath(clone), branch)
			git(clone, "branch", "-D", branch)
		}
	}
}

// DevLinksIsolated is DevLinks after making each worktree in isos: it
// creates them, prepares their npm packages, links each project to its
// worktree and marks the link. A dry run makes nothing, so it links a
// project to a worktree only when the worktree exists.
func (g *Graph) DevLinksIsolated(name string, to map[string]string, isos []*Isolation, r *Runner) (*DevPlan, error) {
	over := map[string]string{}
	for k, v := range to {
		over[k] = v
	}
	for _, i := range isos {
		if err := i.Create(r); err != nil {
			return nil, fmt.Errorf("%s: can't make its own worktree: %w", i.Project, err)
		}
		if err := g.PrepareNpm(i, name, r); err != nil {
			return nil, fmt.Errorf("%s: npm install or build in %s failed: %w", i.Project, CompactPath(i.Dir), err)
		}
		if !r.DryRun || i.Exists {
			over[i.Project] = i.Dir
		}
	}
	plan, err := g.DevLinks(name, over)
	if err != nil {
		return nil, err
	}
	for _, l := range plan.Links {
		for _, i := range isos {
			if l.Project == i.Project && l.Dir == i.Dir {
				l.Worktree = true
			}
		}
	}
	return plan, nil
}

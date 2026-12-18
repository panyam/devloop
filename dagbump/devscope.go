package dagbump

import "sort"

// DevScope returns the units of p, a repo in dev mode, to use as a plan's
// target, so the plan releases p and what it depends on and no dependent
// above p. It returns nil when there are no seeds, as with plan --changed,
// or when a seed is neither p nor below it, since that target would drop
// the seed.
func (g *Graph) DevScope(p *Project, seeds []*Unit) []*Unit {
	if p == nil || len(seeds) == 0 {
		return nil
	}
	in := map[*Project]bool{p: true}
	for _, q := range g.below(p) {
		in[q] = true
	}
	for _, u := range seeds {
		if !in[u.Project] {
			return nil
		}
	}
	return p.Units
}

// DevDependent is a repo in dev mode that links a folder of a project.
type DevDependent struct {
	// Repo names the repo in dev mode, plus its folder when that isn't the
	// manifest's clone.
	Repo string
	// Dir is the folder of the project the repo links: its clone, or a
	// worktree.
	Dir string
	// Moved is set when Dir's HEAD moved since the repo's dev on.
	Moved bool
	// Worktree is set when dev on made Dir for the repo.
	Worktree bool
}

// DevDependents lists the repos in dev mode that link any folder of p,
// sorted by folder, then repo.
func (g *Graph) DevDependents(p *Project) []DevDependent {
	var out []DevDependent
	for _, o := range g.DevStates("") {
		for _, l := range o.State.Links {
			if l.Project != p.Name {
				continue
			}
			head, _ := git(l.Dir, "rev-parse", "HEAD")
			out = append(out, DevDependent{Repo: o.Label(), Dir: l.Dir, Moved: l.Head != "" && head != l.Head, Worktree: l.Worktree})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir < out[j].Dir
		}
		return out[i].Repo < out[j].Repo
	})
	return out
}

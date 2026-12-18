package dagbump

import (
	"path/filepath"
	"strings"
)

// DevStateAt is the dev state of one worktree of a manifest project.
type DevStateAt struct {
	Project string
	Dir     string
	State   *DevState
	// Main is set when Dir is the manifest's clone of Project.
	Main bool
}

// Label names the worktree: the project, plus its folder when it isn't the
// manifest's clone.
func (a *DevStateAt) Label() string {
	if a.Main {
		return a.Project
	}
	return a.Project + " (" + CompactPath(a.Dir) + ")"
}

// DevStates reads the dev state of every worktree of every manifest project
// except the one at self, and returns those in dev mode.
func (g *Graph) DevStates(self string) []*DevStateAt {
	selfReal := realDir(self)
	var out []*DevStateAt
	seen := map[string]bool{}
	for _, p := range g.Projects {
		list, err := git(p.Dir, "worktree", "list", "--porcelain")
		if err != nil {
			continue
		}
		mainDir := realDir(p.Dir)
		if spec := p.Spec; spec != nil {
			mainDir = realDir(ExpandPath(spec.Path))
		}
		for _, line := range strings.Split(list, "\n") {
			dir, ok := strings.CutPrefix(line, "worktree ")
			if !ok {
				continue
			}
			real := realDir(dir)
			if real == selfReal || seen[real] {
				continue
			}
			seen[real] = true
			if s, err := ReadDevState(dir); err == nil && s != nil {
				out = append(out, &DevStateAt{Project: p.Name, Dir: dir, State: s, Main: real == mainDir})
			}
		}
	}
	return out
}

// NoteOwners fills Owners from others: for each shared entry, the repo whose
// state lists it as its own.
func (d *DevPlan) NoteOwners(others []*DevStateAt) {
	d.Owners = map[string]string{}
	for _, l := range d.Shared {
		for _, o := range others {
			for _, n := range o.State.Npm {
				if !n.Shared && realPath(n.Path) == realPath(l.Path) {
					d.Owners[l.Path] = o.Label()
				}
			}
		}
	}
}

// user is the first of others whose state lists the entry, or nil.
func (ls *NpmLinkState) user(others []*DevStateAt) *DevStateAt {
	for _, o := range others {
		for _, n := range o.State.Npm {
			if realPath(n.Path) == realPath(ls.Path) {
				return o
			}
		}
	}
	return nil
}

// takeOver makes the entry a's own: a's state records what the entry was
// before ls linked it, and saves.
func (a *DevStateAt) takeOver(ls *NpmLinkState) error {
	for _, n := range a.State.Npm {
		if realPath(n.Path) == realPath(ls.Path) {
			n.Was, n.Moved, n.Shared = ls.Was, ls.Moved, false
		}
	}
	return writeDevState(a.Dir, a.State)
}

func realDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return filepath.Clean(dir)
}

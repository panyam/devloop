package dagbump

import "fmt"

// DevTag cuts a -dev prerelease of each lib unit of p, a repo in dev mode,
// over the pins dev push committed. Say chakra is at v0.9.9 and requires a
// goapplib pseudo-version. DevTag tags chakra v0.9.10-dev.1 on a detached
// commit, pushes only the tag, and publishes npm under the dev dist-tag, as
// dev push does for a linked npm package. latest still points at v0.9.9.
// It refuses until dev check passes, since the tag would build against
// links CI doesn't have, and when the repo has uncommitted changes or an
// unpushed HEAD. It returns the version per unit.
func (g *Graph) DevTag(p *Project, r *Runner) (map[string]string, error) {
	s, err := ReadDevState(p.Dir)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("%s is not in dev mode; dagbump release tags a repo outside dev mode", p.Name)
	}
	if err := g.DevCheck(p); err != nil {
		return nil, fmt.Errorf("run dagbump push first: %w", err)
	}
	if _, dirty, pushed, err := DevLinkHealth(p.Dir); err != nil {
		return nil, err
	} else if dirty {
		return nil, fmt.Errorf("%s has uncommitted changes", p.Name)
	} else if !pushed {
		return nil, fmt.Errorf("%s's HEAD is on no remote branch; push it first", p.Name)
	}
	vers := map[string]string{}
	for _, u := range p.Units {
		if u.Kind() != "lib" {
			continue
		}
		v, err := g.devRelease(u, r)
		if err != nil {
			return vers, err
		}
		vers[u.Name] = v
	}
	if len(vers) == 0 {
		return nil, fmt.Errorf("%s has no lib unit to tag", p.Name)
	}
	return vers, nil
}

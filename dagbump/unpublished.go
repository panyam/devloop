package dagbump

import (
	"os"
	"strings"
)

// UnpublishedNpm is an npm update in a plan whose target version npm does
// not serve, from an upstream the plan does not release. Nothing in the run
// will publish it, so apply waits for it and then fails. The usual cause is
// a staged tag: the upstream tagged the version without a GitHub release,
// and its npm workflow runs only on a published release.
type UnpublishedNpm struct {
	Unit     string // the unit whose dependency update needs the package
	Package  string
	Version  string // the upstream's tag version, such as v0.8.35
	Upstream *Unit
}

// UnpublishedNpm lists the plan's npm updates that onNpm reports missing.
// onNpm takes "name@version" without the v; NpmServes is the real check.
// It checks each package version once.
func (g *Graph) UnpublishedNpm(plan *Plan, onNpm func(spec string) bool) []UnpublishedNpm {
	releasing := map[*Unit]bool{}
	for _, n := range plan.Nodes {
		if n.Action == "release" && !n.Held {
			releasing[n.Unit] = true
		}
	}
	served := map[string]bool{}
	var out []UnpublishedNpm
	for _, n := range plan.Nodes {
		if n.Action == "none" || n.Held {
			continue
		}
		for _, e := range n.Updates {
			if e.Kind != "npm" || e.Latest == "" || releasing[e.To] {
				continue
			}
			spec := e.Module + "@" + strings.TrimPrefix(e.Latest, "v")
			ok, seen := served[spec]
			if !seen {
				ok = onNpm(spec)
				served[spec] = ok
			}
			if !ok {
				out = append(out, UnpublishedNpm{Unit: n.Unit.Name, Package: e.Module, Version: e.Latest, Upstream: e.To})
			}
		}
	}
	return out
}

// NpmServes reports whether npm serves spec, a "name@version".
func NpmServes(spec string) bool {
	out, err := run(os.TempDir(), nil, "npm", "view", spec, "version")
	return err == nil && out != ""
}

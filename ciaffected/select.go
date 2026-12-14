package ciaffected

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Graph is the repo's Go packages, each named ./dir from the repo root, and who imports whom.
type Graph struct {
	// Module maps each package to its module folder, such as "." or "datasheet".
	Module map[string]string
	// Importers maps a package to the packages that import it, in their own files or their tests.
	Importers map[string][]string
}

// Result is one group's selection.
type Result struct {
	Name     string
	Selected bool
	Why      string // the first reason it was selected, empty when it wasn't
}

// Selection is what a change needs.
type Selection struct {
	All     bool   // every group, and every package
	Why     string // why everything was selected
	Groups  []Result
	Pkgs    []string          // affected packages, sorted
	PkgWhy  map[string]string // why each affected package is affected
	Modules []string          // the config's modules, for grouping Pkgs
	graph   *Graph
}

// Everything selects every group, with why.
func Everything(c *Config, why string) *Selection {
	s := &Selection{All: true, Why: why, Modules: c.GoModules}
	for _, g := range c.Groups {
		s.Groups = append(s.Groups, Result{Name: g.Name, Selected: true, Why: why})
	}
	return s
}

// Select picks the groups and packages files need. A file that the config's everything matches,
// or that nothing claims, selects everything.
func Select(c *Config, g *Graph, files []string) *Selection {
	pkgs := map[string]string{}
	pkgDirs := map[string]bool{}
	for p := range g.Module {
		pkgDirs[p] = true
	}
	groupWhy := map[string]string{}
	for _, f := range files {
		f = strings.TrimPrefix(path.Clean(f), "./")
		if glob, ok := firstMatch(c.Everything, f); ok {
			return Everything(c, fmt.Sprintf("%s matches everything's %s", f, glob))
		}
		if _, ok := firstMatch(c.Ignore, f); ok {
			continue
		}
		claimed := false
		for _, grp := range c.Groups {
			if glob, ok := firstMatch(grp.Paths, f); ok {
				claimed = true
				if groupWhy[grp.Name] == "" {
					groupWhy[grp.Name] = fmt.Sprintf("%s matches %s", f, glob)
				}
			}
		}
		if p, ok := owningPkg(pkgDirs, f); ok {
			claimed = true
			if _, seen := pkgs[p]; !seen {
				pkgs[p] = fmt.Sprintf("%s is in package %s", f, p)
			}
		}
		if !claimed {
			return Everything(c, fmt.Sprintf("no group or Go package claims %s", f))
		}
	}

	// Each importer of an affected package is affected too.
	queue := make([]string, 0, len(pkgs))
	for p := range pkgs {
		queue = append(queue, p)
	}
	sort.Strings(queue)
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, imp := range g.Importers[p] {
			if _, seen := pkgs[imp]; !seen {
				pkgs[imp] = fmt.Sprintf("%s imports %s", imp, p)
				queue = append(queue, imp)
			}
		}
	}

	s := &Selection{PkgWhy: pkgs, Modules: c.GoModules, graph: g}
	for p := range pkgs {
		s.Pkgs = append(s.Pkgs, p)
	}
	sort.Strings(s.Pkgs)
	for _, grp := range c.Groups {
		r := Result{Name: grp.Name}
		switch {
		case grp.Always:
			r.Selected, r.Why = true, "always"
		case groupWhy[grp.Name] != "":
			r.Selected, r.Why = true, groupWhy[grp.Name]
		default:
			for _, p := range s.Pkgs {
				if pat, ok := firstPkgMatch(grp.Go, p); ok {
					r.Selected, r.Why = true, fmt.Sprintf("%s matches %s; %s", p, pat, pkgs[p])
					break
				}
			}
		}
		s.Groups = append(s.Groups, r)
	}
	return s
}

// owningPkg finds the package a file belongs to: the package in the file's own folder, or the
// package whose testdata/ folder holds it. A file in any other folder belongs to no package, even
// under a package's folder, so it falls to the groups' paths or selects everything.
func owningPkg(pkgDirs map[string]bool, f string) (string, bool) {
	dir := path.Dir(f)
	if i := strings.Index("/"+dir+"/", "/testdata/"); i >= 0 {
		dir = path.Clean("/" + dir)[:i]
		dir = strings.TrimPrefix(dir, "/")
		if dir == "" {
			dir = "."
		}
	}
	p := "./" + dir
	if dir == "." {
		p = "."
	}
	return p, pkgDirs[p]
}

func firstPkgMatch(patterns []string, pkg string) (string, bool) {
	for _, pat := range patterns {
		if matchPkg(pat, pkg) {
			return pat, true
		}
	}
	return "", false
}

// Selected reports whether the named group is selected.
func (s *Selection) Selected(name string) bool {
	for _, r := range s.Groups {
		if r.Name == name {
			return r.Selected
		}
	}
	return false
}

// ModulePkgs lists the affected packages in module, as go test takes them from that module's
// folder: ./x for a package at <module>/x. With everything selected it's ./... .
func (s *Selection) ModulePkgs(module string) []string {
	if s.All {
		return []string{"./..."}
	}
	var out []string
	for _, p := range s.Pkgs {
		if s.graph == nil || s.graph.Module[p] != module {
			continue
		}
		if module == "." {
			out = append(out, p)
			continue
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, "./"+module), "/")
		if rel == "" {
			out = append(out, ".")
		} else {
			out = append(out, "./"+rel)
		}
	}
	return out
}

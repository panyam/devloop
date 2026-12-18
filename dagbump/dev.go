package dagbump

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// DevLink is one manifest project that a repo in dev mode builds from a local
// clone in place of its released versions.
type DevLink struct {
	Project string `json:"project"`
	// Dir is the absolute folder of the clone the links point at.
	Dir string `json:"dir"`
	// Modules maps each Go module path of the project to its absolute folder.
	Modules map[string]string `json:"modules,omitempty"`
	// Npm maps each public npm package name of the project to its absolute folder.
	Npm map[string]string `json:"npm,omitempty"`
}

// NpmLink is one installed package entry that dev mode points at a clone.
type NpmLink struct {
	Package string `json:"package"`
	// Path is the absolute node_modules entry, such as web/node_modules/@acme/kit.
	Path string `json:"path"`
	// Target is the absolute package folder in the linked clone.
	Target string `json:"target"`
}

// DevPlan is what dev mode writes for one repo. DevLinks builds it and
// changes nothing on disk.
type DevPlan struct {
	Project *Project
	// Links holds every manifest project the repo depends on, directly or
	// through other manifest projects, sorted by name.
	Links []*DevLink
	// WorkFile is "go.work", or "dev.go.work" when the repo tracks its own
	// go.work. A dev.go.work takes effect only with GOWORK pointing at it.
	WorkFile string
	// GoWork is the file's content, nil when no Go module is linked.
	GoWork []byte
	Npm    []*NpmLink
	// Warnings name links that could not be made, such as a package that
	// is not installed.
	Warnings []string
}

// DevLinks works out dev mode for project name. Every manifest project below
// it in the graph is linked, not only its direct dependencies: a local clone
// can require newer versions of shared dependencies than the repo pins, and
// Go then lifts them for the whole build. to maps a project name to another
// clone folder, such as a feature worktree, in place of its manifest path.
func (g *Graph) DevLinks(name string, to map[string]string) (*DevPlan, error) {
	p := g.Project(name)
	if p == nil {
		return nil, fmt.Errorf("no project %q", name)
	}
	if p.LoadErr != nil && len(p.Units) == 0 {
		return nil, fmt.Errorf("%s: %w", p.Name, p.LoadErr)
	}
	seen := map[*Project]bool{p: true}
	var below []*Project
	queue := append([]*Unit{}, p.Units...)
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, e := range g.Deps[u] {
			if q := e.To.Project; !seen[q] {
				seen[q] = true
				below = append(below, q)
				queue = append(queue, q.Units...)
			}
		}
	}
	sort.Slice(below, func(i, j int) bool { return below[i].Name < below[j].Name })
	for n := range to {
		found := false
		for _, q := range below {
			found = found || q.Name == n
		}
		if !found {
			return nil, fmt.Errorf("--to %s: %s does not depend on it", n, p.Name)
		}
	}

	plan := &DevPlan{Project: p}
	for _, q := range below {
		dir := q.Dir
		if d, ok := to[q.Name]; ok {
			abs, err := filepath.Abs(ExpandPath(d))
			if err != nil {
				return nil, err
			}
			dir = abs
		}
		l := &DevLink{Project: q.Name, Dir: dir, Modules: map[string]string{}, Npm: map[string]string{}}
		for _, m := range q.Modules {
			folder := filepath.Join(dir, m.Dir)
			if _, err := os.Stat(filepath.Join(folder, "go.mod")); err == nil {
				l.Modules[m.Path] = folder
			}
		}
		for _, n := range q.Npm {
			if !n.Private && n.Name != "" {
				l.Npm[n.Name] = filepath.Join(dir, n.Dir)
			}
		}
		plan.Links = append(plan.Links, l)
	}
	if err := plan.goWork(); err != nil {
		return nil, err
	}
	plan.npmLinks()
	return plan, nil
}

// goWork builds the go.work content: a use line for each of the repo's own
// modules, or the uses of its tracked go.work, and one replace per linked
// module.
func (d *DevPlan) goWork() error {
	p := d.Project
	var linked []string
	folder := map[string]string{}
	for _, l := range d.Links {
		for mod, dir := range l.Modules {
			linked = append(linked, mod)
			folder[mod] = dir
		}
	}
	if len(linked) == 0 || len(p.Modules) == 0 {
		return nil
	}
	sort.Strings(linked)

	d.WorkFile = "go.work"
	wf := &modfile.WorkFile{Syntax: &modfile.FileSyntax{}}
	if _, err := git(p.Dir, "ls-files", "--error-unmatch", "go.work"); err == nil {
		d.WorkFile = "dev.go.work"
		full := filepath.Join(p.Dir, "go.work")
		data, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		if wf, err = modfile.ParseWork(full, data, nil); err != nil {
			return err
		}
	} else {
		for _, m := range p.Modules {
			use := "."
			if m.Dir != "" {
				use = "./" + m.Dir
			}
			if err := wf.AddUse(use, ""); err != nil {
				return err
			}
		}
	}

	goVersion := ""
	if wf.Go != nil {
		goVersion = wf.Go.Version
	}
	raise := func(file string) {
		data, err := os.ReadFile(file)
		if err != nil {
			return
		}
		f, err := modfile.ParseLax(file, data, nil)
		if err == nil && f.Go != nil && (goVersion == "" || semver.Compare("v"+f.Go.Version, "v"+goVersion) > 0) {
			goVersion = f.Go.Version
		}
	}
	for _, m := range p.Modules {
		raise(filepath.Join(p.Dir, m.Dir, "go.mod"))
	}
	for _, mod := range linked {
		raise(filepath.Join(folder[mod], "go.mod"))
	}
	if goVersion != "" {
		if err := wf.AddGoStmt(goVersion); err != nil {
			return err
		}
	}
	for _, mod := range linked {
		if err := wf.AddReplace(mod, "", folder[mod], ""); err != nil {
			return err
		}
	}
	wf.SortBlocks()
	wf.Cleanup()
	d.GoWork = modfile.Format(wf.Syntax)
	return nil
}

// npmLinks finds the installed entry of each linked package that one of the
// repo's package.json files depends on: the nearest node_modules/<name> from
// the package's folder up to the repo root. A dependency that is already a
// local spec (workspace:, link:, file:) stays as it is.
func (d *DevPlan) npmLinks() {
	target := map[string]string{}
	for _, l := range d.Links {
		for name, dir := range l.Npm {
			target[name] = dir
		}
	}
	if len(target) == 0 {
		return
	}
	p := d.Project
	done := map[string]bool{}
	for _, n := range p.Npm {
		for _, name := range sortedKeys(n.Deps) {
			to, ok := target[name]
			if !ok || localNpmSpec(n.Deps[name].Spec) {
				continue
			}
			entry := ""
			for dir := filepath.Join(p.Dir, n.Dir); ; dir = filepath.Dir(dir) {
				cand := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
				if _, err := os.Lstat(cand); err == nil {
					entry = cand
					break
				}
				if dir == p.Dir || !strings.HasPrefix(dir, p.Dir) {
					break
				}
			}
			if entry == "" {
				d.Warnings = append(d.Warnings, fmt.Sprintf("%s: %s is not installed; install, then run dev on again", path.Join(n.Dir, "package.json"), name))
				continue
			}
			if done[entry] {
				continue
			}
			done[entry] = true
			d.Npm = append(d.Npm, &NpmLink{Package: name, Path: entry, Target: to})
		}
	}
	sort.Slice(d.Npm, func(i, j int) bool { return d.Npm[i].Path < d.Npm[j].Path })
}

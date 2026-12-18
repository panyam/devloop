package dagbump

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// Edge says unit From depends on unit To.
type Edge struct {
	From, To *Unit
	Kind     string // go | npm | manual
	// Module is the dependency's module path or npm package name.
	Module string
	// FromDir is the folder of the requiring go.mod or package.json in From's project.
	FromDir  string
	Required string
	Latest   string
	Lagging  bool
	// Propagates is true when a release of To forces a release of From: the
	// requiring module is one From tags, or a public package's runtime dep.
	Propagates bool
	// LocalReplace is set when the requiring go.mod replaces the dependency
	// with a local folder.
	LocalReplace string
	// ReplaceVersion is set when that replace names a version on its left
	// side, so it only applies while the requirement stays at that version.
	ReplaceVersion string
	// PinsUnreleased is set when a requirement pins work To hasn't released:
	// a Go pseudo-version, or a -dev prerelease, as dagbump dev push pins.
	// To must release before From can.
	PinsUnreleased bool
}

// IsDevVersion reports whether v is a -dev prerelease, such as v0.8.37-dev.2
// or the npm spec 0.8.37-dev.2. dagbump dev push cuts these.
func IsDevVersion(v string) bool {
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return semver.IsValid(v) && strings.HasPrefix(semver.Prerelease(v), "-dev.")
}

// ResolvesLocally reports whether a local replace still covers the edge once
// its requirement moves to Latest. A replace that names a version covers
// only that version.
func (e *Edge) ResolvesLocally() bool {
	return e.LocalReplace != "" && (e.ReplaceVersion == "" || e.ReplaceVersion == e.Latest)
}

// Graph is the loaded DAG. Its nodes are units.
type Graph struct {
	Manifest *Manifest
	Projects []*Project
	Units    []*Unit
	Edges    []*Edge
	Deps     map[*Unit][]*Edge // edges out of a unit (its dependencies)
	Users    map[*Unit][]*Edge // edges into a unit (its dependents)
	byName   map[string]*Unit
	projects map[string]*Project
}

// BuildGraph loads every non-skipped project in the manifest and derives the edges.
func BuildGraph(m *Manifest) (*Graph, error) {
	var ignore []*regexp.Regexp
	for _, s := range m.IgnoreCommits {
		re, err := regexp.Compile(s)
		if err != nil {
			return nil, fmt.Errorf("ignore_commits %q: %w", s, err)
		}
		ignore = append(ignore, re)
	}
	var specs []*ProjectSpec
	for _, s := range m.Projects {
		if !s.Skip {
			specs = append(specs, s)
		}
	}
	projects := make([]*Project, len(specs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, s := range specs {
		wg.Add(1)
		go func(i int, s *ProjectSpec) {
			defer wg.Done()
			sem <- struct{}{}
			projects[i] = LoadProject(s, ignore, m.IgnorePaths, m.Tools, m.Hosts)
			<-sem
		}(i, s)
	}
	wg.Wait()
	return NewGraph(m, projects)
}

// NewGraph derives the edges between already loaded projects.
func NewGraph(m *Manifest, projects []*Project) (*Graph, error) {
	g := &Graph{
		Manifest: m,
		Projects: projects,
		Deps:     map[*Unit][]*Edge{},
		Users:    map[*Unit][]*Edge{},
		byName:   map[string]*Unit{},
		projects: map[string]*Project{},
	}
	type ownedMod struct {
		u *Unit
		m *GoModule
	}
	goIndex := map[string]ownedMod{}
	npmIndex := map[string]*Unit{}
	for _, p := range projects {
		g.projects[p.Name] = p
		for _, u := range p.Units {
			g.Units = append(g.Units, u)
			g.byName[u.Name] = u
			for _, mod := range append(append([]*GoModule{}, u.Modules...), u.Follow...) {
				if prev, ok := goIndex[mod.Path]; ok && prev.u.Project != p {
					p.Warnings = append(p.Warnings, fmt.Sprintf("module %s is also in %s", mod.Path, prev.u.Project.Name))
					continue
				}
				goIndex[mod.Path] = ownedMod{u, mod}
			}
			for _, n := range u.PublicNpm() {
				npmIndex[n.Name] = u
			}
		}
	}

	for _, p := range projects {
		replaced := map[string]map[string]bool{} // dependency project -> files pointing it at a local folder
		pinned := map[string]map[string]string{} // dependency project -> file -> version its replace names
		for _, u := range p.Units {
			tagged := map[*GoModule]bool{}
			for _, m := range u.Modules {
				tagged[m] = true
			}
			for _, mod := range append(append([]*GoModule{}, u.Modules...), u.Follow...) {
				for _, req := range sortedKeys(mod.Requires) {
					o, ok := goIndex[req]
					if !ok || o.u == u {
						continue
					}
					e := &Edge{
						From: u, To: o.u, Kind: "go", Module: req, FromDir: mod.Dir,
						Required:       mod.Requires[req],
						Latest:         p2latest(o.u, o.m),
						Propagates:     tagged[mod],
						LocalReplace:   mod.LocalReplaces[req],
						ReplaceVersion: mod.ReplaceVersions[req],
					}
					e.Lagging = e.Latest != "" && semver.Compare(e.Latest, e.Required) > 0
					e.PinsUnreleased = module.IsPseudoVersion(e.Required) || IsDevVersion(e.Required)
					if e.LocalReplace != "" && e.Propagates && o.u.Project != p {
						if e.ReplaceVersion != "" {
							if pinned[o.u.Project.Name] == nil {
								pinned[o.u.Project.Name] = map[string]string{}
							}
							pinned[o.u.Project.Name][modFile(mod.Dir)] = e.ReplaceVersion
						} else {
							if replaced[o.u.Project.Name] == nil {
								replaced[o.u.Project.Name] = map[string]bool{}
							}
							replaced[o.u.Project.Name][modFile(mod.Dir)] = true
						}
					}
					g.add(e)
				}
			}
			for _, n := range u.Npm {
				for _, name := range sortedKeys(n.Deps) {
					to, ok := npmIndex[name]
					if !ok || to == u {
						continue
					}
					d := n.Deps[name]
					var pkg *NpmPackage
					for _, x := range to.PublicNpm() {
						if x.Name == name {
							pkg = x
						}
					}
					e := &Edge{From: u, To: to, Kind: "npm", Module: name, FromDir: n.Dir, Required: d.Spec,
						Latest: to.NpmLatest(pkg), Propagates: npmPropagates(u, n, d.Section)}
					peerLags := false
					if d.Peer != "" && !localNpmSpec(d.Peer) {
						e.Propagates = e.Propagates || npmPropagates(u, n, "peerDependencies")
						if have := npmHave(NpmDep{Spec: d.Peer}); have != "" && e.Latest != "" && semver.Compare(e.Latest, have) > 0 {
							peerLags, e.Required = true, d.Peer
						}
					}
					if localNpmSpec(d.Spec) {
						e.LocalReplace = d.Spec
						if e.Propagates || n.Dir != "" {
							if replaced[to.Project.Name] == nil {
								replaced[to.Project.Name] = map[string]bool{}
							}
							replaced[to.Project.Name][path.Join(n.Dir, "package.json")] = true
						}
					} else if have := npmHave(d); have != "" && e.Latest != "" {
						e.Lagging = semver.Compare(e.Latest, have) > 0
					}
					e.Lagging = e.Lagging || peerLags
					e.PinsUnreleased = IsDevVersion(d.Spec)
					g.add(e)
				}
			}
		}
		for _, name := range sortedKeys(replaced) {
			files := sortedKeys(replaced[name])
			where := files[0]
			if len(files) > 1 {
				where = fmt.Sprintf("%s and %d more", files[0], len(files)-1)
			}
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s replaces %s with a local folder; builds and the update check use that clone, so the check proves nothing about the release", where, name))
		}
		for _, name := range sortedKeys(pinned) {
			for _, file := range sortedKeys(pinned[name]) {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s replaces %s with a local folder only at %s; once the require moves past it, builds use the release", file, name, pinned[name][file]))
			}
		}
	}
	for _, p := range projects {
		from := p.MainUnit()
		if from == nil {
			continue
		}
		for _, dep := range p.Spec.DependsOn {
			to, ok := g.byName[dep]
			if !ok {
				p.Warnings = append(p.Warnings, fmt.Sprintf("depends_on %q is not in the manifest", dep))
				continue
			}
			g.add(&Edge{From: from, To: to, Kind: "manual", Module: dep, Propagates: true})
		}
	}
	return g, nil
}

// p2latest is the version a consumer should require for a module: its own
// latest tag. Modules of a changed-versioning unit can lag the unit.
func p2latest(u *Unit, m *GoModule) string { return u.Project.LatestFor(m.TagPrefix) }

func modFile(dir string) string {
	if dir == "" {
		return "go.mod"
	}
	return dir + "/go.mod"
}

// npmPropagates says whether a release of an npm dependency pulls u into a
// plan. In a lib only a public package counts, since a private one (an
// example, a docs site) ships nothing. In an app every package counts,
// since app package.json files are nearly always private (issue 49).
// devDependencies follow the repo's npm_dev_deps, which defaults to true
// for apps and false for libs.
func npmPropagates(u *Unit, n *NpmPackage, section string) bool {
	app := u.Kind() == "app"
	if n.Private && !app {
		return false
	}
	if section != "devDependencies" {
		return true
	}
	if c := u.Project.Config; c != nil && c.NpmDevDeps != nil {
		return *c.NpmDevDeps
	}
	return app
}

// localNpmSpec is true for a spec that points at a folder, not a registry version.
func localNpmSpec(spec string) bool {
	for _, p := range []string{"link:", "file:", "workspace:", "portal:"} {
		if strings.HasPrefix(spec, p) {
			return true
		}
	}
	return false
}

// npmHave is the version a package currently gets: the locked one, else the
// floor of the spec. "*" with no lock counts as up to date.
func npmHave(d NpmDep) string {
	if d.Locked != "" {
		return "v" + d.Locked
	}
	spec := strings.TrimLeft(d.Spec, "^~>= ")
	if i := strings.IndexAny(spec, " <|"); i >= 0 {
		spec = spec[:i]
	}
	if spec == "" || spec == "*" || spec == "latest" {
		return ""
	}
	if v := "v" + spec; semver.IsValid(v) {
		return v
	}
	return ""
}

func (g *Graph) add(e *Edge) {
	g.Edges = append(g.Edges, e)
	g.Deps[e.From] = append(g.Deps[e.From], e)
	g.Users[e.To] = append(g.Users[e.To], e)
}

// Get finds a unit by name. A project name (or path) gives its main unit.
func (g *Graph) Get(name string) (*Unit, error) {
	if u, ok := g.byName[name]; ok {
		return u, nil
	}
	if p := g.Project(name); p != nil && p.MainUnit() != nil {
		return p.MainUnit(), nil
	} else if p != nil && p.LoadErr != nil {
		return nil, fmt.Errorf("%s: %w", p.Name, p.LoadErr)
	}
	return nil, fmt.Errorf("no project or unit %q in %s", name, CompactPath(g.Manifest.Path()))
}

// Project finds a project by manifest name or path.
func (g *Graph) Project(name string) *Project {
	if p, ok := g.projects[name]; ok {
		return p
	}
	if s := g.Manifest.Find(name); s != nil {
		return g.projects[s.Name]
	}
	return nil
}

// NotLoaded returns the projects whose clone or .dagbump.yaml failed to
// load, in manifest order. They have no units, so loops over Units never
// see them; list, status and plan report them from here.
func (g *Graph) NotLoaded() []*Project {
	var out []*Project
	for _, p := range g.Projects {
		if p.LoadErr != nil && len(p.Units) == 0 {
			out = append(out, p)
		}
	}
	return out
}

// LaggingDeps returns the edges out of u whose required version is behind
// the dependency's latest tag.
func (g *Graph) LaggingDeps(u *Unit, propagatingOnly bool) []*Edge {
	var out []*Edge
	for _, e := range g.Deps[u] {
		if e.Lagging && (e.Propagates || !propagatingOnly) {
			out = append(out, e)
		}
	}
	return out
}

// DependsOn lists the units u's tagged modules depend on.
func (g *Graph) DependsOn(u *Unit) []string {
	seen := map[string]bool{}
	for _, e := range g.Deps[u] {
		if e.Propagates {
			seen[e.To.Name] = true
		}
	}
	return sortedKeys(seen)
}

// Waves orders the given units into release waves: every unit comes after
// the units it depends on. Waves are sorted by name for stable output.
func (g *Graph) Waves(set map[*Unit]bool) ([][]*Unit, error) {
	waves, err := g.waves(set, false)
	if err == nil {
		return waves, nil
	}
	// A cycle through untagged modules (examples, tests) does not constrain
	// releases; retry with only the edges that propagate.
	if w, err2 := g.waves(set, true); err2 == nil {
		return w, nil
	}
	return nil, err
}

func (g *Graph) waves(set map[*Unit]bool, propagatingOnly bool) ([][]*Unit, error) {
	deps := map[*Unit]map[*Unit]bool{}
	for u := range set {
		deps[u] = map[*Unit]bool{}
		for _, e := range g.Deps[u] {
			if set[e.To] && (!propagatingOnly || e.Propagates) {
				deps[u][e.To] = true
			}
		}
	}
	var waves [][]*Unit
	done := map[*Unit]bool{}
	for len(done) < len(set) {
		var wave []*Unit
		for u := range set {
			if done[u] {
				continue
			}
			ready := true
			for d := range deps[u] {
				if !done[d] {
					ready = false
					break
				}
			}
			if ready {
				wave = append(wave, u)
			}
		}
		if len(wave) == 0 {
			var stuck []string
			for u := range set {
				if !done[u] {
					stuck = append(stuck, u.Name)
				}
			}
			sort.Strings(stuck)
			return nil, fmt.Errorf("dependency cycle among: %s", strings.Join(stuck, ", "))
		}
		sort.Slice(wave, func(i, j int) bool { return wave[i].Name < wave[j].Name })
		for _, u := range wave {
			done[u] = true
		}
		waves = append(waves, wave)
	}
	return waves, nil
}

// PlanNode is one unit in a plan.
type PlanNode struct {
	Unit *Unit
	Wave int
	Seed bool
	// Held units stay at their current tag: the plan file marks them skip,
	// and dependents do not wait on them.
	Held bool
	// Action is release (tag a new version), update (dependency bump only,
	// for apps) or none.
	Action  string
	Reasons []string
	// Updates are the dependency edges to move to their latest versions.
	Updates []*Edge
	// Security lists the advisories the unit's update fixes.
	Security []Finding
}

// Plan is the ordered set of releases.
type Plan struct {
	Nodes []*PlanNode // in wave order
}

// PlanOptions picks the seeds of a plan.
type PlanOptions struct {
	Seeds   []*Unit
	Changed bool // add every lib with unreleased commits or lagging deps as a seed
	Exclude map[string]bool
	// Hold names units that count as at their current tag, such as units
	// skipped in an earlier plan. They stay in the plan, marked skip, and
	// pull in no dependents.
	Hold map[string]bool
	// Security seeds each named unit with findings it can fix (plan --vuln).
	Security map[string][]Finding
	// Target keeps only the targets and the units below them, so a plan
	// from a dependency stops at the repo being released (plan --to). Other
	// dependents of the seeds are left lagging.
	Target []*Unit
}

// SeedsFor resolves a name to units: a unit name gives that unit, a project
// name gives all of the project's units.
func (g *Graph) SeedsFor(name string) ([]*Unit, error) {
	if u, ok := g.byName[name]; ok && !u.Main {
		return []*Unit{u}, nil
	}
	if p := g.Project(name); p != nil {
		if p.LoadErr != nil && len(p.Units) == 0 {
			return nil, fmt.Errorf("%s: %w", p.Name, p.LoadErr)
		}
		return p.Units, nil
	}
	if u, ok := g.byName[name]; ok {
		return []*Unit{u}, nil
	}
	return nil, fmt.Errorf("no project or unit %q", name)
}

func (g *Graph) excluded(opts PlanOptions, u *Unit) bool {
	return opts.Exclude[u.Name] || opts.Exclude[u.Project.Name]
}

// Plan works out which units need a release because of the seeds: the seeds
// plus everything downstream of them, in dependency order. It reads live
// state, so running it again mid-cascade shows what is left.
func (g *Graph) Plan(opts PlanOptions) (*Plan, error) {
	set := map[*Unit]bool{}
	seed := map[*Unit]bool{}
	var queue []*Unit
	addSeed := func(u *Unit) {
		if g.excluded(opts, u) || set[u] {
			return
		}
		set[u], seed[u] = true, true
		queue = append(queue, u)
	}
	for _, u := range opts.Seeds {
		addSeed(u)
	}
	for i := 0; i < len(queue); i++ {
		for _, e := range g.Deps[queue[i]] {
			if e.PinsUnreleased {
				addSeed(e.To)
			}
		}
	}
	for _, name := range sortedKeys(opts.Security) {
		if u, ok := g.byName[name]; ok {
			addSeed(u)
		}
	}
	if opts.Changed {
		for _, u := range g.Units {
			if u.Project.LoadErr == nil && u.Kind() == "lib" && (len(u.Unreleased) > 0 || len(g.LaggingDeps(u, true)) > 0) {
				addSeed(u)
			}
		}
	}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		if opts.Hold[u.Name] {
			continue
		}
		for _, e := range g.Users[u] {
			if e.Propagates && !set[e.From] && !g.excluded(opts, e.From) {
				set[e.From] = true
				queue = append(queue, e.From)
			}
		}
	}

	if len(opts.Target) > 0 {
		below := map[*Unit]bool{}
		queue := append([]*Unit{}, opts.Target...)
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			if below[u] {
				continue
			}
			below[u] = true
			for _, e := range g.Deps[u] {
				queue = append(queue, e.To)
			}
		}
		for u := range set {
			if !below[u] {
				delete(set, u)
				delete(seed, u)
			}
		}
	}
	waves, err := g.Waves(set)
	if err != nil {
		return nil, err
	}
	plan := &Plan{}
	action := map[*Unit]string{}
	for wi, wave := range waves {
		for _, u := range wave {
			n := &PlanNode{Unit: u, Wave: wi + 1, Seed: seed[u], Action: "none"}
			trigger := false
			if len(u.Unreleased) > 0 {
				trigger = true
				n.Reasons = append(n.Reasons, fmt.Sprintf("%d unreleased commit(s) since %s", len(u.Unreleased), u.Version))
			}
			seen := map[string]bool{}
			for _, e := range g.Deps[u] {
				upstreamReleasing := set[e.To] && action[e.To] == "release" && !opts.Hold[e.To.Name] && !(e.Kind == "npm" && e.LocalReplace != "")
				if !e.Lagging && !upstreamReleasing {
					continue
				}
				if e.Propagates {
					trigger = true
				}
				key := e.FromDir + "|" + e.Module
				if !seen[key] {
					seen[key] = true
					n.Updates = append(n.Updates, e)
				}
				if upstreamReleasing && e.Propagates && !seen["r|"+e.To.Name] {
					seen["r|"+e.To.Name] = true
					n.Reasons = append(n.Reasons, fmt.Sprintf("depends on %s, which is being released", e.To.Name))
				} else if e.Lagging && e.Propagates && !seen["l|"+e.Module] {
					seen["l|"+e.Module] = true
					n.Reasons = append(n.Reasons, fmt.Sprintf("requires %s %s, latest is %s", e.Module, e.Required, e.Latest))
				}
			}
			if u.Project.LoadErr != nil {
				n.Reasons = append(n.Reasons, "load error: "+u.Project.LoadErr.Error())
			}
			if fs := opts.Security[u.Name]; len(fs) > 0 {
				trigger = true
				n.Security = fs
				for _, f := range fs {
					n.Reasons = append(n.Reasons, "security: "+f.String())
				}
			}
			if trigger {
				if u.Kind() == "lib" {
					n.Action = "release"
				} else {
					n.Action = "update"
				}
			} else if n.Seed {
				n.Reasons = append(n.Reasons, "nothing unreleased")
			}
			if opts.Hold[u.Name] {
				n.Held = true
				n.Reasons = append(n.Reasons, "held at "+dashIfEmpty(u.Version)+": skipped in the carried plan")
			}
			action[u] = n.Action
			plan.Nodes = append(plan.Nodes, n)
		}
	}
	// Within a wave, units with security fixes go first.
	sort.SliceStable(plan.Nodes, func(i, j int) bool {
		a, b := plan.Nodes[i], plan.Nodes[j]
		if a.Wave != b.Wave {
			return a.Wave < b.Wave
		}
		return len(a.Security) > 0 && len(b.Security) == 0
	})
	return plan, nil
}

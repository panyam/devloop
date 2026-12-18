package dagbump

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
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
	// Head is the clone's HEAD when dev on first linked it. DevPin pins only
	// clones that have moved past it, unless told otherwise.
	Head string `json:"head,omitempty"`
	// Worktree is set when Dir is a worktree dev on made for this repo,
	// because the clone could not be shared (see Isolation). dev on again
	// keeps it, and dev off removes it once it holds nothing unpushed.
	Worktree bool `json:"worktree,omitempty"`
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
	// is not installed. Each warning appears once.
	Warnings []string
	// Dups lists each peer that loads twice once the links are made, once
	// per pair of folders.
	Dups []PeerDup
	// Shared lists entries inside the clones that already point where dev
	// on would link them, because another repo's dev on linked them. Apply
	// records them as shared and changes nothing on disk.
	Shared []*NpmLink
	// Owners names the repo in dev mode that linked each shared entry, by
	// its path. NoteOwners fills it.
	Owners map[string]string
}

// PeerDup is a peer dependency of a linked package that Node loads twice:
// once as the repo resolves it, and once as the package's clone does. Two
// copies of a package such as solid-js break its shared state.
type PeerDup struct {
	// Peer is the package that loads twice, such as solid-js.
	Peer string
	// Package is the linked package whose clone loads the second copy.
	Package string
	// Mine and Theirs are the real folders of the two copies: the repo's,
	// then the clone's.
	Mine, Theirs string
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
	below := g.below(p)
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
	from := map[*NpmLink]string{}
	warned := map[string]bool{}
	warn := func(w string) {
		if !warned[w] {
			warned[w] = true
			d.Warnings = append(d.Warnings, w)
		}
	}
	for _, n := range p.Npm {
		for _, name := range sortedKeys(n.Deps) {
			to, ok := target[name]
			if !ok || localNpmSpec(n.Deps[name].Spec) {
				continue
			}
			entry, dir := nearestEntry(filepath.Join(p.Dir, n.Dir), p.Dir, name)
			if entry == "" {
				warn(fmt.Sprintf("%s: %s is not installed; install, then run dev on again", path.Join(n.Dir, "package.json"), name))
				continue
			}
			if done[entry] {
				continue
			}
			done[entry] = true
			l := &NpmLink{Package: name, Path: entry, Target: to}
			d.Npm = append(d.Npm, l)
			from[l] = dir
		}
	}
	d.cloneLinks(target, done)
	sort.Slice(d.Npm, func(i, j int) bool { return d.Npm[i].Path < d.Npm[j].Path })
	seen := map[PeerDup]bool{}
	for _, l := range d.Npm {
		if from[l] == "" {
			continue
		}
		dups, warnings := d.peerCheck(l.Package, from[l], l.Target)
		for _, w := range warnings {
			warn(w)
		}
		for _, dup := range dups {
			if !seen[dup] {
				seen[dup] = true
				d.Dups = append(d.Dups, dup)
			}
		}
	}
}

// cloneLinks links the entries a linked package resolves from its own clone
// for other linked packages. goapplib's tsappkit-solid devDepends on
// tsappkit ^0.1.0, so its node_modules holds the published 0.1.0, and the
// linked tsappkit-solid would load that copy instead of the clone's
// tsappkit. It follows each new link's target too. It skips an entry that
// already resolves to the target, such as one another worktree's dev on
// made, so this worktree's dev off leaves that entry alone.
func (d *DevPlan) cloneLinks(target map[string]string, done map[string]bool) {
	cloneOf := map[string]string{}
	for _, l := range d.Links {
		for _, dir := range l.Npm {
			cloneOf[dir] = l.Dir
		}
	}
	var queue []string
	queued := map[string]bool{}
	add := func(dir string) {
		if !queued[dir] {
			queued[dir] = true
			queue = append(queue, dir)
		}
	}
	for _, l := range d.Npm {
		add(l.Target)
	}
	// A refresh plans the entries this repo's dev on linked before, though
	// they already point at the clone: Apply turns dev mode off first, and
	// that restores them.
	owned := map[string]bool{}
	if s, err := ReadDevState(d.Project.Dir); err == nil && s != nil {
		for _, n := range s.Npm {
			owned[n.Path] = !n.Shared
		}
	}
	for i := 0; i < len(queue); i++ {
		dir := queue[i]
		root := cloneOf[dir]
		if root == "" {
			continue
		}
		for _, name := range npmDepNames(dir) {
			to, ok := target[name]
			if !ok || to == dir {
				continue
			}
			entry, _ := nearestEntry(dir, root, name)
			if entry == "" || done[entry] {
				continue
			}
			if sameFolder(entry, to) && !owned[entry] {
				done[entry] = true
				d.Shared = append(d.Shared, &NpmLink{Package: name, Path: entry, Target: to})
				add(to)
				continue
			}
			done[entry] = true
			d.Npm = append(d.Npm, &NpmLink{Package: name, Path: entry, Target: to})
			add(to)
		}
	}
}

// npmDepNames lists the packages the package.json in dir names in any
// dependency section.
func npmDepNames(dir string) []string {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil
	}
	var pj map[string]json.RawMessage
	if json.Unmarshal(data, &pj) != nil {
		return nil
	}
	names := map[string]bool{}
	for _, section := range []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
		var deps map[string]string
		if json.Unmarshal(pj[section], &deps) == nil {
			for n := range deps {
				names[n] = true
			}
		}
	}
	return sortedKeys(names)
}

func sameFolder(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// nearestEntry is the nearest node_modules/name from dir up to root, and the
// folder holding that node_modules, or "" when there is none.
func nearestEntry(dir, root, name string) (string, string) {
	for ; ; dir = filepath.Dir(dir) {
		cand := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
		if _, err := os.Lstat(cand); err == nil {
			return cand, dir
		}
		if dir == root || !strings.HasPrefix(dir, root) {
			return "", ""
		}
	}
}

// peerCheck checks each peer dependency of the linked package. Node
// resolves a linked package's imports from the clone's real folder, so a peer
// such as solid-js can load once from the repo and once from the clone. It
// also warns when the clone can't resolve a peer the repo has. Both sides
// resolve through the planned links, so the check sees what Node loads after
// dev on.
func (d *DevPlan) peerCheck(pkg, from, target string) ([]PeerDup, []string) {
	data, err := os.ReadFile(filepath.Join(target, "package.json"))
	if err != nil {
		return nil, nil
	}
	var pj struct {
		Peers map[string]string `json:"peerDependencies"`
	}
	if json.Unmarshal(data, &pj) != nil {
		return nil, nil
	}
	var dups []PeerDup
	var out []string
	for _, peer := range sortedKeys(pj.Peers) {
		mine := d.resolve(from, peer)
		if mine == "" {
			continue
		}
		theirs := d.resolve(target, peer)
		switch {
		case theirs == "":
			out = append(out, fmt.Sprintf("%s: the clone at %s can't find its peer %s; install in the clone", pkg, CompactPath(target), peer))
		case theirs != mine:
			dups = append(dups, PeerDup{Peer: peer, Package: pkg, Mine: mine, Theirs: theirs})
		}
	}
	return dups, out
}

// resolve is the real folder of package name as Node finds it from dir, the
// nearest node_modules/name in dir or a parent, with the planned links made:
// an entry the plan links resolves to its target. It is "" when there is none.
func (d *DevPlan) resolve(dir, name string) string {
	planned := map[string]string{}
	for _, l := range d.Npm {
		planned[realPath(l.Path)] = l.Target
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for {
		cand := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
		if to, ok := planned[realPath(cand)]; ok {
			if real, err := filepath.EvalSymlinks(to); err == nil {
				return real
			}
			return to
		}
		if real, err := filepath.EvalSymlinks(cand); err == nil {
			return real
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// realPath resolves the symlinks in p's parent folder, but not p itself, so
// a node_modules entry keeps its own name. It returns p when the parent
// doesn't resolve.
func realPath(p string) string {
	parent, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return p
	}
	return filepath.Join(parent, filepath.Base(p))
}

// DevState is what dev on records in the repo's git folder, so dev off can
// undo exactly that. The git folder is never committed, and each worktree
// has its own.
type DevState struct {
	WorkFile string          `json:"work_file,omitempty"`
	Links    []*DevLink      `json:"links"`
	Npm      []*NpmLinkState `json:"npm,omitempty"`
}

// NpmLinkState is an NpmLink plus what the entry was before dev on.
type NpmLinkState struct {
	NpmLink
	// Was is the entry's symlink target, as a package manager such as pnpm makes it.
	Was string `json:"was,omitempty"`
	// Moved is where dev on moved an entry that was a real folder.
	Moved string `json:"moved,omitempty"`
	// Shared marks an entry inside a clone that another repo's dev on
	// linked. This repo uses it, and dev off leaves it to that repo.
	Shared bool `json:"shared,omitempty"`
}

const devStateFile = "dagbump-dev.json"

func devStatePath(dir string) (string, error) {
	gitDir, err := git(dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(gitDir, devStateFile), nil
}

func excludePath(dir string) (string, error) {
	p, err := git(dir, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return p, nil
}

// ReadDevState returns the dev state of the repo at dir, or nil when it is
// not in dev mode.
func ReadDevState(dir string) (*DevState, error) {
	path, err := devStatePath(dir)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	s := &DevState{}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("%s: %w", CompactPath(path), err)
	}
	return s, nil
}

// Apply turns dev mode on: it writes the work file, adds it to info/exclude,
// points each npm entry at its clone, and saves the state. The exclude lines
// stay after dev off, because worktrees share info/exclude. A repo already in
// dev mode is turned off first, so Apply also refreshes the links. It changes
// no tracked file.
func (d *DevPlan) Apply(r *Runner) (*DevState, error) {
	dir := d.Project.Dir
	old, err := ReadDevState(dir)
	if err != nil {
		return nil, err
	}
	for _, l := range d.Links {
		if old != nil {
			for _, o := range old.Links {
				if o.Project == l.Project && o.Dir == l.Dir {
					l.Head = o.Head
				}
			}
		}
		if l.Head == "" {
			l.Head, _ = git(l.Dir, "rev-parse", "HEAD")
		}
	}
	if !r.DryRun {
		if _, err := DevOff(dir, &Runner{Out: io.Discard}); err != nil {
			return nil, err
		}
	}
	s := &DevState{WorkFile: d.WorkFile, Links: d.Links}
	if d.GoWork != nil && !r.DryRun {
		if _, err := os.Stat(filepath.Join(dir, d.WorkFile)); err == nil {
			return nil, fmt.Errorf("%s already exists and dev mode did not write it; move it away first", d.WorkFile)
		}
	}
	if d.GoWork != nil {
		r.Note("write %s with %d replace(s)", d.WorkFile, strings.Count(string(d.GoWork), "=>"))
		if !r.DryRun {
			if err := os.WriteFile(filepath.Join(dir, d.WorkFile), d.GoWork, 0o644); err != nil {
				return nil, err
			}
			if err := addExcludes(dir, "/"+d.WorkFile, "/"+d.WorkFile+".sum"); err != nil {
				return nil, err
			}
		}
	}
	for _, l := range d.Npm {
		r.Note("link %s -> %s", relOrAbs(dir, l.Path), CompactPath(l.Target))
		if r.DryRun {
			continue
		}
		ls := &NpmLinkState{NpmLink: *l}
		if err := ls.link(); err != nil {
			return nil, err
		}
		s.Npm = append(s.Npm, ls)
	}
	for _, l := range d.Shared {
		r.Note("use %s, which another repo's dev mode linked", CompactPath(l.Path))
		s.Npm = append(s.Npm, &NpmLinkState{NpmLink: *l, Shared: true})
	}
	if r.DryRun {
		return s, nil
	}
	return s, writeDevState(dir, s)
}

// link points the entry at its clone, and records what was there: the
// symlink target a package manager made, or where a real folder moved.
func (ls *NpmLinkState) link() error {
	ls.Shared = false
	fi, err := os.Lstat(ls.Path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if ls.Was, err = os.Readlink(ls.Path); err != nil {
			return err
		}
		if err := os.Remove(ls.Path); err != nil {
			return err
		}
	} else {
		ls.Moved = ls.Path + ".dagbump-dev"
		if err := os.RemoveAll(ls.Moved); err != nil {
			return err
		}
		if err := os.Rename(ls.Path, ls.Moved); err != nil {
			return err
		}
	}
	return os.Symlink(ls.Target, ls.Path)
}

// relinkNpm points each npm entry of the repo at dir back at its clone, after
// a package manager replaced it, and saves what it replaced.
func relinkNpm(dir string, r *Runner) error {
	s, err := ReadDevState(dir)
	if err != nil || s == nil {
		return err
	}
	for _, ls := range s.Npm {
		if t, err := os.Readlink(ls.Path); err == nil && t == ls.Target {
			continue
		}
		r.Note("link %s -> %s again", relOrAbs(dir, ls.Path), CompactPath(ls.Target))
		ls.Was, ls.Moved = "", ""
		if err := ls.link(); err != nil {
			return err
		}
	}
	return writeDevState(dir, s)
}

func writeDevState(dir string, s *DevState) error {
	path, err := devStatePath(dir)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// DevOff turns dev mode off in the repo at dir and returns the state it
// undid, or nil when the repo was not in dev mode. An npm entry that a
// package manager has replaced since dev on stays as the manager left it.
// It leaves a shared entry to the repo that linked it. Use DevOffSharing to
// hand an entry to another repo still using it.
func DevOff(dir string, r *Runner) (*DevState, error) {
	return DevOffSharing(dir, r, nil)
}

// DevOffSharing is DevOff that also checks others, the dev state of the
// other repos in dev mode. An entry this repo linked that another repo
// still lists stays linked, and that repo takes it over, with what the
// entry was before, so its own dev off restores it.
func DevOffSharing(dir string, r *Runner, others []*DevStateAt) (*DevState, error) {
	s, err := ReadDevState(dir)
	if err != nil || s == nil {
		return nil, err
	}
	if s.WorkFile != "" {
		r.Note("remove %s", s.WorkFile)
	}
	heir := map[*NpmLinkState]*DevStateAt{}
	for _, l := range s.Npm {
		switch {
		case l.Shared:
			r.Note("leave %s to the repo that linked it", relOrAbs(dir, l.Path))
		case l.user(others) != nil:
			heir[l] = l.user(others)
			r.Note("leave %s linked: %s uses it", relOrAbs(dir, l.Path), heir[l].Label())
		default:
			r.Note("unlink %s", relOrAbs(dir, l.Path))
		}
	}
	if r.DryRun {
		return s, nil
	}
	if s.WorkFile != "" {
		for _, f := range []string{s.WorkFile, s.WorkFile + ".sum"} {
			if err := os.Remove(filepath.Join(dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
	}
	for _, l := range s.Npm {
		if l.Shared {
			continue
		}
		if cur, err := os.Readlink(l.Path); err != nil || cur != l.Target {
			continue
		}
		if h := heir[l]; h != nil {
			if err := h.takeOver(l); err != nil {
				return nil, err
			}
			continue
		}
		if err := os.Remove(l.Path); err != nil {
			return nil, err
		}
		if l.Was != "" {
			if err := os.Symlink(l.Was, l.Path); err != nil {
				return nil, err
			}
		} else if l.Moved != "" {
			if err := os.Rename(l.Moved, l.Path); err != nil {
				return nil, err
			}
		}
	}
	path, err := devStatePath(dir)
	if err != nil {
		return nil, err
	}
	return s, os.Remove(path)
}

func addExcludes(dir string, lines ...string) error {
	path, err := excludePath(dir)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	added := false
	for _, l := range lines {
		if !have[l] {
			added = true
			text += l + "\n"
		}
	}
	if !added {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

// pushableBranch returns the branch dev push may push for the clone at dir,
// or "" and why not. It pushes a branch other than the default, such as the
// dev/<repo>-<branch> branch of a worktree dev on made. It leaves the
// default branch to the user, since a push there skips the repo's review,
// and a detached HEAD has no branch to push.
func pushableBranch(dir string) (string, string) {
	branch, _ := git(dir, "branch", "--show-current")
	switch def := defaultBranch(dir); branch {
	case "":
		return "", "its HEAD is detached, so there is no branch to push"
	case def:
		return "", "it is on " + def + ", and dev push leaves pushes to " + def + " to you"
	}
	return branch, ""
}

// DevLinkHealth reports a linked clone's HEAD, whether it has uncommitted
// changes to tracked files, and whether a remote branch contains HEAD. A
// pin needs a clean clone whose HEAD is pushed.
func DevLinkHealth(dir string) (head string, dirty, pushed bool, err error) {
	if head, err = git(dir, "rev-parse", "HEAD"); err != nil {
		return "", false, false, err
	}
	status, err := git(dir, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", false, false, err
	}
	remotes, err := git(dir, "branch", "-r", "--contains", "HEAD")
	if err != nil {
		return "", false, false, err
	}
	return head, status != "", remotes != "", nil
}

func relOrAbs(base, p string) string {
	if rel, err := filepath.Rel(base, p); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return CompactPath(p)
}

// DevPinOptions picks the links DevPin pins. By default it pins the clones
// whose HEAD moved since dev on, which are the ones changed for this work.
type DevPinOptions struct {
	// Only names the linked projects to pin, moved or not.
	Only []string
	// All pins every linked project.
	All bool
	// Wait is how long to wait for npm to serve a dev prerelease that a
	// workflow publishes, before the repo pins it.
	Wait time.Duration
}

// DevPin pins the repo's Go requires on linked modules to each picked
// clone's HEAD with go get, tidies, and commits "Pin dev deps". A HEAD at a
// tag pins to the tag, and an untagged HEAD pins to a pseudo-version, which
// plan later releases. A require already at HEAD stays as it is.
//
// It refuses when the repo has uncommitted changes, so the commit holds only
// the pins. It refuses a linked clone that has uncommitted changes or a HEAD
// no remote branch contains, since CI could not fetch the commit. It refuses
// a linked npm package with commits since its last release: npm links pin to
// releases only, so release it first. It returns the commit subject, or ""
// when nothing moved.
func (g *Graph) DevPin(p *Project, r *Runner, opts DevPinOptions) (string, error) {
	s, err := ReadDevState(p.Dir)
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", fmt.Errorf("%s is not in dev mode", p.Name)
	}
	if p.Dirty {
		return "", fmt.Errorf("%s has uncommitted changes; commit them first, so the pin commit holds only the pins", p.Name)
	}
	return g.devPin(p, s, r, opts)
}

// pinProblems lists why DevPin can't pin yet, one line per clone.
type pinProblems struct {
	project string
	lines   []string
}

func (e *pinProblems) Error() string {
	return fmt.Sprintf("can't pin %s:\n  %s", e.project, strings.Join(e.lines, "\n  "))
}

func (g *Graph) devPin(p *Project, s *DevState, r *Runner, opts DevPinOptions) (string, error) {
	picked, err := s.Picked(opts)
	if err != nil {
		return "", fmt.Errorf("%s: %w", p.Name, err)
	}
	var links []*DevLink
	byModule := map[string]*DevLink{}
	for _, l := range s.Links {
		if !picked[l.Project] {
			continue
		}
		links = append(links, l)
		for mod := range l.Modules {
			byModule[mod] = l
		}
	}
	var problems []string
	heads := map[string]string{}
	toPush := map[*DevLink]string{} // clone -> the branch dev push pushes
	for _, l := range links {
		head, dirty, pushed, err := DevLinkHealth(l.Dir)
		switch {
		case err != nil:
			problems = append(problems, err.Error())
		case dirty:
			problems = append(problems, fmt.Sprintf("%s (%s) has uncommitted changes", l.Project, CompactPath(l.Dir)))
		case !pushed:
			branch, why := pushableBranch(l.Dir)
			if branch == "" {
				problems = append(problems, fmt.Sprintf("%s (%s): push HEAD %s first; %s", l.Project, CompactPath(l.Dir), head[:12], why))
				continue
			}
			toPush[l] = branch
			heads[l.Project] = head
		default:
			heads[l.Project] = head
		}
	}
	devUnits := map[string]*Unit{}
	for _, n := range s.Npm {
		l, u, msg := g.npmDevUnit(p, n, links)
		if msg != "" {
			problems = append(problems, msg)
		} else if u != nil {
			devUnits[l.Project] = u
		}
	}
	if len(problems) > 0 {
		return "", &pinProblems{p.Name, problems}
	}
	for _, l := range links {
		if branch := toPush[l]; branch != "" {
			if err := r.Step(l.Dir, "git push -u origin "+branch); err != nil {
				return "", err
			}
		}
	}
	r.Env = g.goEnv()
	vers := map[string]string{}    // Go module -> the dev prerelease to pin
	npmPins := map[string]string{} // npm package -> the dev prerelease to pin

	// A picked clone that requires another picked clone gets pinned, and
	// pushed, before its users, so they pin to a HEAD whose go.mod builds
	// in CI.
	for _, l := range g.pinOrder(links) {
		q := g.projectAt(l)
		if q == nil {
			continue
		}
		subject, err := g.pinRepo(q, l.Project, byModule, heads, vers, nil, r, opts.Wait)
		if err != nil {
			return "", err
		}
		if subject != "" {
			if err := r.Step(l.Dir, "git push"); err != nil {
				return "", err
			}
			if r.DryRun {
				heads[l.Project] = "<" + l.Project + " HEAD after its pin>"
			} else if heads[l.Project], err = git(l.Dir, "rev-parse", "HEAD"); err != nil {
				return "", err
			}
		}
		if du := devUnits[l.Project]; du != nil {
			u := du
			for _, x := range q.Units {
				if x.Name == du.Name {
					u = x
				}
			}
			v, err := g.devRelease(u, r)
			if err != nil {
				return "", err
			}
			for _, m := range u.Modules {
				vers[m.Path] = v
			}
			for _, n := range u.PublicNpm() {
				npmPins[n.Name] = strings.TrimPrefix(v, "v")
			}
		}
	}
	subject, err := g.pinRepo(p, p.Name, byModule, heads, vers, npmPins, r, opts.Wait)
	if err != nil {
		return "", err
	}
	if subject == "" {
		r.Note("%s: nothing to pin; no picked clone has moved past the require", p.Name)
	}
	return subject, nil
}

// pinRepo pins q's requires on the modules of picked clones other than q
// itself to their heads, or to the dev prerelease in vers, tidies and
// commits. It moves each npm dependency in npmPins to that exact version,
// once npm serves it, and links the npm entries to the clones again, since
// the package manager replaced them. It returns "" when nothing moved.
func (g *Graph) pinRepo(q *Project, self string, byModule map[string]*DevLink, heads, vers, npmPins map[string]string, r *Runner, wait time.Duration) (string, error) {
	type pin struct{ dir, mod, head, project string }
	var pins []pin
	for _, m := range q.Modules {
		for _, req := range sortedKeys(m.Requires) {
			l := byModule[req]
			if l == nil || l.Project == self {
				continue
			}
			if v := vers[req]; v != "" {
				if m.Requires[req] != v {
					pins = append(pins, pin{m.Dir, req, v, l.Project})
				}
				continue
			}
			if pinnedAt(l, req, m.Requires[req], g) != heads[l.Project] {
				pins = append(pins, pin{m.Dir, req, heads[l.Project], l.Project})
			}
		}
	}
	npmSteps, npmEdges, err := npmDevPins(q, npmPins, r)
	if err != nil {
		return "", err
	}
	if len(pins) == 0 && len(npmSteps) == 0 {
		return "", nil
	}
	r.Base = q.Dir
	r.Note("pin %s (%s)", self, CompactPath(q.Dir))
	touched := map[string]bool{}
	pinned := map[string]string{}
	for _, pn := range pins {
		if err := r.Step(filepath.Join(q.Dir, pn.dir), fmt.Sprintf("go get %s@%s", pn.mod, pn.head)); err != nil {
			return "", err
		}
		touched[pn.dir] = true
		short := pn.head
		if len(short) > 12 {
			short = short[:12]
		}
		pinned[pn.project] = short
	}
	if err := tidy(q, r, touched); err != nil {
		return "", err
	}
	if len(npmSteps) > 0 {
		if err := g.waitAvailable(npmEdges, r, wait); err != nil {
			return "", err
		}
		for _, st := range npmSteps {
			if err := r.Step(filepath.Join(q.Dir, st[0]), st[1]); err != nil {
				return "", err
			}
		}
		for _, e := range npmEdges {
			pinned[e.Module] = strings.TrimPrefix(e.Latest, "v")
		}
	}
	subject := "Pin dev deps"
	var body []string
	for _, name := range sortedKeys(pinned) {
		body = append(body, name+" "+pinned[name])
	}
	cmd := fmt.Sprintf("git add -u && git commit -q -m %s -m %s", shellQuote(subject), shellQuote(strings.Join(body, "\n")))
	if err := r.Step(q.Dir, cmd); err != nil {
		return "", err
	}
	if len(npmSteps) > 0 && !r.DryRun {
		if err := relinkNpm(q.Dir, r); err != nil {
			return "", err
		}
	}
	return subject, nil
}

// npmDevPins lists the commands that move q's dependencies in npmPins to
// those exact versions, in the package's folder, and the edges to wait on.
func npmDevPins(q *Project, npmPins map[string]string, r *Runner) ([][2]string, []*Edge, error) {
	var steps [][2]string
	var edges []*Edge
	for _, u := range q.Units {
		for _, n := range u.Npm {
			for _, name := range sortedKeys(npmPins) {
				v := npmPins[name]
				d, ok := n.Deps[name]
				if !ok || strings.TrimSpace(d.Spec) == v {
					continue
				}
				if n.PolicyErr != "" {
					return nil, nil, errors.New(n.PolicyErr)
				}
				if n.Manager == "pnpm" && n.LockDir != "" {
					if r.DryRun {
						r.Note("allow %s@%s in pnpm-workspace.yaml minimumReleaseAgeExclude, if the file keeps that list", name, v)
					} else if f, err := allowFreshVersion(n.LockDir, name, v); err != nil {
						return nil, nil, err
					} else if f != "" {
						r.Note("added %s@%s to %s minimumReleaseAgeExclude", name, v, CompactPath(f))
					}
				}
				wsRoot := isPnpmWorkspaceRoot(filepath.Join(q.Dir, n.Dir))
				cmd := npmAddCmd(n.Manager, name, strings.TrimSpace(d.Spec), d.Section, v, wsRoot)
				steps = append(steps, [2]string{n.Dir, strings.Replace(cmd, name+"@^"+v, name+"@"+v, 1)})
				edges = append(edges, &Edge{Kind: "npm", Module: name, Latest: "v" + v})
			}
		}
	}
	return steps, edges, nil
}

// devRelease cuts the next -dev prerelease of u: the patch after its
// version, and one past the highest dev number on origin for that patch.
func (g *Graph) devRelease(u *Unit, r *Runner) (string, error) {
	p := u.Project
	if u.Version == "" {
		return "", fmt.Errorf("%s has never been released, so it has no version to cut a dev prerelease from; release it first (dagbump dev off --release)", u.Name)
	}
	if !r.DryRun {
		if err := fetchTags(p.Dir); err != nil {
			return "", err
		}
	}
	next, err := NextVersion(u.Version, "patch")
	if err != nil {
		return "", err
	}
	stem := TagName(u.PrimaryPrefix(), next) + "-dev."
	out, _ := git(p.Dir, "tag", "-l", stem+"*")
	top := 0
	for _, t := range strings.Fields(out) {
		if n, err := strconv.Atoi(strings.TrimPrefix(t, stem)); err == nil && n > top {
			top = n
		}
	}
	v := fmt.Sprintf("%s-dev.%d", next, top+1)
	r.Note("dev release %s %s", u.Name, v)
	if _, err := g.Release(u, r, ReleaseOptions{Version: v, Dev: true, Force: true}); err != nil {
		return "", err
	}
	return v, nil
}

// pinOrder sorts links so each comes after the links it depends on.
func (g *Graph) pinOrder(links []*DevLink) []*DevLink {
	byName := map[string]*DevLink{}
	set := map[*Unit]bool{}
	for _, l := range links {
		byName[l.Project] = l
		if q := g.Project(l.Project); q != nil {
			for _, u := range q.Units {
				set[u] = true
			}
		}
	}
	waves, err := g.Waves(set)
	if err != nil {
		return links
	}
	var out []*DevLink
	seen := map[string]bool{}
	for _, wave := range waves {
		for _, u := range wave {
			if name := u.Project.Name; !seen[name] && byName[name] != nil {
				seen[name] = true
				out = append(out, byName[name])
			}
		}
	}
	for _, l := range links {
		if !seen[l.Project] {
			out = append(out, l)
		}
	}
	return out
}

// projectAt is the linked project as loaded from the link's clone, which
// differs from the manifest's clone when dev on had --to.
func (g *Graph) projectAt(l *DevLink) *Project {
	q := g.Project(l.Project)
	if q == nil || q.Dir == l.Dir {
		return q
	}
	spec := *q.Spec
	spec.Path = l.Dir
	var ignorePaths []string
	tools := ToolsConfig{}
	var hosts map[string]HostConfig
	if g.Manifest != nil {
		ignorePaths, tools, hosts = g.Manifest.IgnorePaths, g.Manifest.Tools, g.Manifest.Hosts
	}
	return LoadProject(&spec, nil, ignorePaths, tools, hosts)
}

// Picked says, for each linked project, whether opts picks it: the named
// ones with Only, all with All, and otherwise those whose HEAD moved since
// dev on.
func (s *DevState) Picked(opts DevPinOptions) (map[string]bool, error) {
	only := map[string]bool{}
	for _, n := range opts.Only {
		only[n] = true
	}
	picked := map[string]bool{}
	for _, l := range s.Links {
		switch {
		case len(opts.Only) > 0:
			picked[l.Project] = only[l.Project]
			delete(only, l.Project)
		case opts.All:
			picked[l.Project] = true
		default:
			head, _ := git(l.Dir, "rev-parse", "HEAD")
			picked[l.Project] = head != l.Head
		}
	}
	if len(only) > 0 {
		return nil, fmt.Errorf("--only %s: not linked", strings.Join(sortedKeys(only), ","))
	}
	return picked, nil
}

// DevReleaseSeeds is what dev off --release plans from: the repo's units,
// plus the units of each picked clone that have unreleased commits.
func (g *Graph) DevReleaseSeeds(p *Project, opts DevPinOptions) ([]*Unit, error) {
	s, err := ReadDevState(p.Dir)
	if err != nil {
		return nil, err
	}
	seeds := append([]*Unit{}, p.Units...)
	if s == nil {
		return seeds, nil
	}
	picked, err := s.Picked(opts)
	if err != nil {
		return nil, err
	}
	for _, l := range s.Links {
		q := g.Project(l.Project)
		if !picked[l.Project] || q == nil {
			continue
		}
		for _, u := range q.Units {
			if len(u.Unreleased) > 0 {
				seeds = append(seeds, u)
			}
		}
	}
	return seeds, nil
}

// pinnedAt is the commit a require resolves to in the linked clone: the
// commit of its tag, or the revision of a pseudo-version. It is "" when
// neither resolves.
func pinnedAt(l *DevLink, mod, version string, g *Graph) string {
	if module.IsPseudoVersion(version) {
		rev, err := module.PseudoVersionRev(version)
		if err != nil {
			return ""
		}
		full, err := git(l.Dir, "rev-parse", "--verify", "-q", rev+"^{commit}")
		if err != nil {
			return ""
		}
		return full
	}
	prefix := ""
	if q := g.Project(l.Project); q != nil {
		for _, m := range q.Modules {
			if m.Path == mod {
				prefix = m.TagPrefix
			}
		}
	}
	return tagPins(l.Dir, TagName(prefix, version))
}

// tagPins is the commit of tag. A -dev prerelease tag sits on release
// commits off the branch, so it pins the commit the branch shares with
// it: HEAD, until the clone moves on.
func tagPins(dir, tag string) string {
	full, err := git(dir, "rev-parse", "--verify", "-q", tag+"^{commit}")
	if err != nil || !IsDevVersion(path.Base(tag)) {
		return full
	}
	base, err := git(dir, "merge-base", full, "HEAD")
	if err != nil {
		return ""
	}
	return base
}

// npmDevUnit finds the linked clone and unit of the npm package n. It
// returns the unit when p's spec doesn't cover the clone's HEAD, so dev
// push must cut a dev prerelease. A stable spec covers HEAD while the
// package's folder has no commits since the release. A dev spec covers HEAD
// while its tag sits on top of HEAD. The message is set when no dev
// prerelease can help.
func (g *Graph) npmDevUnit(p *Project, n *NpmLinkState, links []*DevLink) (*DevLink, *Unit, string) {
	for _, l := range links {
		if l.Npm[n.Package] == "" {
			continue
		}
		q := g.projectAt(l)
		if q == nil {
			return nil, nil, ""
		}
		for _, u := range q.Units {
			for _, pkg := range u.Npm {
				if pkg.Name != n.Package {
					continue
				}
				base := q.baseTag(u)
				if base == "" {
					return nil, nil, fmt.Sprintf("npm package %s has never been released; release %s first (dagbump dev off --release)", n.Package, u.Name)
				}
				head, _ := git(l.Dir, "rev-parse", "HEAD")
				if spec := npmSpecIn(p, n.Package); IsDevVersion(spec) {
					if tagPins(l.Dir, TagName(u.PrimaryPrefix(), "v"+spec)) == head {
						return nil, nil, ""
					}
				} else {
					dir := "."
					if pkg.Dir != "" {
						dir = pkg.Dir
					}
					if out, err := git(l.Dir, "rev-list", "--count", base+"..HEAD", "--", dir); err != nil || out == "0" {
						return nil, nil, ""
					}
				}
				if u.NpmPublish() == "none" {
					return nil, nil, fmt.Sprintf("npm package %s has commits since %s, and %s publishes no npm package to cut a dev prerelease with", n.Package, base, u.Name)
				}
				return l, u, ""
			}
		}
	}
	return nil, nil, ""
}

// npmSpecIn is the first spec p's packages give for the npm package name.
func npmSpecIn(p *Project, name string) string {
	for _, u := range p.Units {
		for _, n := range u.Npm {
			if d, ok := n.Deps[name]; ok {
				return strings.TrimSpace(d.Spec)
			}
		}
	}
	return ""
}

// DevCheck reports whether a push of the repo at p leaves CI building what
// dev mode built. It returns nil when the repo is not in dev mode, or when
// dev push would pin nothing and every linked clone is clean. Otherwise its
// error is the pre-push guard's whole message, written for a reader who may
// not know dev mode: why the push stopped, each moved clone and how far its
// HEAD is from its last tag, what to fix first, and the command for each way
// on (dev push, dev off --release, dev off). Uncommitted changes in p itself
// don't count, since a push sends only commits. It changes nothing.
func (g *Graph) DevCheck(p *Project) error {
	s, err := ReadDevState(p.Dir)
	if err != nil || s == nil {
		return err
	}
	picked, err := s.Picked(DevPinOptions{})
	if err != nil {
		return err
	}
	var fix []string
	for _, l := range s.Links {
		if picked[l.Project] {
			continue
		}
		if _, dirty, _, err := DevLinkHealth(l.Dir); err != nil {
			fix = append(fix, err.Error())
		} else if dirty {
			fix = append(fix, fmt.Sprintf("%s (%s) has uncommitted changes. Commit or stash them there.", l.Project, CompactPath(l.Dir)))
		}
	}
	var steps strings.Builder
	subject, err := g.devPin(p, s, &Runner{DryRun: true, Out: &steps}, DevPinOptions{})
	var pp *pinProblems
	switch {
	case errors.As(err, &pp):
		fix = append(fix, pp.lines...)
	case err != nil:
		return err
	}
	if len(fix) == 0 && subject == "" {
		return nil
	}

	var moved []string
	for _, l := range s.Links {
		if picked[l.Project] {
			moved = append(moved, fmt.Sprintf("%s (%s): %s", l.Project, CompactPath(l.Dir), describeHead(l.Dir)))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s is in dev mode, so this push stopped. In dev mode %s builds against your local\n", p.Name, p.Name)
	b.WriteString("clones through untracked links, but CI builds the versions go.mod and package.json name.\n")
	b.WriteString("A push now would have CI test different code from what you built.\n")
	if len(moved) > 0 {
		b.WriteString("\nLinked clones that moved since dagbump dev on:\n  " + strings.Join(moved, "\n  ") + "\n")
	}
	if len(fix) > 0 {
		b.WriteString("\nFix these first, for dev push and for a release:\n  " + strings.Join(fix, "\n  ") + "\n")
	}
	fmt.Fprintf(&b, "\nThen run one of these in %s, whichever matches what you are doing:\n", CompactPath(p.Dir))
	fmt.Fprintf(&b, "\n  %s needs those commits, and you are pushing work in progress:\n    dagbump dev push\n", p.Name)
	b.WriteString("    It pins each moved clone (an untagged HEAD as a pseudo-version), commits \"Pin dev deps\",\n    and pushes. The links stay.")
	if subject != "" {
		run := clipLines(strings.TrimRight(steps.String(), "\n"), 8, "dagbump dev push --dry-run shows them all")
		b.WriteString(" It would run:\n      " + strings.ReplaceAll(run, "\n", "\n      "))
	}
	b.WriteString("\n\n  You are cutting a release:\n    dagbump dev off --release\n")
	fmt.Fprintf(&b, "    It removes the links and writes dagbump.plan, seeded with %s and the moved clones that\n", p.Name)
	b.WriteString("    have unreleased commits, so they release first. A release can't ship a pseudo-version.\n")
	b.WriteString("    Fill in bump and notes, then run dagbump apply.\n")
	fmt.Fprintf(&b, "\n  %s doesn't need those commits:\n    dagbump dev off, then git push\n", p.Name)
	b.WriteString("    It removes only the untracked links. go.mod and package.json keep the released versions\n    they name, and CI builds those.\n")
	b.WriteString("\ngit push --no-verify skips this guard, and CI then tests different code from what you built.")
	return errors.New(b.String())
}

// describeHead says where the clone at dir is: "<sha>, at <tag>", or
// "<sha>, untagged, N commits past <tag>", or "<sha>, untagged, no tags".
// Only vX.Y.Z tags count, since a sub-module's tag doesn't release the repo.
// When origin's copy of the branch is ahead, as git last fetched it, it adds
// how far, and "pull it" when origin has a newer release than HEAD: the
// clone is then only stale, and may need no release of its own.
func describeHead(dir string) string {
	head, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return err.Error()
	}
	out := head
	if len(out) > 12 {
		out = out[:12]
	}
	tag, n := tagDistance(dir, "HEAD")
	if tag == "" {
		out += ", untagged, no tags"
	} else if n == "0" {
		out += ", at " + tag
	} else {
		out += ", untagged, " + commits(n) + " past " + tag
	}
	branch, err := git(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || branch == "HEAD" {
		return out
	}
	up := "origin/" + branch
	ahead, err := git(dir, "rev-list", "--count", "HEAD.."+up)
	if err != nil || ahead == "0" {
		return out
	}
	out += "; " + up + " is " + commits(ahead) + " ahead"
	if upTag, _ := tagDistance(dir, up); upTag != "" && upTag != tag {
		out += " and has " + upTag + ": pull it"
	}
	return out
}

// tagDistance is the newest vX.Y.Z tag reachable from rev, and how many
// commits rev is past it, or "" when there is none.
func tagDistance(dir, rev string) (tag, n string) {
	tag, err := git(dir, "describe", "--tags", "--abbrev=0", "--match", "v[0-9]*", rev)
	if err != nil {
		return "", ""
	}
	n, _ = git(dir, "rev-list", "--count", tag+".."+rev)
	return tag, n
}

func commits(n string) string {
	if n == "1" {
		return "1 commit"
	}
	return n + " commits"
}

// DevPush runs DevPin and pushes the repo's branch. The dev links stay.
func (g *Graph) DevPush(p *Project, r *Runner, opts DevPinOptions) (string, error) {
	subject, err := g.DevPin(p, r, opts)
	if err != nil {
		return "", err
	}
	if subject == "" {
		if _, _, pushed, err := DevLinkHealth(p.Dir); err == nil && pushed {
			r.Note("%s: nothing to push; HEAD is already on origin", p.Name)
			return "", nil
		}
	}
	push := "git push"
	if _, err := git(p.Dir, "rev-parse", "--abbrev-ref", "@{upstream}"); err != nil {
		push = "git push -u origin HEAD"
	}
	return subject, r.Step(p.Dir, push)
}

// WatchCmd is a linked npm package's watch script, which rebuilds the output
// the repo loads through the link.
type WatchCmd struct {
	Package string
	Dir     string
	Command string
}

// watchScripts are the scripts DevWatch looks for, in order.
var watchScripts = []string{"watch", "dev", "build:watch"}

// DevWatch lists the watch command of each npm package linked from the repo
// at p, and names the packages that have no watch script.
func (g *Graph) DevWatch(p *Project) ([]WatchCmd, []string, error) {
	s, err := ReadDevState(p.Dir)
	if err != nil {
		return nil, nil, err
	}
	if s == nil {
		return nil, nil, fmt.Errorf("%s is not in dev mode", p.Name)
	}
	manager := map[string]string{}
	for _, l := range s.Links {
		if q := g.Project(l.Project); q != nil {
			for _, n := range q.Npm {
				manager[n.Name] = n.Manager
			}
		}
	}
	var cmds []WatchCmd
	var none []string
	seen := map[string]bool{}
	for _, n := range s.Npm {
		if seen[n.Target] {
			continue
		}
		seen[n.Target] = true
		data, err := os.ReadFile(filepath.Join(n.Target, "package.json"))
		if err != nil {
			return nil, nil, err
		}
		var pj struct {
			Scripts map[string]string `json:"scripts"`
		}
		if err := json.Unmarshal(data, &pj); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", CompactPath(n.Target), err)
		}
		script := ""
		for _, name := range watchScripts {
			if pj.Scripts[name] != "" {
				script = name
				break
			}
		}
		if script == "" {
			none = append(none, n.Package)
			continue
		}
		mgr := manager[n.Package]
		if mgr == "" {
			mgr = "npm"
		}
		cmds = append(cmds, WatchCmd{Package: n.Package, Dir: n.Target, Command: mgr + " run " + script})
	}
	return cmds, none, nil
}

// clipLines keeps the first n lines of s, and ends a longer s with a line
// saying how many were cut and where to see them.
func clipLines(s string, n int, where string) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n... %d more lines; %s", len(lines)-n, where)
}

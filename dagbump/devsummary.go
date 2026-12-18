package dagbump

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Summary is what dev on prints after it made the links: the Go work file,
// the npm links grouped by the folder holding each node_modules, and the
// hook note from InstallDevGuard. Folders in the repo show relative to it,
// and folders in a clone show as project/path. An entry another repo's dev
// mode linked shows that repo from Owners. Problems follows it.
func (d *DevPlan) Summary(hook string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "dev on %s: %d project(s) linked\n\n", d.Project.Name, len(d.Links))
	if d.GoWork != nil {
		fmt.Fprintf(&b, "  go     %s, %d replaces\n", d.WorkFile, strings.Count(string(d.GoWork), "=>"))
	}
	// The repo's own entries come first, then those inside the clones.
	var rows, inClones [][3]string
	shared := map[*NpmLink]bool{}
	for _, l := range d.Shared {
		shared[l] = true
	}
	for _, l := range append(append([]*NpmLink{}, d.Npm...), d.Shared...) {
		folder := filepath.Dir(filepath.Dir(entryRoot(l)))
		to := d.label(l.Target)
		if shared[l] {
			owner := d.Owners[l.Path]
			if owner == "" {
				owner = "already linked"
			}
			to += " (" + owner + ")"
		}
		row := [3]string{d.label(folder + "/"), l.Package, to}
		if _, ok := under(d.Project.Dir, folder); ok {
			rows = append(rows, row)
		} else {
			inClones = append(inClones, row)
		}
	}
	rows = append(rows, inClones...)
	w0, w1 := 0, 0
	for _, r := range rows {
		w0, w1 = max(w0, len(r[0])), max(w1, len(r[1]))
	}
	kind := "npm"
	for i, r := range rows {
		folder := r[0]
		if i > 0 && rows[i-1][0] == folder {
			folder = ""
		}
		fmt.Fprintf(&b, "  %-6s %-*s  %-*s → %s\n", kind, w0, folder, w1, r[1], r[2])
		kind = ""
	}
	if hook == "" {
		hook = "pre-push already runs the dev guard"
	}
	fmt.Fprintf(&b, "  hook   %s\n", hook)
	return b.String()
}

// Problems lists the peers that load twice, each pair once with its two
// versions, then the other warnings. It is "" when there are none.
func (d *DevPlan) Problems() string {
	var b strings.Builder
	if len(d.Dups) > 0 {
		b.WriteString("  ! two copies load; have the bundler dedupe them (Vite: resolve.dedupe)\n")
		var rows [][3]string
		for _, dup := range d.Dups {
			rows = append(rows, [3]string{dup.Peer, d.Project.Name + " " + npmVersion(dup.Mine), d.label(d.targetOf(dup.Package)) + " " + npmVersion(dup.Theirs)})
		}
		w0, w1 := 0, 0
		for _, r := range rows {
			w0, w1 = max(w0, len(r[0])), max(w1, len(r[1]))
		}
		for _, r := range rows {
			fmt.Fprintf(&b, "      %-*s  %-*s  %s\n", w0, r[0], w1, r[1], r[2])
		}
	}
	for _, w := range d.Warnings {
		fmt.Fprintf(&b, "  ! %s\n", w)
	}
	return b.String()
}

// entryRoot is the node_modules entry path with a scope folder folded in,
// so its grandparent is the folder holding node_modules.
func entryRoot(l *NpmLink) string {
	if strings.HasPrefix(l.Package, "@") {
		return filepath.Dir(l.Path)
	}
	return l.Path
}

// label shows dir relative to the repo, as project/path in a linked clone,
// or as a compact absolute path.
func (d *DevPlan) label(dir string) string {
	trail := strings.HasSuffix(dir, "/")
	dir = filepath.Clean(dir)
	suffix := ""
	if trail {
		suffix = "/"
	}
	if rel, ok := under(d.Project.Dir, dir); ok {
		if rel == "." {
			return "./"
		}
		return rel + suffix
	}
	for _, l := range d.Links {
		if rel, ok := under(l.Dir, dir); ok {
			if rel == "." {
				return l.Project + suffix
			}
			return l.Project + "/" + rel + suffix
		}
	}
	return CompactPath(dir) + suffix
}

func under(root, dir string) (string, bool) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// targetOf is the clone folder dev on links the npm package name to.
func (d *DevPlan) targetOf(name string) string {
	for _, l := range d.Links {
		if dir, ok := l.Npm[name]; ok {
			return dir
		}
	}
	return name
}

// npmVersion is the version in the package.json in dir, or "?".
func npmVersion(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "?"
	}
	var pj struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &pj) != nil || pj.Version == "" {
		return "?"
	}
	return pj.Version
}

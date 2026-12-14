package ciaffected

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// LoadGraph runs go list in each module folder under root and maps the repo's packages. An import
// counts when the importing package's own files or its tests name it, and when the imported package
// lives in one of the modules, so a change in the root module reaches a second module that imports it.
func LoadGraph(root string, modules []string) (*Graph, error) {
	g := &Graph{Module: map[string]string{}, Importers: map[string][]string{}}
	// go list reports a folder through $PWD, so with or without symlinks resolved, as /var or
	// /private/var on macOS. Both sides are resolved before they're compared.
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	byImport := map[string]string{}  // import path -> ./dir
	imports := map[string][]string{} // ./dir -> import paths
	for _, m := range modules {
		dir := filepath.Join(root, m)
		cmd := exec.Command("go", "list", "-e", "-f",
			"{{.ImportPath}}\t{{.Dir}}\t{{join .Imports \" \"}} {{join .TestImports \" \"}} {{join .XTestImports \" \"}}", "./...")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list in %s: %v: %s", m, err, strings.TrimSpace(stderr.String()))
		}
		sc := bufio.NewScanner(bytes.NewReader(out))
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			parts := strings.SplitN(sc.Text(), "\t", 3)
			if len(parts) != 3 {
				continue
			}
			pdir := parts[1]
			if r, err := filepath.EvalSymlinks(pdir); err == nil {
				pdir = r
			}
			rel, err := filepath.Rel(root, pdir)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			p := "./" + filepath.ToSlash(rel)
			if rel == "." {
				p = "."
			}
			g.Module[p] = m
			byImport[parts[0]] = p
			imports[p] = strings.Fields(parts[2])
		}
	}
	seen := map[[2]string]bool{}
	for p, ims := range imports {
		for _, im := range ims {
			dep, ok := byImport[im]
			if !ok || dep == p || seen[[2]string{dep, p}] {
				continue
			}
			seen[[2]string{dep, p}] = true
			g.Importers[dep] = append(g.Importers[dep], p)
		}
	}
	for _, v := range g.Importers {
		sort.Strings(v)
	}
	return g, nil
}

package ciaffected

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A root module with base <- mid <- top, a package that imports base only in a test, and a second
// module that imports mid through a replace.
func TestLoadGraph(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":                 "module example.com/root\n\ngo 1.22\n",
		"base/base.go":           "package base\n\nconst X = 1\n",
		"mid/mid.go":             "package mid\n\nimport \"example.com/root/base\"\n\nconst Y = base.X\n",
		"top/top.go":             "package top\n\nimport \"example.com/root/mid\"\n\nconst Z = mid.Y\n",
		"testonly/t.go":          "package testonly\n",
		"testonly/t_test.go":     "package testonly_test\n\nimport (\n\t\"testing\"\n\t\"example.com/root/base\"\n)\n\nfunc TestX(t *testing.T) { _ = base.X }\n",
		"other/go.mod":           "module example.com/other\n\ngo 1.22\n\nrequire example.com/root v0.0.0\n\nreplace example.com/root => ../\n",
		"other/svc/svc.go":       "package svc\n\nimport \"example.com/root/mid\"\n\nconst W = mid.Y\n",
		"other/svc/testdata/a.x": "x",
	})
	g, err := LoadGraph(root, []string{".", "other"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Module["./other/svc"] != "other" || g.Module["./base"] != "." {
		t.Errorf("modules: %v", g.Module)
	}
	for dep, want := range map[string]string{
		"./base": "./mid ./testonly",
		"./mid":  "./other/svc ./top",
	} {
		if got := strings.Join(g.Importers[dep], " "); got != want {
			t.Errorf("importers of %s = %q, want %q", dep, got, want)
		}
	}

	c := &Config{GoModules: []string{".", "other"}, Groups: []Group{{Name: "go", Go: []string{"./..."}}}}
	s := Select(c, g, []string{"base/base.go"})
	if got := strings.Join(s.Pkgs, " "); got != "./base ./mid ./other/svc ./testonly ./top" {
		t.Errorf("a change to base affects %q", got)
	}
	if got := strings.Join(s.ModulePkgs("other"), " "); got != "./svc" {
		t.Errorf("other module's packages: %q", got)
	}
}

func TestLoadGraphFailsOnABrokenModule(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"go.mod": "this is not a go.mod\n"})
	if _, err := LoadGraph(root, []string{"."}); err == nil {
		t.Error("LoadGraph on a broken go.mod returned no error")
	}
}

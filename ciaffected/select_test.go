package ciaffected

import (
	"strings"
	"testing"
)

const testConfig = `
go_modules: [".", "datasheet"]
everything: [go.mod, Makefile, "scripts/**"]
ignore: [README.md, "RELEASES/**"]
groups:
  scan:
    always: true
  go:
    go: ["./..."]
  web-docs:
    paths: ["web/**", "docsite/**"]
    go: ["./internal/wasm/..."]
  stores:
    go: ["./cmd/agni"]
  datasheet:
    go: ["./datasheet/..."]
`

// testGraph: cmd/agni imports core/param and internal/wasm; internal/wasm imports core/param;
// datasheet/svc is in the datasheet module and imports core/param.
func testGraph() *Graph {
	return &Graph{
		Module: map[string]string{
			".": ".", "./core/param": ".", "./internal/wasm": ".", "./cmd/agni": ".", "./tools/x": ".",
			"./datasheet/svc": "datasheet",
		},
		Importers: map[string][]string{
			"./core/param":    {"./internal/wasm", "./cmd/agni", "./datasheet/svc"},
			"./internal/wasm": {"./cmd/agni"},
		},
	}
}

func selected(s *Selection) string {
	var out []string
	for _, r := range s.Groups {
		if r.Selected {
			out = append(out, r.Name)
		}
	}
	return strings.Join(out, " ")
}

func mustConfig(t *testing.T) *Config {
	t.Helper()
	c, err := ParseConfig([]byte(testConfig))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestParseConfigKeepsGroupOrder(t *testing.T) {
	c := mustConfig(t)
	var names []string
	for _, g := range c.Groups {
		names = append(names, g.Name)
	}
	if got := strings.Join(names, " "); got != "scan go web-docs stores datasheet" {
		t.Errorf("groups %q", got)
	}
	if _, err := ParseConfig([]byte("groups: []\n")); err == nil {
		t.Error("a config with no groups parsed")
	}
}

func TestGlobs(t *testing.T) {
	for _, tc := range []struct {
		glob, path string
		want       bool
	}{
		{"web/**", "web/browser/a.spec.ts", true},
		{"web/**", "web", false},
		{"web/**", "webby/a.ts", false},
		{"**/*.md", "README.md", true},
		{"**/*.md", "docs/a/b.md", true},
		{"*.md", "docs/a.md", false},
		{"RELEASES/**", "RELEASES/v1.md", true},
		{"go.?od", "go.mod", true},
		{"a.b", "axb", false},
	} {
		if got := matchGlob(tc.glob, tc.path); got != tc.want {
			t.Errorf("matchGlob(%q, %q) = %v", tc.glob, tc.path, got)
		}
	}
}

func TestSelect(t *testing.T) {
	c, g := mustConfig(t), testGraph()
	for _, tc := range []struct {
		name  string
		files []string
		want  string // selected groups
		pkgs  string
		all   bool
	}{
		{"nothing changed", nil, "scan", "", false},
		{"only ignored files", []string{"README.md", "RELEASES/v1.md"}, "scan", "", false},
		{"a web file", []string{"web/browser/a.spec.ts"}, "scan web-docs", "", false},
		{"a leaf package", []string{"cmd/agni/main.go"}, "scan go stores", "./cmd/agni", false},
		{"a shared package reaches its importers, across modules", []string{"core/param/spec.go"},
			"scan go web-docs stores datasheet", "./cmd/agni ./core/param ./datasheet/svc ./internal/wasm", false},
		{"testdata belongs to its package", []string{"internal/wasm/testdata/x.json"}, "scan go web-docs stores", "./cmd/agni ./internal/wasm", false},
		{"a file under a package's folder but outside testdata", []string{"internal/wasm/static/app.js"}, "scan go web-docs stores datasheet", "", true},
		{"a root-level file belongs to a root package", []string{"deps_test.go"}, "scan go", ".", false},
		{"everything", []string{"cmd/agni/main.go", "scripts/ci.sh"}, "scan go web-docs stores datasheet", "", true},
		{"an unclaimed file", []string{"newdir/thing.txt"}, "scan go web-docs stores datasheet", "", true},
	} {
		s := Select(c, g, tc.files)
		if got := selected(s); got != tc.want {
			t.Errorf("%s: groups %q, want %q", tc.name, got, tc.want)
		}
		if got := strings.Join(s.Pkgs, " "); got != tc.pkgs {
			t.Errorf("%s: packages %q, want %q", tc.name, got, tc.pkgs)
		}
		if s.All != tc.all {
			t.Errorf("%s: All = %v (%s)", tc.name, s.All, s.Why)
		}
	}
}

func TestSelectSaysWhy(t *testing.T) {
	s := Select(mustConfig(t), testGraph(), []string{"core/param/spec.go"})
	for _, r := range s.Groups {
		if r.Name == "stores" && !strings.Contains(r.Why, "./cmd/agni matches ./cmd/agni; ./cmd/agni imports ./core/param") {
			t.Errorf("stores why: %q", r.Why)
		}
	}
	if s := Select(mustConfig(t), testGraph(), []string{"Makefile"}); !strings.Contains(s.Why, "Makefile matches everything's Makefile") {
		t.Errorf("everything why: %q", s.Why)
	}
	if s := Select(mustConfig(t), testGraph(), []string{"newdir/x"}); s.Why != "no group or Go package claims newdir/x" {
		t.Errorf("unclaimed why: %q", s.Why)
	}
}

func TestModulePkgs(t *testing.T) {
	s := Select(mustConfig(t), testGraph(), []string{"core/param/spec.go"})
	if got := strings.Join(s.ModulePkgs("."), " "); got != "./cmd/agni ./core/param ./internal/wasm" {
		t.Errorf("root module: %q", got)
	}
	if got := strings.Join(s.ModulePkgs("datasheet"), " "); got != "./svc" {
		t.Errorf("datasheet module: %q", got)
	}
	if got := strings.Join(Everything(mustConfig(t), "x").ModulePkgs("datasheet"), " "); got != "./..." {
		t.Errorf("everything: %q", got)
	}
}

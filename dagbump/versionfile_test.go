package dagbump

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReleaseWritesJSONVersionFile(t *testing.T) {
	root := t.TempDir()
	files := kitFiles("modules: [., ext/*]\nnpm: []\nversion_files: [VERSION, docs/site.json:meta.version]\n")
	files["docs/site.json"] = "{\n  \"title\": \"kit\",\n  \"meta\": {\"version\": \"v0.1.0\", \"tags\": [\"a\"]},\n  \"version\": \"keep\"\n}\n"
	dir := repo(t, root, "kit", files, "v0.1.0", "ext/a/v0.1.0", "ext/b/v0.1.0")
	commitFile(t, dir, "kit2.go", "package kit\n")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	u, _ := g.Get("kit")
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor", NoPush: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "{\n  \"title\": \"kit\",\n  \"meta\": {\"version\": \"v0.2.0\", \"tags\": [\"a\"]},\n  \"version\": \"keep\"\n}"
	if got := gitOut(t, dir, "show", "v0.2.0:docs/site.json"); got != want {
		t.Errorf("docs/site.json at the tag:\n%s", got)
	}
	if v := gitOut(t, dir, "show", "v0.2.0:VERSION"); v != "0.2.0" {
		t.Errorf("VERSION at tag = %q", v)
	}
}

func TestSetJSONString(t *testing.T) {
	in := `{"a": {"b": "1.0.0", "n": 3}, "list": [{"b": "x"}], "esc": "q\"}"}`
	got, err := setJSONString([]byte(in), "a.b", "1.1.0")
	must(t, err)
	if want := `{"a": {"b": "1.1.0", "n": 3}, "list": [{"b": "x"}], "esc": "q\"}"}`; string(got) != want {
		t.Errorf("got %s", got)
	}
	got, err = setJSONString([]byte(in), "esc", "v2")
	must(t, err)
	if want := `{"a": {"b": "1.0.0", "n": 3}, "list": [{"b": "x"}], "esc": "v2"}`; string(got) != want {
		t.Errorf("got %s", got)
	}
	for key, msg := range map[string]string{"a.n": "not a string", "a.c": "no key", "b": "no key", "a": "not a string"} {
		if _, err := setJSONString([]byte(in), key, "v"); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", key, err, msg)
		}
	}
}

const regexVersionConfig = "modules: [., ext/*]\nnpm: []\nversion_files:\n" +
	"  - VERSION\n" +
	"  - {file: Dockerfile, match: 'VERSION=(\\S+)'}\n" +
	"  - {file: charts/kit/Chart.yaml, match: '(?m)^version: (\\S+)'}\n" +
	"  - {file: charts/kit/Chart.yaml, match: 'appVersion: \"(\\S+)\"'}\n"

func TestReleaseWritesRegexVersionFile(t *testing.T) {
	root := t.TempDir()
	files := kitFiles(regexVersionConfig)
	files["Dockerfile"] = "FROM scratch\nARG VERSION=0.1.0\nENV APP_VERSION=0.1.0\n"
	files["charts/kit/Chart.yaml"] = "name: kit\nversion: 0.1.0\nappVersion: \"v0.1.0\"\n"
	dir := repo(t, root, "kit", files, "v0.1.0", "ext/a/v0.1.0", "ext/b/v0.1.0")
	commitFile(t, dir, "kit2.go", "package kit\n")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	u, _ := g.Get("kit")
	out := &bytes.Buffer{}
	if _, err := g.Release(u, &Runner{Out: out}, ReleaseOptions{Bump: "minor", NoPush: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := gitOut(t, dir, "show", "v0.2.0:Dockerfile"), "FROM scratch\nARG VERSION=0.2.0\nENV APP_VERSION=0.2.0"; got != want {
		t.Errorf("Dockerfile at the tag:\n%s", got)
	}
	if got, want := gitOut(t, dir, "show", "v0.2.0:charts/kit/Chart.yaml"), "name: kit\nversion: 0.2.0\nappVersion: \"v0.2.0\""; got != want {
		t.Errorf("Chart.yaml at the tag:\n%s", got)
	}
	if !strings.Contains(out.String(), "set Dockerfile (2 matches) to 0.2.0") {
		t.Errorf("release output has no note for the Dockerfile:\n%s", out)
	}
}

func TestRegexVersionFileMatchesNothing(t *testing.T) {
	root := t.TempDir()
	files := kitFiles(regexVersionConfig)
	files["Dockerfile"] = "FROM scratch\nARG APP=0.1.0\n"
	files["charts/kit/Chart.yaml"] = "name: kit\nversion: 0.1.0\nappVersion: \"v0.1.0\"\n"
	dir := repo(t, root, "kit", files, "v0.1.0", "ext/a/v0.1.0", "ext/b/v0.1.0")
	commitFile(t, dir, "kit2.go", "package kit\n")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	u, _ := g.Get("kit")
	_, err = g.Release(u, &Runner{Out: &bytes.Buffer{}}, ReleaseOptions{Bump: "minor", NoPush: true})
	if err == nil || !strings.Contains(err.Error(), "Dockerfile") || !strings.Contains(err.Error(), "matches nothing") {
		t.Fatalf("err = %v, want Dockerfile matches nothing", err)
	}
	if tags := gitOut(t, dir, "tag", "--list", "v0.2.0"); tags != "" {
		t.Errorf("release tagged %s after the version file failed", tags)
	}
}

func TestLoadRepoConfigVersionFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) {
		must(t, os.WriteFile(filepath.Join(dir, RepoConfigFile), []byte(body), 0o644))
	}
	write(regexVersionConfig)
	c, err := LoadRepoConfig(dir)
	must(t, err)
	want := []VersionFile{
		{File: "VERSION"},
		{File: "Dockerfile", Match: `VERSION=(\S+)`},
		{File: "charts/kit/Chart.yaml", Match: `(?m)^version: (\S+)`},
		{File: "charts/kit/Chart.yaml", Match: `appVersion: "(\S+)"`},
	}
	if !reflect.DeepEqual(c.VersionFiles, want) {
		t.Errorf("version_files = %#v", c.VersionFiles)
	}
	data, err := c.Marshal()
	must(t, err)
	if !strings.Contains(string(data), "- VERSION\n") {
		t.Errorf("a plain entry did not marshal as a string:\n%s", data)
	}
	write(string(data))
	again, err := LoadRepoConfig(dir)
	must(t, err)
	if !reflect.DeepEqual(again.VersionFiles, want) {
		t.Errorf("after a round trip, version_files = %#v", again.VersionFiles)
	}

	for body, msg := range map[string]string{
		"version_files: [{file: Dockerfile, match: 'VERSION=(\\S+'}]":       "does not compile",
		"version_files: [{file: Dockerfile, match: 'VERSION=\\S+'}]":        "one capture group",
		"version_files: [{file: Dockerfile, match: '(V)ERSION=(\\S+)'}]":    "one capture group",
		"version_files: [{match: 'VERSION=(\\S+)'}]":                        "needs a file",
		"version_files: [{file: Dockerfile, match: 'x(y)', regex: 'z(w)'}]": "regex",
	} {
		write(body + "\n")
		if _, err := LoadRepoConfig(dir); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", body, err, msg)
		}
	}
}

func TestBadVersionFileNamesTheError(t *testing.T) {
	root := t.TempDir()
	repo(t, root, "kit", kitFiles("modules: [.]\nversion_files: [{file: Dockerfile, match: 'VERSION=\\S+'}]\n"), "v0.1.0")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	if _, err := g.Get("kit"); err == nil || !strings.Contains(err.Error(), "one capture group") {
		t.Errorf("Get: err = %v, want the version_files error", err)
	}
	if _, err := g.SeedsFor("kit"); err == nil || !strings.Contains(err.Error(), "one capture group") {
		t.Errorf("SeedsFor: err = %v, want the version_files error", err)
	}
}

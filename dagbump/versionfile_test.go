package dagbump

import (
	"bytes"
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

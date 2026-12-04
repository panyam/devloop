package forgemirror

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestClassify(t *testing.T) {
	root := t.TempDir()
	gh := newUpstream(t, root, "acme", "app")
	c1 := gh.commit("c1")
	gh.commit("c2")
	c3 := gh.commit("c3")
	gh.push("main")
	run(t, gh.work, "checkout", "-q", "-b", "feat")
	c4 := gh.commit("c4")
	gh.push("feat")
	run(t, gh.work, "tag", "v1", c1)
	gh.push("v1")

	cache := filepath.Join(root, "cache.git")
	if err := fetch(cache, gh.bare); err != nil {
		t.Fatal(err)
	}
	// GitHub then force-pushes main back to a new commit off c1 and deletes
	// feat. The cache keeps c3 and c4 after the next fetch.
	run(t, gh.work, "checkout", "-q", "-B", "main", c1)
	c2b := gh.commit("c2b")
	gh.push("main")
	run(t, gh.work, "push", "-q", "origin", ":feat")
	if err := fetch(cache, gh.bare); err != nil {
		t.Fatal(err)
	}
	mine := refs(t, cache)

	other := newUpstream(t, root, "acme", "elsewhere")
	never := other.commit("pushed only to the mirror")

	sync := map[string]string{"refs/heads/main": c2b, "refs/tags/v1": mine["refs/tags/v1"]}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range sync {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			if kv[i+1] == "" {
				delete(m, kv[i])
			} else {
				m[kv[i]] = kv[i+1]
			}
		}
		return m
	}
	for _, c := range []struct {
		name   string
		last   map[string]string
		theirs map[string]string
		want   []Diff
	}{
		{"in sync", nil, sync, nil},
		{"behind", nil, with("refs/heads/main", c1), []Diff{{Kind: Behind, Ref: "refs/heads/main", Commits: 1}}},
		{"rewritten on GitHub", nil, with("refs/heads/main", c3), []Diff{{Kind: Rewritten, Ref: "refs/heads/main"}}},
		{"branch deleted on GitHub", nil, with("refs/heads/feat", c4), []Diff{{Kind: Removed, Ref: "refs/heads/feat"}}},
		{"missing tag", nil, with("refs/tags/v1", ""), []Diff{{Kind: Missing, Ref: "refs/tags/v1"}}},
		{"commit pushed only to the mirror", nil, with("refs/heads/main", never), []Diff{{Kind: Ahead, Ref: "refs/heads/main"}}},
		{"branch only on the mirror", nil, with("refs/heads/wip", never), []Diff{{Kind: Extra, Ref: "refs/heads/wip"}}},
		{"record covers a commit the cache lost", map[string]string{"refs/heads/main": never},
			with("refs/heads/main", never), []Diff{{Kind: Rewritten, Ref: "refs/heads/main"}}},
		{"record for another commit does not", map[string]string{"refs/heads/main": c3},
			with("refs/heads/main", never), []Diff{{Kind: Ahead, Ref: "refs/heads/main"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := classify(cache, c.last, mine, c.theirs)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestRewritesAndBlocking(t *testing.T) {
	diffs := []Diff{{Kind: Behind}, {Kind: Missing}}
	if rewrites(diffs) || len(blocking(diffs)) != 0 {
		t.Error("behind and missing need no force push and block nothing")
	}
	for _, k := range []Kind{Rewritten, Removed, Ahead, Extra} {
		if !rewrites([]Diff{{Kind: k}}) {
			t.Errorf("%s needs a force push or a deletion", k)
		}
	}
	if got := blocking([]Diff{{Kind: Ahead}, {Kind: Removed}, {Kind: Extra}}); len(got) != 2 {
		t.Errorf("blocking = %v, want ahead and extra", got)
	}
}

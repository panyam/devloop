package dagbump

import (
	"bytes"
	"strings"
	"testing"
)

// updateSteps dry-runs an update of app and returns the printed steps.
func updateSteps(t *testing.T, m *Manifest, opts UpdateOptions) string {
	t.Helper()
	g, err := BuildGraph(m)
	must(t, err)
	app, err := g.Get("app")
	must(t, err)
	out := &bytes.Buffer{}
	_, err = g.Update(app, &Runner{DryRun: true, Out: out}, opts)
	must(t, err)
	return out.String()
}

// inOrder fails unless each want appears in out after the one before it.
func inOrder(t *testing.T, out string, wants ...string) {
	t.Helper()
	at := 0
	for _, w := range wants {
		i := strings.Index(out[at:], w)
		if i < 0 {
			t.Fatalf("missing %q after offset %d:\n%s", w, at, out)
		}
		at += i + len(w)
	}
}

const scriptedApp = `{"name": "app", "private": true, "scripts": {%s}, "dependencies": {"@acme/lib": "^1.0.0"}}` + "\n"

func appWithScripts(scripts string) map[string]string {
	return map[string]string{"package.json": strings.Replace(scriptedApp, "%s", scripts, 1)}
}

func TestNpmUpdateRunsBuildAndTest(t *testing.T) {
	out := updateSteps(t, toolsFixture(t, appWithScripts(`"build": "tsc", "test": "vitest run"`)), UpdateOptions{})
	inOrder(t, out, "npm install '@acme/lib@^1.1.0'", "$ npm run build", "$ npm run test")
}

func TestCheckConfigRunsAfterNpmAdd(t *testing.T) {
	files := appWithScripts(`"build": "tsc"`)
	files[RepoConfigFile] = "check: make check\n"
	out := updateSteps(t, toolsFixture(t, files), UpdateOptions{})
	inOrder(t, out, "npm install '@acme/lib@^1.1.0'", "$ make check")
	if strings.Contains(out, "npm run build") {
		t.Errorf("check: should replace the default steps:\n%s", out)
	}
}

func TestNpmCheckSkipsMissingScripts(t *testing.T) {
	out := updateSteps(t, toolsFixture(t, appWithScripts(`"build": "tsc", "test": "echo \"Error: no test specified\" && exit 1"`)), UpdateOptions{})
	inOrder(t, out, "npm install", "$ npm run build")
	if strings.Contains(out, "npm run test") {
		t.Errorf("ran npm init's placeholder test script:\n%s", out)
	}
}

func TestCheckLevelBuild(t *testing.T) {
	out := updateSteps(t, toolsFixture(t, appWithScripts(`"build": "tsc", "test": "vitest run"`)), UpdateOptions{CheckLevel: "build"})
	inOrder(t, out, "npm install", "$ npm run build")
	if strings.Contains(out, "npm run test") {
		t.Errorf("--check-level build ran the tests:\n%s", out)
	}
	m := cascadeFixture(t)
	sh(t, ExpandPath(m.Find("base").Path), "git tag v0.2.0")
	g, err := BuildGraph(m)
	must(t, err)
	mid, _ := g.Get("mid")
	for _, tc := range []struct{ level, want, not string }{
		{"build", buildCheckCmd, "go test"},
		{"", "go test ./...", buildCheckCmd},
	} {
		out := &bytes.Buffer{}
		_, err := g.Update(mid, &Runner{DryRun: true, Out: out}, UpdateOptions{CheckLevel: tc.level})
		must(t, err)
		inOrder(t, out.String(), "go mod tidy", tc.want)
		if strings.Contains(out.String(), tc.not) {
			t.Errorf("level %q ran %q:\n%s", tc.level, tc.not, out)
		}
	}
	if _, err := g.Update(mid, &Runner{DryRun: true, Out: &bytes.Buffer{}}, UpdateOptions{CheckLevel: "lint"}); err == nil {
		t.Error("an unknown check level was accepted")
	}
}

// A failing test in the updated module stops the update before its commit.
func TestGoUpdateRunsTests(t *testing.T) {
	m, _, base, mid := applyFixture(t)
	commitFile(t, mid, "mid_test.go", "package mid\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) { t.Fatal(\"broken\") }\n")
	sh(t, base, "git tag v0.2.0")
	g, err := BuildGraph(m)
	must(t, err)
	u, _ := g.Get("mid")
	head := gitOut(t, mid, "rev-parse", "HEAD")
	out := &bytes.Buffer{}
	_, err = g.Update(u, &Runner{Out: out}, UpdateOptions{})
	if err == nil || !strings.Contains(err.Error(), "go test") {
		t.Fatalf("update with a failing test: err = %v\n%s", err, out)
	}
	inOrder(t, out.String(), "go vet ./...", "go test ./...")
	if got := gitOut(t, mid, "rev-parse", "HEAD"); got != head {
		t.Errorf("update committed despite the failing test")
	}
}

func TestLocalReplaceWarnsAboutCheck(t *testing.T) {
	m, _, _, _ := applyFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	mid, _ := g.Get("mid")
	if w := strings.Join(mid.Project.Warnings, ";"); !strings.Contains(w, "the check proves nothing about the release") {
		t.Errorf("warnings = %q", w)
	}
}

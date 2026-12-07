package dagbump

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// govulncheckJSON is trimmed from a real govulncheck v1.10.0 run, plus one
// finding that reaches x/net through example.com/base, a manifest module.
const govulncheckJSON = `{"config": {"protocol_version": "v1.0.0"}}
{"osv": {"id": "GO-2021-0113"}}
{"finding": {"osv": "GO-2026-6809", "fixed_version": "v1.27.3", "trace": [{"module": "stdlib", "version": "v1.27.2"}]}}
{"finding": {"osv": "GO-2021-0113", "fixed_version": "v0.3.7", "trace": [{"module": "golang.org/x/text", "version": "v0.3.5"}]}}
{"finding": {"osv": "GO-2022-1059", "fixed_version": "v0.3.8", "trace": [{"module": "golang.org/x/text", "version": "v0.3.5", "package": "golang.org/x/text/language"}]}}
{"finding": {"osv": "GO-2021-0113", "fixed_version": "v0.3.7", "trace": [{"module": "golang.org/x/text", "version": "v0.3.5", "package": "golang.org/x/text/language", "function": "Parse"}, {"module": "example.com/svc", "package": "example.com/svc", "function": "main"}]}}
{"finding": {"osv": "GO-2026-1111", "fixed_version": "v0.40.0", "trace": [{"module": "golang.org/x/net", "version": "v0.30.0", "function": "Parse"}, {"module": "example.com/base", "function": "Load"}, {"module": "example.com/svc", "function": "main"}]}}
`

// npmAuditJSON is trimmed from a real npm audit --json run, plus a
// low-severity advisory, one with no fix, and one whose fix is a major bump.
const npmAuditJSON = `{"auditReportVersion": 2, "vulnerabilities": {
 "lodash": {"name": "lodash", "severity": "high", "isDirect": true,
  "via": [{"source": 1106913, "name": "lodash", "url": "https://github.com/advisories/GHSA-35jh-r3h4-6jhm", "severity": "high", "range": "<4.17.21"},
          {"source": 1, "name": "lodash", "url": "https://github.com/advisories/GHSA-low0-0000-0000", "severity": "low", "range": "<4.17.20"}],
  "fixAvailable": {"name": "lodash", "version": "4.18.1", "isSemVerMajor": false}},
 "wrapper": {"name": "wrapper", "severity": "high", "via": ["lodash"], "fixAvailable": true},
 "nofix": {"name": "nofix", "severity": "critical", "via": [{"name": "nofix", "url": "https://github.com/advisories/GHSA-none-0000-0000", "severity": "critical"}], "fixAvailable": false},
 "major": {"name": "major", "severity": "high", "via": [{"name": "major", "url": "https://github.com/advisories/GHSA-majr-0000-0000", "severity": "high"}], "fixAvailable": {"name": "major", "version": "2.0.0", "isSemVerMajor": true}}
}}`

const pnpmAuditJSON = `{"advisories": {
 "1106913": {"module_name": "lodash", "severity": "high", "github_advisory_id": "GHSA-35jh-r3h4-6jhm", "patched_versions": ">=4.17.21", "findings": [{"version": "4.17.15"}]},
 "9": {"module_name": "nofix", "severity": "high", "github_advisory_id": "GHSA-none-0000-0000", "patched_versions": "<0.0.0", "findings": [{"version": "1.0.0"}]}
}}`

// pnpmCrossMajorJSON is trimmed from a real pnpm 12.23.0 audit --json --prod
// run in excaliframe, plus a 0.x package. lodash's advisory names no fix. pnpm lists GHSA-28wg once per
// vulnerable range: nanoid 3.3.3 has a fix in 3.x, and 4.0.2 only in 5.x.
const pnpmCrossMajorJSON = `{"advisories": {
 "1138811": {"module_name": "nanoid", "severity": "high", "github_advisory_id": "GHSA-28wg-ghj8-5hjv", "patched_versions": ">=3.3.16", "vulnerable_versions": "<3.3.16", "findings": [{"version": "3.3.3"}]},
 "1138810": {"module_name": "nanoid", "severity": "high", "github_advisory_id": "GHSA-28wg-ghj8-5hjv", "patched_versions": ">=5.1.16", "vulnerable_versions": ">=4.0.0 <5.1.16", "findings": [{"version": "4.0.2"}]},
 "1139427": {"module_name": "nanoid", "severity": "high", "github_advisory_id": "GHSA-2v37-7h3g-55p8", "patched_versions": ">=3.3.18", "vulnerable_versions": "<3.3.18", "findings": [{"version": "3.3.3"}]},
 "1251034": {"module_name": "minimatch", "severity": "moderate", "github_advisory_id": "GHSA-c859-jr93-m5j4", "patched_versions": ">=11.0.8", "vulnerable_versions": ">=7.4.0 <=11.0.7", "findings": [{"version": "9.0.9"}]},
 "1224658": {"module_name": "immutable", "severity": "high", "github_advisory_id": "GHSA-v56q-mh7h-f735", "patched_versions": ">=4.3.9", "vulnerable_versions": ">=4.0.0-rc.1 <4.3.9", "findings": [{"version": "4.3.8"}]},
 "8": {"module_name": "lodash", "severity": "high", "github_advisory_id": "GHSA-f23m-r3pf-42rh", "patched_versions": "", "vulnerable_versions": "<=4.17.23", "findings": [{"version": "4.17.23"}]},
 "7": {"module_name": "zero", "severity": "high", "github_advisory_id": "GHSA-zero-0000-0000", "patched_versions": ">=0.4.2", "vulnerable_versions": "<0.4.2", "findings": [{"version": "0.3.1"}]}
}}`

func TestParsePnpmCrossMajor(t *testing.T) {
	fs, notes, err := parsePnpmAudit(pnpmCrossMajorJSON, "web", "moderate")
	must(t, err)
	want := "npm:web:GHSA-28wg-ghj8-5hjv in nanoid 3.3.3, fixed in >=3.3.16; npm:web:GHSA-2v37-7h3g-55p8 in nanoid 3.3.3, fixed in >=3.3.18; npm:web:GHSA-v56q-mh7h-f735 in immutable 4.3.8, fixed in >=4.3.9"
	if got := findingStrings(fs); got != want {
		t.Errorf("findings = %s\nwant %s", got, want)
	}
	for _, n := range []string{"GHSA-28wg-ghj8-5hjv in nanoid 4.0.2", "GHSA-c859-jr93-m5j4 in minimatch 9.0.9", "GHSA-zero-0000-0000 in zero 0.3.1", "GHSA-f23m-r3pf-42rh in lodash 4.17.23: the advisory names no fixed version"} {
		if !strings.Contains(strings.Join(notes, "\n"), n) {
			t.Errorf("notes lack %q:\n%s", n, strings.Join(notes, "\n"))
		}
	}
	if len(notes) != 4 {
		t.Errorf("notes = %q", notes)
	}
}

func TestPnpmOverrides(t *testing.T) {
	g := svcFixture(t)
	svc, _ := g.Get("svc")
	fs, _, err := parsePnpmAudit(pnpmCrossMajorJSON, "web", "moderate")
	must(t, err)
	got := pnpmOverrides(svc, fs)
	// One key per caret range, at the highest floor its findings need.
	want := map[string]string{"nanoid@>=3.0.0 <3.3.18": "^3.3.18", "immutable@>=4.0.0 <4.3.9": "^4.3.9"}
	if len(got) != 1 || !reflect.DeepEqual(got["web"], want) {
		t.Errorf("overrides = %v\nwant web: %v", got, want)
	}

	for _, c := range []struct{ name, have, want string }{
		{"no file", "", "overrides:\n  'immutable@>=4.0.0 <4.3.9': ^4.3.9\n  'nanoid@>=3.0.0 <3.3.18': ^3.3.18\n"},
		{"no overrides block", "packages:\n  - web",
			"packages:\n  - web\n\noverrides:\n  'immutable@>=4.0.0 <4.3.9': ^4.3.9\n  'nanoid@>=3.0.0 <3.3.18': ^3.3.18\n"},
		{"existing overrides", "overrides:\n    left-pad@<1.3.0: ^1.3.0\n    'nanoid@>=3.0.0 <3.3.18': ^3.3.16\nallowBuilds:\n  esbuild: true\n",
			"overrides:\n    'immutable@>=4.0.0 <4.3.9': ^4.3.9\n    left-pad@<1.3.0: ^1.3.0\n    'nanoid@>=3.0.0 <3.3.18': ^3.3.18\nallowBuilds:\n  esbuild: true\n"},
	} {
		dir := t.TempDir()
		if c.have != "" {
			must(t, os.WriteFile(filepath.Join(dir, "pnpm-workspace.yaml"), []byte(c.have), 0o644))
		}
		_, err := writePnpmOverrides(dir, want)
		must(t, err)
		data, err := os.ReadFile(filepath.Join(dir, "pnpm-workspace.yaml"))
		must(t, err)
		if string(data) != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, data, c.want)
		}
	}
}

func TestUpdateCommitsNewPnpmWorkspace(t *testing.T) {
	root := t.TempDir()
	dir := repo(t, root, "web", map[string]string{
		"package.json":   `{"name": "web", "private": true, "dependencies": {"nanoid": "^3.3.3"}}` + "\n",
		"pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	web, _ := g.Get("web")
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "pnpm"), []byte("#!/bin/sh\ncase \"$1\" in --version) echo 12.23.0;; install) exit 0;; *) exit 9;; esac\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	fs := []Finding{{ID: "GHSA-28wg-ghj8-5hjv", Kind: "npm", Module: "nanoid", Version: "3.3.3", Fixed: ">=3.3.16", Tool: "pnpm"}}
	_, err = g.Update(web, &Runner{Out: &bytes.Buffer{}}, UpdateOptions{Security: fs, NoBuild: true})
	must(t, err)
	if files := gitOut(t, dir, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, "pnpm-workspace.yaml") {
		t.Errorf("the fix commit has %q, want pnpm-workspace.yaml in it", files)
	}
	if st := gitOut(t, dir, "status", "--short"); st != "" {
		t.Errorf("left uncommitted: %q", st)
	}

	// pnpm 9 reads overrides from package.json, so the update stops.
	must(t, os.WriteFile(filepath.Join(bin, "pnpm"), []byte("#!/bin/sh\necho 9.15.0\n"), 0o755))
	if _, err := g.Update(web, &Runner{Out: &bytes.Buffer{}}, UpdateOptions{Security: fs, NoBuild: true}); err == nil || !strings.Contains(err.Error(), "pnpm 10 or later") {
		t.Errorf("pnpm 9: err = %v", err)
	}
}

func findingStrings(fs []Finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Kind+":"+dirOrDot(f.Dir)+":"+f.String())
	}
	return strings.Join(out, "; ")
}

func TestParseGovulncheck(t *testing.T) {
	ours := map[string]bool{"example.com/svc": true, "example.com/base": true}
	fs, err := parseGovulncheck(govulncheckJSON, &GoModule{Path: "example.com/svc"}, ours)
	must(t, err)
	// Only the called advisory counts. stdlib and GO-2022-1059 are module or
	// package level, and x/net is reached through base, whose release fixes it.
	if got, want := findingStrings(fs), "go:.:GO-2021-0113 in golang.org/x/text v0.3.5, fixed in v0.3.7"; got != want {
		t.Errorf("findings = %s\nwant %s", got, want)
	}
	if _, err := parseGovulncheck("not json", &GoModule{}, ours); err == nil {
		t.Error("garbage output parsed")
	}
}

func TestParseNpmAudit(t *testing.T) {
	fs, err := parseNpmAudit(npmAuditJSON, "web", "moderate")
	must(t, err)
	if got, want := findingStrings(fs), "npm:web:GHSA-35jh-r3h4-6jhm in lodash <4.17.21, fixed in 4.18.1"; got != want {
		t.Errorf("findings = %s\nwant %s", got, want)
	}
	if fs, _ := parseNpmAudit(npmAuditJSON, "", "low"); len(fs) != 2 {
		t.Errorf("--vuln-severity low: %s", findingStrings(fs))
	}
	if _, err := parseNpmAudit(`{"error": {"summary": "registry down"}}`, "", "low"); err == nil || !strings.Contains(err.Error(), "registry down") {
		t.Errorf("an audit error: err = %v", err)
	}
	fs, _, err = parsePnpmAudit(pnpmAuditJSON, "", "moderate")
	must(t, err)
	if got, want := findingStrings(fs), "npm:.:GHSA-35jh-r3h4-6jhm in lodash 4.17.15, fixed in >=4.17.21"; got != want {
		t.Errorf("pnpm findings = %s\nwant %s", got, want)
	}
}

// svcFixture: svc is a Go module with an npm package at its root.
func svcFixture(t *testing.T) *Graph {
	t.Helper()
	root := t.TempDir()
	repo(t, root, "svc", map[string]string{
		"go.mod":            gomod("example.com/svc"),
		"main.go":           "package main\n\nfunc main() {}\n",
		"package.json":      `{"name": "svc-web", "private": true, "dependencies": {"lodash": "^4.17.15"}}` + "\n",
		"package-lock.json": `{"packages": {"node_modules/lodash": {"version": "4.17.15"}}}` + "\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	return g
}

func TestScanVulns(t *testing.T) {
	g := svcFixture(t)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "govulncheck.json"), []byte(govulncheckJSON), 0o644))
	must(t, os.WriteFile(filepath.Join(bin, "audit.json"), []byte(npmAuditJSON), 0o644))
	// npm audit exits 1 when it finds something.
	must(t, os.WriteFile(filepath.Join(bin, "npm"), []byte("#!/bin/sh\ncat "+filepath.Join(bin, "audit.json")+"\nexit 1\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DAGBUMP_GOVULNCHECK", "cat "+filepath.Join(bin, "govulncheck.json")+"; true")
	got, failed, err := g.ScanVulns(VulnOptions{})
	must(t, err)
	if len(failed) > 0 {
		t.Errorf("failed = %v", failed)
	}
	// No manifest module provides example.com/base here, so svc fixes x/net itself.
	want := "go:.:GO-2021-0113 in golang.org/x/text v0.3.5, fixed in v0.3.7; go:.:GO-2026-1111 in golang.org/x/net v0.30.0, fixed in v0.40.0; npm:.:GHSA-35jh-r3h4-6jhm in lodash <4.17.21, fixed in 4.18.1"
	if s := findingStrings(got["svc"]); s != want || len(got) != 1 {
		t.Errorf("scan = %v\nwant svc: %s", got, want)
	}

	// A failing scanner is reported, and the npm audit still runs.
	t.Setenv("DAGBUMP_GOVULNCHECK", "echo broken >&2; exit 1")
	got, failed, err = g.ScanVulns(VulnOptions{})
	must(t, err)
	if len(failed) != 1 || !strings.Contains(failed[0], "govulncheck in") || !strings.Contains(failed[0], "broken") {
		t.Errorf("failed = %v", failed)
	}
	if s := findingStrings(got["svc"]); !strings.HasPrefix(s, "npm:") {
		t.Errorf("after a govulncheck failure, scan = %s", s)
	}
}

func TestStdlibFindingsSeedAppsOnly(t *testing.T) {
	// The fake reports the advisory as called from whichever repo it runs in.
	script := `#!/bin/sh
name=$(basename "$(dirname "$PWD")")
echo '{"finding": {"osv": "GO-2026-6809", "fixed_version": "v1.27.3", "trace": [{"module": "stdlib", "version": "v1.27.2", "function": "Get"}, {"module": "example.com/'$name'", "function": "main"}]}}'
`
	root := t.TempDir()
	repo(t, root, "lib", map[string]string{"go.mod": gomod("example.com/lib")}, "v1.0.0")
	repo(t, root, "app", map[string]string{"go.mod": gomod("example.com/app")})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "scan.sh"), []byte(script), 0o755))
	t.Setenv("DAGBUMP_GOVULNCHECK", filepath.Join(bin, "scan.sh"))
	out := &bytes.Buffer{}
	got, _, err := g.ScanVulns(VulnOptions{Out: out})
	must(t, err)
	if len(got) != 1 || findingStrings(got["app"]) != "go:.:GO-2026-6809 in stdlib v1.27.2, fixed in v1.27.3" {
		t.Errorf("scan = %v", got)
	}
	if !strings.Contains(out.String(), "GO-2026-6809 is in the standard library (fixed in Go 1.27.3)") {
		t.Errorf("no note for the lib's stdlib finding:\n%s", out)
	}
}

func TestPlanSeedsSecurityFirst(t *testing.T) {
	m := cascadeFixture(t)
	root := filepath.Dir(filepath.Dir(ExpandPath(m.Find("base").Path)))
	repo(t, root, "zed", map[string]string{"go.mod": gomod("example.com/zed")}, "v1.0.0")
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	base, _ := g.Get("base")
	fix := []Finding{{ID: "GO-2021-0113", Kind: "go", Module: "golang.org/x/text", Version: "v0.3.5", Fixed: "v0.3.7"}}
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{base}, Security: map[string][]Finding{"zed": fix}})
	must(t, err)
	if got, want := planString(plan), "1:zed:release 1:base:release 2:mid:release 3:app:update"; got != want {
		t.Fatalf("plan = %s, want %s", got, want)
	}
	if r := strings.Join(plan.Nodes[0].Reasons, ";"); r != "security: GO-2021-0113 in golang.org/x/text v0.3.5, fixed in v0.3.7" {
		t.Errorf("zed reasons = %q", r)
	}
	pf, err := g.NewPlanFile(plan, []string{"base"}, false)
	must(t, err)
	if len(pf.Units[0].Security) != 1 {
		t.Fatalf("plan file security = %v", pf.Units[0].Security)
	}
	prompt, _, err := pf.NotesPrompt("zed")
	must(t, err)
	if !strings.Contains(prompt, `"security_fixes"`) || !strings.Contains(prompt, "Security section first") {
		t.Errorf("notes prompt lacks the security fixes:\n%s", prompt)
	}
}

func TestUpdateAppliesSecurityFixes(t *testing.T) {
	g := svcFixture(t)
	svc, _ := g.Get("svc")
	fixes := []Finding{
		{ID: "GO-2021-0113", Kind: "go", Module: "golang.org/x/text", Fixed: "v0.3.7"},
		{ID: "GO-2022-1059", Kind: "go", Module: "golang.org/x/text", Fixed: "v0.3.8"},
		{ID: "GO-2026-6809", Kind: "go", Module: "stdlib", Fixed: "v1.27.3"},
		{ID: "GHSA-35jh-r3h4-6jhm", Kind: "npm", Module: "lodash", Fixed: "4.18.1"},
	}
	out := &bytes.Buffer{}
	subject, err := g.Update(svc, &Runner{DryRun: true, Out: out}, UpdateOptions{Security: fixes})
	must(t, err)
	inOrder(t, out.String(), "# record go vet findings in . before the update", "$ go get golang.org/x/text@v0.3.8", "$ go get toolchain@go1.27.3", "$ go mod tidy",
		"$ npm audit fix --omit=dev", "$ go vet -json ./...", "$ go test -vet=off ./...", "git commit")
	if want := "deps: fix GHSA-35jh-r3h4-6jhm, GO-2021-0113, GO-2022-1059, 1 more"; subject != want {
		t.Errorf("subject = %q, want %q", subject, want)
	}
}

// yarnAuditJSON is trimmed from a real yarn 1.22.22 audit --json run, plus a
// transitive advisory and one whose fix is a major bump.
const yarnAuditJSON = `{"type":"auditAdvisory","data":{"resolution":{"id":1106913,"path":"lodash"},"advisory":{"findings":[{"version":"4.17.15","paths":["lodash"]}],"module_name":"lodash","severity":"high","github_advisory_id":"GHSA-35jh-r3h4-6jhm","patched_versions":">=4.17.21"}}}
{"type":"auditAdvisory","data":{"resolution":{"id":1106920,"path":"lodash"},"advisory":{"findings":[{"version":"4.17.15","paths":["lodash"]}],"module_name":"lodash","severity":"high","github_advisory_id":"GHSA-p6mc-m468-83gw","patched_versions":">=4.17.19"}}}
{"type":"auditAdvisory","data":{"resolution":{"id":3,"path":"body-parser>qs"},"advisory":{"findings":[{"version":"6.7.0"}],"module_name":"qs","severity":"high","github_advisory_id":"GHSA-hrpp-h998-j3pp","patched_versions":">=6.7.3"}}}
{"type":"auditAdvisory","data":{"resolution":{"id":4,"path":"old"},"advisory":{"findings":[{"version":"1.2.0"}],"module_name":"old","severity":"high","github_advisory_id":"GHSA-majr-0000-0000","patched_versions":">=2.0.0"}}}
{"type":"auditSummary","data":{"vulnerabilities":{"high":4}}}
`

// yarnBerryAuditJSON is trimmed from a real yarn 4.9.1 npm audit --json run.
const yarnBerryAuditJSON = `{"value":"lodash","children":{"ID":1106913,"Issue":"Command Injection in lodash","URL":"https://github.com/advisories/GHSA-35jh-r3h4-6jhm","Severity":"high","Vulnerable Versions":"<4.17.21","Tree Versions":["4.17.15"],"Dependents":["x@workspace:."]}}
{"value":"lodash","children":{"ID":1108258,"Issue":"ReDoS in lodash","URL":"https://github.com/advisories/GHSA-29mw-wpgm-hmr9","Severity":"low","Vulnerable Versions":">=4.0.0 <4.17.21","Tree Versions":["4.17.15"],"Dependents":["x@workspace:."]}}
`

func TestParseYarnAudits(t *testing.T) {
	fs, notes, err := parseYarnAudit(yarnAuditJSON, "web", "moderate")
	must(t, err)
	if got, want := findingStrings(fs), "npm:web:GHSA-35jh-r3h4-6jhm in lodash 4.17.15, fixed in >=4.17.21; npm:web:GHSA-p6mc-m468-83gw in lodash 4.17.15, fixed in >=4.17.19"; got != want {
		t.Errorf("yarn v1 findings = %s\nwant %s", got, want)
	}
	if n := strings.Join(notes, "\n"); !strings.Contains(n, "GHSA-hrpp-h998-j3pp in qs (through body-parser>qs) needs resolutions") ||
		!strings.Contains(n, "GHSA-majr-0000-0000 in old 1.2.0: the fix (>=2.0.0) is not in the same major") {
		t.Errorf("yarn v1 notes:\n%s", n)
	}
	fs, err = parseYarnBerryAudit(yarnBerryAuditJSON, "", "moderate")
	must(t, err)
	if got, want := findingStrings(fs), "npm:.:GHSA-35jh-r3h4-6jhm in lodash 4.17.15"; got != want || fs[0].Tool != "yarn-berry" {
		t.Errorf("yarn berry findings = %s (tool %s)\nwant %s", got, fs[0].Tool, want)
	}
}

func TestYarnSecuritySteps(t *testing.T) {
	g := svcFixture(t)
	svc, _ := g.Get("svc")
	v1, _, err := parseYarnAudit(yarnAuditJSON, "web", "moderate")
	must(t, err)
	berry, err := parseYarnBerryAudit(yarnBerryAuditJSON, "app", "moderate")
	must(t, err)
	var got []string
	for _, st := range securitySteps(svc, append(v1, berry...)) {
		got = append(got, st[0]+": "+st[1])
	}
	// yarn v1 moves lodash to the highest floor any advisory needs.
	if want := "app: yarn up -R lodash; web: yarn upgrade 'lodash@^4.17.21'"; strings.Join(got, "; ") != want {
		t.Errorf("steps = %q\nwant %q", strings.Join(got, "; "), want)
	}
}

func TestScanYarnBerry(t *testing.T) {
	root := t.TempDir()
	repo(t, root, "web", map[string]string{
		"package.json": `{"name": "web", "private": true, "dependencies": {"lodash": "^4.17.15"}}` + "\n",
		"yarn.lock":    "__metadata:\n  version: 8\n\n\"lodash@npm:^4.17.15\":\n  version: 4.17.15\n",
	})
	g, err := BuildGraph(manifestFor(t, root))
	must(t, err)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "audit.json"), []byte(yarnBerryAuditJSON), 0o644))
	must(t, os.WriteFile(filepath.Join(bin, "yarn"), []byte("#!/bin/sh\n[ \"$1 $2\" = 'npm audit' ] || exit 9\ncat "+filepath.Join(bin, "audit.json")+"\nexit 1\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, failed, err := g.ScanVulns(VulnOptions{})
	must(t, err)
	if s := findingStrings(got["web"]); s != "npm:.:GHSA-35jh-r3h4-6jhm in lodash 4.17.15" || len(failed) > 0 {
		t.Errorf("scan = %s, failed = %v", s, failed)
	}
}

func TestErrorLine(t *testing.T) {
	err := errors.New(`sh -c go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -format json ./... (in ~/projects/sdl/main): exit status 1: govulncheck: loading packages: 
There are errors with the provided package patterns:

cmd/sdl/commands/serve.go:11:2: github.com/panyam/goapplib@v0.0.34: replacement directory ./locallinks/newstack/goapplib/main does not exist
web/server/template_setup.go:5:2: github.com/panyam/templar@v0.0.32: replacement directory ./locallinks/newstack/templar/main does not exist`)
	if got, want := errorLine(err), "cmd/sdl/commands/serve.go:11:2: github.com/panyam/goapplib@v0.0.34: replacement directory ./locallinks/newstack/goapplib/main does not exist"; got != want {
		t.Errorf("errorLine = %q\nwant %q", got, want)
	}
}

func TestPlanFileRecordsNotScanned(t *testing.T) {
	m := cascadeFixture(t)
	g, err := BuildGraph(m)
	must(t, err)
	base, _ := g.Get("base")
	plan, err := g.Plan(PlanOptions{Seeds: []*Unit{base}})
	must(t, err)
	pf, err := g.NewPlanFile(plan, []string{"base"}, false)
	must(t, err)
	pf.Vuln, pf.NotScanned = true, []string{"govulncheck in ~/x: missing go.sum entry"}
	path := filepath.Join(t.TempDir(), "dagbump.plan")
	must(t, pf.Save(path))
	back, err := LoadPlanFile(path)
	must(t, err)
	if !back.Vuln || strings.Join(back.NotScanned, ";") != "govulncheck in ~/x: missing go.sum entry" {
		t.Errorf("reloaded vuln = %v, not_scanned = %v", back.Vuln, back.NotScanned)
	}
}

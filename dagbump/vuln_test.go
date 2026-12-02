package dagbump

import (
	"bytes"
	"os"
	"path/filepath"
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
	fs, err = parsePnpmAudit(pnpmAuditJSON, "", "moderate")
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
	inOrder(t, out.String(), "$ go get golang.org/x/text@v0.3.8", "$ go get toolchain@go1.27.3", "$ go mod tidy",
		"$ npm audit fix --omit=dev", "$ go vet ./...", "$ go test ./...", "git commit")
	if want := "deps: fix GHSA-35jh-r3h4-6jhm, GO-2021-0113, GO-2022-1059, 1 more"; subject != want {
		t.Errorf("subject = %q, want %q", subject, want)
	}
}

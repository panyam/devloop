package dagbump

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/semver"
)

// Finding is one advisory that a unit can fix by moving one dependency. The
// plan file lists them under a unit's security:, and apply fixes them in the
// unit's dependency update (issue 41).
type Finding struct {
	ID string `yaml:"id" json:"id"`
	// Kind is go or npm.
	Kind string `yaml:"kind" json:"kind"`
	// Dir is the Go module or npm lockfile folder, relative to the project.
	Dir string `yaml:"dir" json:"dir"`
	// Module is the vulnerable module or package; "stdlib" for Go's.
	Module  string `yaml:"module" json:"module"`
	Version string `yaml:"version,omitempty" json:"version,omitempty"`
	// Fixed is the first fixed version, when the scanner names one.
	Fixed    string `yaml:"fixed,omitempty" json:"fixed,omitempty"`
	Severity string `yaml:"severity,omitempty" json:"severity,omitempty"`
}

func (f Finding) String() string {
	s := fmt.Sprintf("%s in %s", f.ID, f.Module)
	if f.Version != "" {
		s += " " + f.Version
	}
	if f.Fixed != "" {
		s += ", fixed in " + f.Fixed
	}
	return s
}

// GovulncheckVersion is the govulncheck that vuln scans go run. go run builds
// it with the Go on PATH, so it never loads packages with a stale toolchain.
const GovulncheckVersion = "v1.10.0"

// govulncheckCmd is the command a scan runs. DAGBUMP_GOVULNCHECK replaces it.
func govulncheckCmd() string {
	if c := os.Getenv("DAGBUMP_GOVULNCHECK"); c != "" {
		return c
	}
	return "go run golang.org/x/vuln/cmd/govulncheck@" + GovulncheckVersion
}

var severityRank = map[string]int{"info": 0, "low": 1, "moderate": 2, "high": 3, "critical": 4}

// VulnOptions controls ScanVulns.
type VulnOptions struct {
	// MinSeverity drops npm advisories below it: low, moderate (the default),
	// high or critical. Go advisories carry no severity and are all kept.
	MinSeverity string
	Out         io.Writer
}

// ScanVulns runs govulncheck in each Go module and npm or pnpm audit in each
// npm lockfile folder of every unit, and returns the fixable findings by unit
// name. Go findings count only when the code calls the vulnerable function,
// and only in the unit that reaches it without going through another
// manifest module: that module's own release carries the fix down. npm audits
// cover production dependencies, and skip private packages inside libraries.
// A folder that fails to scan goes into the second result and the scan
// goes on, so one broken clone does not hide the rest.
func (g *Graph) ScanVulns(opts VulnOptions) (map[string][]Finding, []string, error) {
	if opts.MinSeverity == "" {
		opts.MinSeverity = "moderate"
	}
	if _, ok := severityRank[opts.MinSeverity]; !ok {
		return nil, nil, fmt.Errorf("severity %q: want low, moderate, high or critical", opts.MinSeverity)
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	ours := map[string]bool{}
	for _, p := range g.Projects {
		for _, m := range p.Modules {
			ours[m.Path] = true
		}
	}
	env := []string{"GOWORK=off", "GOFLAGS="}
	for _, kv := range g.goEnv() {
		if strings.HasPrefix(kv, "GOPRIVATE=") {
			env = append(env, kv)
		}
	}
	out := map[string][]Finding{}
	var failed []string
	stdlib := map[string]string{} // advisory -> fixed Go version, found in libs
	for _, u := range g.Units {
		if u.Project.LoadErr != nil {
			continue
		}
		for _, m := range u.Modules {
			fmt.Fprintf(opts.Out, "govulncheck %s (%s)\n", u.Name, dirOrDot(m.Dir))
			// In JSON mode govulncheck exits 0 with findings, so any failure is real.
			data, err := run(filepath.Join(u.Project.Dir, m.Dir), env, "sh", "-c", govulncheckCmd()+" -format json ./...")
			var fs []Finding
			if err == nil {
				fs, err = parseGovulncheck(data, m, ours)
			}
			if err != nil {
				failed = append(failed, fmt.Sprintf("govulncheck in %s: %v", CompactPath(filepath.Join(u.Project.Dir, m.Dir)), err))
				continue
			}
			// A lib's toolchain line does not reach the Go its users build
			// with, so only an app's release fixes a standard library advisory.
			if u.Kind() == "lib" {
				kept := fs[:0]
				for _, f := range fs {
					if f.Module == "stdlib" {
						stdlib[f.ID] = f.Fixed
					} else {
						kept = append(kept, f)
					}
				}
				fs = kept
			}
			out[u.Name] = append(out[u.Name], fs...)
		}
		seen := map[string]bool{}
		for _, n := range u.Npm {
			if n.LockDir == "" || seen[n.LockDir] || (n.Private && u.Kind() == "lib") {
				continue
			}
			seen[n.LockDir] = true
			rel, _ := filepath.Rel(u.Project.Dir, n.LockDir)
			if rel == "." {
				rel = ""
			}
			var fs []Finding
			var err error
			switch n.Manager {
			case "npm":
				fmt.Fprintf(opts.Out, "npm audit %s (%s)\n", u.Name, dirOrDot(rel))
				var data string
				if data, err = runShell(n.LockDir, nil, "npm audit --json --omit=dev"); err == nil {
					fs, err = parseNpmAudit(data, rel, opts.MinSeverity)
				}
			case "pnpm":
				fmt.Fprintf(opts.Out, "pnpm audit %s (%s)\n", u.Name, dirOrDot(rel))
				var data string
				if data, err = runShell(n.LockDir, nil, "pnpm audit --json --prod"); err == nil {
					fs, err = parsePnpmAudit(data, rel, opts.MinSeverity)
				}
			default:
				fmt.Fprintf(opts.Out, "%s: %s audit is not supported; skipped %s\n", u.Name, n.Manager, dirOrDot(rel))
				continue
			}
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s audit in %s: %v", n.Manager, CompactPath(n.LockDir), err))
				continue
			}
			out[u.Name] = append(out[u.Name], fs...)
		}
		if len(out[u.Name]) == 0 {
			delete(out, u.Name)
		}
	}
	for _, id := range sortedKeys(stdlib) {
		fmt.Fprintf(opts.Out, "%s is in the standard library (fixed in Go %s): libs leave it to their users' Go; upgrade the Go you build with\n", id, strings.TrimPrefix(stdlib[id], "v"))
	}
	return out, failed, nil
}

// runShell runs a shell command and returns its stdout. Audit tools exit
// non-zero when they find something, so only a run with no output fails;
// the parsers reject output that is not a report.
func runShell(dir string, env []string, shell string) (string, error) {
	out, err := run(dir, env, "sh", "-c", shell)
	if err != nil && strings.TrimSpace(out) == "" {
		return "", err
	}
	return out, nil
}

type vulnFrame struct {
	Module   string `json:"module"`
	Version  string `json:"version"`
	Function string `json:"function"`
}

// parseGovulncheck reads govulncheck's JSON stream for module m. A finding
// whose first frame names a function is called; others only show that the
// module is required. The fixed version is the highest any called advisory
// of that module needs.
func parseGovulncheck(data string, m *GoModule, ours map[string]bool) ([]Finding, error) {
	dec := json.NewDecoder(strings.NewReader(data))
	byKey := map[string]*Finding{}
	for {
		var msg struct {
			Finding *struct {
				OSV   string      `json:"osv"`
				Fixed string      `json:"fixed_version"`
				Trace []vulnFrame `json:"trace"`
			} `json:"finding"`
		}
		if err := dec.Decode(&msg); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		f := msg.Finding
		if f == nil || len(f.Trace) == 0 || f.Trace[0].Function == "" || f.Fixed == "" {
			continue
		}
		through := false
		for _, fr := range f.Trace[1:] {
			if ours[fr.Module] && fr.Module != m.Path {
				through = true
			}
		}
		if through || ours[f.Trace[0].Module] {
			continue
		}
		key := f.OSV + " " + f.Trace[0].Module
		if byKey[key] == nil {
			byKey[key] = &Finding{ID: f.OSV, Kind: "go", Dir: m.Dir, Module: f.Trace[0].Module, Version: f.Trace[0].Version, Fixed: f.Fixed}
		}
	}
	return sortedFindings(byKey), nil
}

// parseNpmAudit reads npm audit --json (report version 2). Only entries
// that carry an advisory count; npm lists their dependents too. An entry
// with no fix, or whose fix is a major bump, is left for a person.
func parseNpmAudit(data, dir, minSeverity string) ([]Finding, error) {
	var rep struct {
		Vulnerabilities map[string]struct {
			Name         string            `json:"name"`
			Via          []json.RawMessage `json:"via"`
			FixAvailable json.RawMessage   `json:"fixAvailable"`
		} `json:"vulnerabilities"`
		Error *struct {
			Summary string `json:"summary"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &rep); err != nil {
		return nil, err
	}
	if rep.Error != nil {
		return nil, fmt.Errorf("%s", rep.Error.Summary)
	}
	byKey := map[string]*Finding{}
	for _, v := range rep.Vulnerabilities {
		var fix struct {
			Version string `json:"version"`
			Major   bool   `json:"isSemVerMajor"`
		}
		if string(v.FixAvailable) == "false" || json.Unmarshal(v.FixAvailable, &fix) == nil && fix.Major {
			continue
		}
		for _, raw := range v.Via {
			var adv struct {
				Name     string `json:"name"`
				URL      string `json:"url"`
				Severity string `json:"severity"`
				Range    string `json:"range"`
			}
			if json.Unmarshal(raw, &adv) != nil || adv.URL == "" || severityRank[adv.Severity] < severityRank[minSeverity] {
				continue
			}
			id := adv.URL[strings.LastIndex(adv.URL, "/")+1:]
			byKey[id+" "+adv.Name] = &Finding{ID: id, Kind: "npm", Dir: dir, Module: adv.Name, Version: adv.Range, Fixed: fix.Version, Severity: adv.Severity}
		}
	}
	return sortedFindings(byKey), nil
}

// parsePnpmAudit reads pnpm audit --json. patched_versions "<0.0.0" means
// there is no fix.
func parsePnpmAudit(data, dir, minSeverity string) ([]Finding, error) {
	var rep struct {
		Advisories map[string]struct {
			Module   string `json:"module_name"`
			Severity string `json:"severity"`
			ID       string `json:"github_advisory_id"`
			Patched  string `json:"patched_versions"`
			Findings []struct {
				Version string `json:"version"`
			} `json:"findings"`
		} `json:"advisories"`
		Error *struct {
			Summary string `json:"summary"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &rep); err != nil {
		return nil, err
	}
	if rep.Error != nil {
		return nil, fmt.Errorf("%s", rep.Error.Summary)
	}
	byKey := map[string]*Finding{}
	for _, a := range rep.Advisories {
		if a.Patched == "<0.0.0" || severityRank[a.Severity] < severityRank[minSeverity] {
			continue
		}
		f := &Finding{ID: a.ID, Kind: "npm", Dir: dir, Module: a.Module, Fixed: a.Patched, Severity: a.Severity}
		if len(a.Findings) > 0 {
			f.Version = a.Findings[0].Version
		}
		byKey[a.ID+" "+a.Module] = f
	}
	return sortedFindings(byKey), nil
}

func sortedFindings(byKey map[string]*Finding) []Finding {
	var out []Finding
	for _, k := range sortedKeys(byKey) {
		out = append(out, *byKey[k])
	}
	return out
}

// securitySteps returns the commands (dir, shell) that apply the fixes. Go
// moves each module to the highest fixed version any finding needs, and the
// standard library through the toolchain line. npm runs the tool's audit
// fix once per lockfile folder.
func securitySteps(u *Unit, fs []Finding) [][2]string {
	goFix := map[string]map[string]string{} // dir -> module -> version
	npmDirs := map[string]bool{}
	for _, f := range fs {
		switch f.Kind {
		case "go":
			if goFix[f.Dir] == nil {
				goFix[f.Dir] = map[string]string{}
			}
			if have := goFix[f.Dir][f.Module]; have == "" || semver.Compare(f.Fixed, have) > 0 {
				goFix[f.Dir][f.Module] = f.Fixed
			}
		case "npm":
			npmDirs[f.Dir] = true
		}
	}
	var steps [][2]string
	for _, dir := range sortedKeys(goFix) {
		for _, mod := range sortedKeys(goFix[dir]) {
			v := goFix[dir][mod]
			if mod == "stdlib" {
				steps = append(steps, [2]string{dir, "go get toolchain@go" + strings.TrimPrefix(v, "v")})
			} else {
				steps = append(steps, [2]string{dir, "go get " + mod + "@" + v})
			}
		}
	}
	for _, dir := range sortedKeys(npmDirs) {
		manager := "npm"
		for _, n := range u.Npm {
			if rel, err := filepath.Rel(u.Project.Dir, n.LockDir); err == nil && (rel == dir || rel == "." && dir == "") {
				manager = n.Manager
			}
		}
		if manager == "pnpm" {
			steps = append(steps, [2]string{dir, "pnpm audit --fix --prod && pnpm install"})
		} else {
			steps = append(steps, [2]string{dir, "npm audit fix --omit=dev"})
		}
	}
	return steps
}

// FindingIDs lists the distinct advisory IDs, sorted.
func FindingIDs(fs []Finding) []string {
	ids := map[string]bool{}
	for _, f := range fs {
		ids[f.ID] = true
	}
	return sortedKeys(ids)
}

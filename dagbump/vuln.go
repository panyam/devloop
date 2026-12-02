package dagbump

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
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
	// Tool is the npm tool that fixes it: npm, pnpm, yarn (v1) or yarn-berry.
	Tool string `yaml:"tool,omitempty" json:"tool,omitempty"`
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
				failed = append(failed, fmt.Sprintf("govulncheck in %s: %s", CompactPath(filepath.Join(u.Project.Dir, m.Dir)), errorLine(err)))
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
					var skipped []string
					fs, skipped, err = parsePnpmAudit(data, rel, opts.MinSeverity)
					for _, sk := range skipped {
						fmt.Fprintf(opts.Out, "%s: %s\n", u.Name, sk)
					}
				}
			case "yarn":
				var data string
				if isYarnBerry(n.LockDir) {
					fmt.Fprintf(opts.Out, "yarn npm audit %s (%s)\n", u.Name, dirOrDot(rel))
					if data, err = runShell(n.LockDir, nil, "yarn npm audit --json --environment production --recursive"); err == nil {
						fs, err = parseYarnBerryAudit(data, rel, opts.MinSeverity)
					}
				} else {
					fmt.Fprintf(opts.Out, "yarn audit %s (%s)\n", u.Name, dirOrDot(rel))
					var skipped []string
					if data, err = runShell(n.LockDir, nil, "yarn audit --json --groups dependencies"); err == nil {
						fs, skipped, err = parseYarnAudit(data, rel, opts.MinSeverity)
					}
					for _, sk := range skipped {
						fmt.Fprintf(opts.Out, "%s: %s\n", u.Name, sk)
					}
				}
			default:
				fmt.Fprintf(opts.Out, "%s: %s audit is not supported; skipped %s\n", u.Name, n.Manager, dirOrDot(rel))
				continue
			}
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s audit in %s: %s", n.Manager, CompactPath(n.LockDir), errorLine(err)))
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
			byKey[id+" "+adv.Name] = &Finding{ID: id, Kind: "npm", Dir: dir, Module: adv.Name, Version: adv.Range, Fixed: fix.Version, Severity: adv.Severity, Tool: "npm"}
		}
	}
	return sortedFindings(byKey), nil
}

// parsePnpmAudit reads pnpm audit --json. patched_versions "<0.0.0" means
// there is no fix. pnpm lists an advisory once per vulnerable range, so one
// ID can name two installed versions; each becomes its own finding. A version
// counts only when patched_versions has a floor in its caret range, since
// the override dagbump writes stays inside that range. The others come back
// as notes.
func parsePnpmAudit(data, dir, minSeverity string) ([]Finding, []string, error) {
	var rep struct {
		Advisories map[string]npmAdvisory `json:"advisories"`
		Error      *struct {
			Summary string `json:"summary"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &rep); err != nil {
		return nil, nil, err
	}
	if rep.Error != nil {
		return nil, nil, fmt.Errorf("%s", rep.Error.Summary)
	}
	byKey := map[string]*Finding{}
	var notes []string
	for _, a := range rep.Advisories {
		if a.Patched == "<0.0.0" || severityRank[a.Severity] < severityRank[minSeverity] {
			continue
		}
		seen := map[string]bool{}
		for _, fd := range a.Findings {
			if seen[fd.Version] {
				continue
			}
			seen[fd.Version] = true
			floor := caretFloor(fd.Version, a.Patched)
			if !floorRe.MatchString(a.Patched) {
				notes = append(notes, fmt.Sprintf("%s in %s %s: the advisory names no fixed version; left for a person", a.ID, a.Module, fd.Version))
				continue
			}
			if floor == "" {
				notes = append(notes, fmt.Sprintf("%s in %s %s: the fix (%s) is not in the same major; left for a person", a.ID, a.Module, fd.Version, a.Patched))
				continue
			}
			byKey[a.ID+" "+a.Module+" "+fd.Version] = &Finding{ID: a.ID, Kind: "npm", Dir: dir, Module: a.Module, Version: fd.Version, Fixed: ">=" + floor, Severity: a.Severity, Tool: "pnpm"}
		}
	}
	sort.Strings(notes)
	return sortedFindings(byKey), notes, nil
}

var floorRe = regexp.MustCompile(`>=\s*v?([0-9][^\s|]*)`)

// caretFloor returns the lowest ">=" floor in patched that is in have's caret
// range (^have), or "" when every fix needs a new major. For 0.x versions
// the minor is the major, as npm's caret reads it.
func caretFloor(have, patched string) string {
	best := ""
	for _, m := range floorRe.FindAllStringSubmatch(patched, -1) {
		if sameCaret(have, m[1]) && (best == "" || semver.Compare("v"+m[1], "v"+best) < 0) {
			best = m[1]
		}
	}
	return best
}

// sameCaret reports whether a and b fall in one npm caret range.
func sameCaret(a, b string) bool {
	va, vb := "v"+a, "v"+b
	if !semver.IsValid(va) || !semver.IsValid(vb) || semver.Major(va) != semver.Major(vb) {
		return false
	}
	return semver.Major(va) != "v0" || semver.MajorMinor(va) == semver.MajorMinor(vb)
}

// caretBase is the lowest version in v's caret range: 3.0.0 for 3.3.8, and
// 0.4.0 for 0.4.2.
func caretBase(v string) string {
	if semver.Major("v"+v) == "v0" {
		return strings.TrimPrefix(semver.MajorMinor("v"+v), "v") + ".0"
	}
	return strings.TrimPrefix(semver.Major("v"+v), "v") + ".0.0"
}

// npmAdvisory is one advisory in the shape pnpm audit and yarn v1 audit share.
type npmAdvisory struct {
	Module   string `json:"module_name"`
	Severity string `json:"severity"`
	ID       string `json:"github_advisory_id"`
	Patched  string `json:"patched_versions"`
	Findings []struct {
		Version string `json:"version"`
	} `json:"findings"`
}

// parseYarnAudit reads yarn v1's audit --json, one JSON object per line.
// yarn v1 cannot move a transitive package without resolutions, so only a
// direct dependency whose fix stays in its major counts. The others come
// back as notes.
func parseYarnAudit(data, dir, minSeverity string) ([]Finding, []string, error) {
	dec := json.NewDecoder(strings.NewReader(data))
	byKey := map[string]*Finding{}
	var notes []string
	for {
		var line struct {
			Type string `json:"type"`
			Data struct {
				Resolution struct {
					Path string `json:"path"`
				} `json:"resolution"`
				Advisory npmAdvisory `json:"advisory"`
			} `json:"data"`
		}
		if err := dec.Decode(&line); err == io.EOF {
			break
		} else if err != nil {
			return nil, nil, err
		}
		a := line.Data.Advisory
		if line.Type != "auditAdvisory" || severityRank[a.Severity] < severityRank[minSeverity] {
			continue
		}
		have := ""
		if len(a.Findings) > 0 {
			have = a.Findings[0].Version
		}
		floor := strings.TrimPrefix(a.Patched, ">=")
		switch {
		case strings.Contains(line.Data.Resolution.Path, ">"):
			notes = append(notes, fmt.Sprintf("%s in %s (through %s) needs resolutions in package.json; yarn v1 cannot move it", a.ID, a.Module, line.Data.Resolution.Path))
		case !sameCaret(have, floor):
			notes = append(notes, fmt.Sprintf("%s in %s %s: the fix (%s) is not in the same major; left for a person", a.ID, a.Module, have, a.Patched))
		default:
			byKey[a.ID+" "+a.Module] = &Finding{ID: a.ID, Kind: "npm", Dir: dir, Module: a.Module, Version: have, Fixed: a.Patched, Severity: a.Severity, Tool: "yarn"}
		}
	}
	return sortedFindings(byKey), notes, nil
}

// parseYarnBerryAudit reads yarn npm audit --json from yarn 2 and later, one
// JSON object per line. It names no fixed version; yarn up -R moves the
// package as far as the declared ranges allow.
func parseYarnBerryAudit(data, dir, minSeverity string) ([]Finding, error) {
	dec := json.NewDecoder(strings.NewReader(data))
	byKey := map[string]*Finding{}
	for {
		var line struct {
			Value    string `json:"value"`
			Children struct {
				URL      string   `json:"URL"`
				Severity string   `json:"Severity"`
				Versions []string `json:"Tree Versions"`
			} `json:"children"`
		}
		if err := dec.Decode(&line); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		c := line.Children
		if c.URL == "" || severityRank[c.Severity] < severityRank[minSeverity] {
			continue
		}
		id := c.URL[strings.LastIndex(c.URL, "/")+1:]
		byKey[id+" "+line.Value] = &Finding{ID: id, Kind: "npm", Dir: dir, Module: line.Value, Version: strings.Join(c.Versions, ","), Severity: c.Severity, Tool: "yarn-berry"}
	}
	return sortedFindings(byKey), nil
}

// isYarnBerry reports whether dir's yarn.lock is yarn 2 or later's format.
func isYarnBerry(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "yarn.lock"))
	return err == nil && strings.Contains(string(data), "__metadata:")
}

// errorLine shortens a scanner error to its first line that says what
// went wrong, for the plan file's not_scanned list. run's errors start with
// the command and its exit status, and govulncheck's add a generic header.
var errorNoise = regexp.MustCompile(`^sh -c .*?: exit status \d+:\s*|^.*loading packages:\s*|^There are errors.*|^For details.*`)

func errorLine(err error) string {
	for _, l := range strings.Split(err.Error(), "\n") {
		l = strings.TrimSpace(errorNoise.ReplaceAllString(strings.TrimSpace(l), ""))
		l = strings.TrimSpace(errorNoise.ReplaceAllString(l, ""))
		if l == "" {
			continue
		}
		if len(l) > 200 {
			l = l[:200] + "..."
		}
		return l
	}
	return err.Error()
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
		tool := ""
		yarnFix := map[string]string{} // package -> lowest fixed version, yarn v1
		var berry []string
		for _, f := range fs {
			if f.Kind != "npm" || f.Dir != dir {
				continue
			}
			tool = f.Tool
			switch f.Tool {
			case "yarn":
				v := strings.TrimPrefix(f.Fixed, ">=")
				if have := yarnFix[f.Module]; have == "" || semver.Compare("v"+v, "v"+have) > 0 {
					yarnFix[f.Module] = v
				}
			case "yarn-berry":
				berry = append(berry, f.Module)
			}
		}
		if tool == "" {
			tool = lockTool(u, dir)
		}
		switch tool {
		case "pnpm":
			// pnpmOverrides has written the fixes into pnpm-workspace.yaml.
			steps = append(steps, [2]string{dir, "pnpm install"})
		case "yarn":
			var specs []string
			for _, mod := range sortedKeys(yarnFix) {
				specs = append(specs, shellQuote(mod+"@^"+yarnFix[mod]))
			}
			steps = append(steps, [2]string{dir, "yarn upgrade " + strings.Join(specs, " ")})
		case "yarn-berry":
			pkgs := map[string]bool{}
			for _, b := range berry {
				pkgs[shellQuote(b)] = true
			}
			steps = append(steps, [2]string{dir, "yarn up -R " + strings.Join(sortedKeys(pkgs), " ")})
		default:
			steps = append(steps, [2]string{dir, "npm audit fix --omit=dev"})
		}
	}
	return steps
}

// lockTool names the npm tool for a plan written before findings named their
// tool: pnpm when the folder's lockfile is pnpm's, npm otherwise.
func lockTool(u *Unit, dir string) string {
	for _, n := range u.Npm {
		if rel, err := filepath.Rel(u.Project.Dir, n.LockDir); err == nil && (rel == dir || rel == "." && dir == "") && n.Manager == "pnpm" {
			return "pnpm"
		}
	}
	return "npm"
}

// pnpmOverrides returns the overrides each pnpm folder needs, as
// dir -> key -> value. A key covers one caret range of one package, from its
// base up to the highest floor any finding in that range needs, so an
// override never moves a version into another major:
// 'nanoid@>=3.0.0 <3.3.18': ^3.3.18.
func pnpmOverrides(u *Unit, fs []Finding) map[string]map[string]string {
	floors := map[string]map[string]string{} // dir -> "module@base" -> floor
	for _, f := range fs {
		if f.Kind != "npm" || (f.Tool != "pnpm" && (f.Tool != "" || lockTool(u, f.Dir) != "pnpm")) {
			continue
		}
		floor := caretFloor(f.Version, f.Fixed)
		if floor == "" {
			continue
		}
		k := f.Module + "@" + caretBase(floor)
		if floors[f.Dir] == nil {
			floors[f.Dir] = map[string]string{}
		}
		if have := floors[f.Dir][k]; have == "" || semver.Compare("v"+floor, "v"+have) > 0 {
			floors[f.Dir][k] = floor
		}
	}
	out := map[string]map[string]string{}
	for dir, m := range floors {
		out[dir] = map[string]string{}
		for k, floor := range m {
			out[dir][k[:strings.LastIndex(k, "@")]+"@>="+k[strings.LastIndex(k, "@")+1:]+" <"+floor] = "^" + floor
		}
	}
	return out
}

var overridesKeyRe = regexp.MustCompile(`(?m)^overrides:[ \t]*\n`)

// writePnpmOverrides sets each override in lockDir/pnpm-workspace.yaml,
// creating the file or its overrides block when missing. An entry with the
// same key gets the new value; other entries stay. pnpm 10 and later read
// overrides from this file.
func writePnpmOverrides(lockDir string, set map[string]string) (string, error) {
	file := filepath.Join(lockDir, "pnpm-workspace.yaml")
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	loc := overridesKeyRe.FindStringIndex(text)
	if loc == nil {
		if text != "" {
			text += "\n"
		}
		text += "overrides:\n"
		loc = []int{len(text) - len("overrides:\n"), len(text)}
	}
	indent := "  "
	if im := regexp.MustCompile(`^([ \t]+)\S`).FindStringSubmatch(text[loc[1]:]); im != nil {
		indent = im[1]
	}
	keys := sortedKeys(set)
	for i := len(keys) - 1; i >= 0; i-- { // each new entry goes first, so go backwards
		key := keys[i]
		line := indent + "'" + key + "': " + set[key] + "\n"
		entryRe := regexp.MustCompile(`(?m)^[ \t]+['"]?` + regexp.QuoteMeta(key) + `['"]?:.*\n`)
		if m := entryRe.FindStringIndex(text[loc[1]:]); m != nil {
			text = text[:loc[1]+m[0]] + line + text[loc[1]+m[1]:]
		} else {
			text = text[:loc[1]] + line + text[loc[1]:]
		}
	}
	return file, os.WriteFile(file, []byte(text), 0o644)
}

// pnpmMajor returns the major version of the pnpm that runs in dir.
func pnpmMajor(dir string) (int, error) {
	out, err := runShell(dir, nil, "pnpm --version")
	if err != nil {
		return 0, err
	}
	v := strings.TrimSpace(out)
	var major int
	if _, err := fmt.Sscanf(v, "%d.", &major); err != nil {
		return 0, fmt.Errorf("pnpm --version printed %q", v)
	}
	return major, nil
}

// FindingIDs lists the distinct advisory IDs, sorted.
func FindingIDs(fs []Finding) []string {
	ids := map[string]bool{}
	for _, f := range fs {
		ids[f.ID] = true
	}
	return sortedKeys(ids)
}

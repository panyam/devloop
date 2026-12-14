// Command ciaffected prints the CI groups and Go packages a change needs, from the repo's
// ci/affected.yaml. See README.md beside this file.
//
//	go run github.com/panyam/devloop/cmd/ciaffected@<version> --base origin/main
//	go run github.com/panyam/devloop/cmd/ciaffected@<version> replay --fixture ci/affected_replay.json
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/panyam/devloop/ciaffected"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	replay := len(args) > 0 && args[0] == "replay"
	if replay {
		args = args[1:]
	}
	fs := flag.NewFlagSet("ciaffected", flag.ContinueOnError)
	fs.SetOutput(stderr)
	config := fs.String("config", "ci/affected.yaml", "the repo's map, relative to the repo root")
	base := fs.String("base", "", "diff base: the changed files are git diff --name-only <base>...HEAD")
	files := fs.String("files", "", "- to read the changed files from stdin, one per line")
	ghOut := fs.String("github-output", "", "append <group>=true|false lines here, as $GITHUB_OUTPUT")
	all := fs.Bool("all", false, "select everything, as a batch or default-branch run does")
	fixture := fs.String("fixture", "", "replay: the fixture of past failures")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root := repoRoot()
	cfgPath := *config
	if !filepath.IsAbs(cfgPath) {
		cfgPath = filepath.Join(root, cfgPath)
	}
	cfg, err := ciaffected.LoadConfig(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "ciaffected: %s: %v\n", *config, err)
		return 2
	}
	if replay {
		return runReplay(cfg, root, *fixture, stdout, stderr)
	}

	var sel *ciaffected.Selection
	switch {
	case *all:
		sel = ciaffected.Everything(cfg, "--all")
	default:
		changed, err := changedFiles(root, *base, *files, stdin)
		if err != nil {
			sel = ciaffected.Everything(cfg, "couldn't list the changed files: "+err.Error())
			break
		}
		g, err := ciaffected.LoadGraph(root, cfg.GoModules)
		if err != nil {
			sel = ciaffected.Everything(cfg, "couldn't map the Go packages: "+err.Error())
			break
		}
		sel = ciaffected.Select(cfg, g, changed)
	}
	print(stdout, cfg, sel)
	if *ghOut != "" {
		if err := writeOutputs(*ghOut, cfg, sel); err != nil {
			fmt.Fprintf(stderr, "ciaffected: %v\n", err)
			return 2
		}
	}
	return 0
}

func repoRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	return strings.TrimSpace(string(out))
}

func changedFiles(root, base, files string, stdin io.Reader) ([]string, error) {
	if files == "-" {
		return readLines(stdin), nil
	}
	if base == "" {
		return nil, fmt.Errorf("give --base, --files - or --all")
	}
	cmd := exec.Command("git", "diff", "--name-only", base+"...HEAD")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git diff %s...HEAD: %v: %s", base, err, strings.TrimSpace(string(out)))
	}
	return readLines(strings.NewReader(string(out))), nil
}

func readLines(r io.Reader) []string {
	var out []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func print(w io.Writer, cfg *ciaffected.Config, sel *ciaffected.Selection) {
	if sel.All {
		fmt.Fprintf(w, "everything: %s\n", sel.Why)
	}
	width := 8
	for _, r := range sel.Groups {
		width = max(width, len(r.Name)+2)
	}
	for _, m := range cfg.GoModules {
		width = max(width, len(outputName(m))+2)
	}
	for _, r := range sel.Groups {
		fmt.Fprintf(w, "%-*s%-7v%s\n", width, r.Name, r.Selected, r.Why)
	}
	for _, m := range cfg.GoModules {
		fmt.Fprintf(w, "%-*s%s\n", width, outputName(m), strings.Join(sel.ModulePkgs(m), " "))
	}
	if !sel.All {
		for _, p := range sel.Pkgs {
			fmt.Fprintf(w, "  %s: %s\n", p, sel.PkgWhy[p])
		}
	}
}

// outputName is go_pkgs for the root module and go_pkgs_<folder> for another, with every
// character an output name can't hold as _.
func outputName(module string) string {
	if module == "." {
		return "go_pkgs"
	}
	return "go_pkgs_" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, module)
}

func writeOutputs(path string, cfg *ciaffected.Config, sel *ciaffected.Selection) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintf(f, "all=%v\n", sel.All)
	for _, r := range sel.Groups {
		fmt.Fprintf(f, "%s=%v\n", r.Name, r.Selected)
	}
	for _, m := range cfg.GoModules {
		fmt.Fprintf(f, "%s=%s\n", outputName(m), strings.Join(sel.ModulePkgs(m), " "))
	}
	return nil
}

// fixtureEntry is one past PR run that failed. See README.md.
type fixtureEntry struct {
	PR     int      `json:"pr"`
	Run    int64    `json:"run"`
	Files  []string `json:"files"`
	Failed []string `json:"failed"`
}

func runReplay(cfg *ciaffected.Config, root, fixture string, stdout, stderr io.Writer) int {
	if fixture == "" {
		fmt.Fprintln(stderr, "ciaffected replay: give --fixture")
		return 2
	}
	b, err := os.ReadFile(filepath.Join(root, fixture))
	if err != nil {
		b, err = os.ReadFile(fixture)
	}
	if err != nil {
		fmt.Fprintf(stderr, "ciaffected replay: %v\n", err)
		return 2
	}
	var entries []fixtureEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		fmt.Fprintf(stderr, "ciaffected replay: %s: %v\n", fixture, err)
		return 2
	}
	g, err := ciaffected.LoadGraph(root, cfg.GoModules)
	if err != nil {
		fmt.Fprintf(stderr, "ciaffected replay: %v\n", err)
		return 2
	}
	misses, narrowed := 0, 0
	for _, e := range entries {
		sel := ciaffected.Select(cfg, g, e.Files)
		if !sel.All {
			narrowed++
		}
		for _, grp := range e.Failed {
			if !sel.Selected(grp) {
				misses++
				fmt.Fprintf(stdout, "MISS #%d (run %d): %s failed, and the map doesn't select it for %d changed files\n", e.PR, e.Run, grp, len(e.Files))
			}
		}
	}
	fmt.Fprintf(stdout, "replay: %d runs, %d narrowed below everything, %d missed groups\n", len(entries), narrowed, misses)
	if misses > 0 {
		return 1
	}
	return 0
}

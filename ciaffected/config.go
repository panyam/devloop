// Package ciaffected picks the CI groups and Go packages a change needs (panyam/agni#2544). The
// repo declares its groups and their inputs in ci/affected.yaml. A PR run tests only what its
// changed files reach; a batch or a default-branch run selects everything.
package ciaffected

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is a repo's ci/affected.yaml.
type Config struct {
	// GoModules are the Go modules whose packages are mapped, as folders relative to the repo root.
	GoModules []string `yaml:"go_modules"`
	// Everything holds globs. A changed file matching one selects every group.
	Everything []string `yaml:"everything"`
	// Ignore holds globs for files no group needs.
	Ignore []string `yaml:"ignore"`
	// Groups in the order the file declares them, which is the order output lists them.
	Groups []Group `yaml:"-"`
}

// Group is one CI group, such as a job's make ci-<group>.
type Group struct {
	Name string `yaml:"-"`
	// Always selects the group on every run.
	Always bool `yaml:"always"`
	// Paths holds globs. A changed file matching one selects the group.
	Paths []string `yaml:"paths"`
	// Go holds package patterns relative to the repo root, such as ./core/param or ./cmd/...
	// An affected package matching one selects the group.
	Go []string `yaml:"go"`
}

// LoadConfig reads and checks a config file.
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseConfig(b)
}

// ParseConfig parses a config, keeping the groups in the order the file declares them.
func ParseConfig(b []byte) (*Config, error) {
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	var raw struct {
		Groups yaml.Node `yaml:"groups"`
	}
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	if raw.Groups.Kind != yaml.MappingNode || len(raw.Groups.Content) == 0 {
		return nil, fmt.Errorf("groups: want a mapping of group names")
	}
	for i := 0; i+1 < len(raw.Groups.Content); i += 2 {
		var g Group
		if err := raw.Groups.Content[i+1].Decode(&g); err != nil {
			return nil, fmt.Errorf("group %s: %w", raw.Groups.Content[i].Value, err)
		}
		g.Name = raw.Groups.Content[i].Value
		c.Groups = append(c.Groups, g)
	}
	if len(c.GoModules) == 0 {
		c.GoModules = []string{"."}
	}
	for _, globs := range [][]string{c.Everything, c.Ignore} {
		for _, p := range globs {
			if _, err := globRegexp(p); err != nil {
				return nil, err
			}
		}
	}
	for _, g := range c.Groups {
		for _, p := range g.Paths {
			if _, err := globRegexp(p); err != nil {
				return nil, fmt.Errorf("group %s: %w", g.Name, err)
			}
		}
	}
	return &c, nil
}

// globRegexp turns a glob on slash-separated paths into a regexp. `**` matches across folders,
// `*` and `?` within one.
func globRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; {
		case c == '*' && i+1 < len(glob) && glob[i+1] == '*':
			i++
			if i+1 < len(glob) && glob[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?")
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("glob %q: %w", glob, err)
	}
	return re, nil
}

// matchGlob reports whether path matches glob. A glob that doesn't compile matches nothing;
// ParseConfig has already refused it.
func matchGlob(glob, path string) bool {
	re, err := globRegexp(glob)
	return err == nil && re.MatchString(path)
}

func firstMatch(globs []string, path string) (string, bool) {
	for _, g := range globs {
		if matchGlob(g, path) {
			return g, true
		}
	}
	return "", false
}

// matchPkg reports whether a package, as ./dir from the repo root, matches a pattern such as
// ./core/param, ./cmd/... or ./... .
func matchPkg(pattern, pkg string) bool {
	if base, ok := strings.CutSuffix(pattern, "/..."); ok {
		return base == "." || pkg == base || strings.HasPrefix(pkg, base+"/")
	}
	return pattern == pkg
}

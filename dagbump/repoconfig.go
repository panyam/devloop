package dagbump

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// RepoConfigFile is the per-repo release config, at the repo root.
const RepoConfigFile = ".dagbump.yaml"

// RepoConfig describes how one repo releases. A repo with one version line
// puts the unit fields at the top level; a repo with several lists them
// under units. The first unit is the main unit: it carries the root tag and
// takes every module and package no other unit claims.
type RepoConfig struct {
	// Extends lists preset files merged under this one, in order. A
	// relative path is relative to the file that names it.
	Extends    []string `yaml:"extends,omitempty"`
	UnitConfig `yaml:",inline"`
	// Kind is lib or app for the whole repo; empty means auto.
	Kind string `yaml:"kind,omitempty"`
	// Tools names this repo's tools, overriding detection and the manifest.
	Tools         ToolsConfig   `yaml:"tools,omitempty"`
	IgnoreCommits []string      `yaml:"ignore_commits,omitempty"`
	Units         []*UnitConfig `yaml:"units,omitempty"`

	// IgnorePaths adds to the manifest's ignore_paths for this repo.
	IgnorePaths []string `yaml:"ignore_paths,omitempty"`
	// PR sends this repo's updates and releases through a pull request
	// that merges once its checks pass, as if every run passed --pr.
	PR bool `yaml:"pr,omitempty"`
	// PRTimeout bounds the wait for a PR's checks. Zero means 30m.
	PRTimeout time.Duration `yaml:"pr_timeout,omitempty"`
	// NpmDevDeps says whether a release of a package this repo lists in
	// devDependencies pulls the repo into a plan. Unset means true for an
	// app, since a bundler builds devDependencies into it, and false for a
	// lib, whose users never install them.
	NpmDevDeps *bool `yaml:"npm_dev_deps,omitempty"`
	// Signing signs the tags and commits dagbump makes in this repo, with
	// the key and format in the user's git config (gpg, ssh or gitsign).
	Signing SigningConfig `yaml:"signing,omitempty"`

	presets []Preset
}

// Preset is one file that extends pulled in, with a hash of its contents
// at load time. apply compares the hashes with the plan's.
type Preset struct {
	Path string
	Hash string
}

// Presets returns every preset the config extends, nested ones included,
// in the order they were read.
func (c *RepoConfig) Presets() []Preset { return c.presets }

// maxExtendsDepth bounds a chain of presets extending presets.
const maxExtendsDepth = 5

// UnitConfig is one version line: the modules and packages tagged together.
type UnitConfig struct {
	Name string `yaml:"name,omitempty"`
	// Versioning is lockstep (every module tagged at every release) or
	// changed (one version counter, only changed modules and their in-unit
	// dependents tagged).
	Versioning string `yaml:"versioning,omitempty"`
	// Modules are the go.mod folders tagged with the unit ("." is the root).
	// Globs: * matches one path segment, ** any number. Default: every
	// module that has a tag of its own.
	Modules PathList `yaml:"modules,omitempty"`
	// Follow are untagged go.mod folders (examples, docs sites) whose pins
	// on the unit's modules move with each release. Default for the main
	// unit: every module nobody else claims.
	Follow []string `yaml:"follow,omitempty"`
	// PinFollowers says which pins a follower moves at a release: root
	// (default; only its require of the root module), all (every module
	// being tagged) or none. Requires at the v0.0.0 placeholder never move.
	PinFollowers string `yaml:"pin_followers,omitempty"`
	// Npm are package.json folders whose version is the unit's version.
	// Default for the main unit: every non-private package.json; [] for none.
	Npm PathList `yaml:"npm,omitempty"`
	// VersionFiles hold the bare version string. Default: VERSION if tracked.
	// file.json:dotted.key sets that string inside a JSON file instead, and
	// {file, match} sets the capture group of every match of a regex.
	VersionFiles []VersionFile `yaml:"version_files,omitempty"`
	// StripReplaces drops in-repo replace directives from the tagged
	// modules in the tagged commit, and restores them in the next commit,
	// so `go install pkg@V` works.
	StripReplaces bool          `yaml:"strip_replaces,omitempty"`
	Publish       PublishConfig `yaml:"publish,omitempty"`
	Notes         NotesConfig   `yaml:"notes,omitempty"`
	Hooks         HooksConfig   `yaml:"hooks,omitempty"`
	// Check runs after a dependency update instead of `go build ./...`.
	Check string `yaml:"check,omitempty"`
	// Vet says how go vet gates a dependency update: baseline (default;
	// only findings the update adds fail it), strict (any finding fails
	// it) or off.
	Vet string `yaml:"vet,omitempty"`
}

// PublishConfig says how releases reach their registries.
type PublishConfig struct {
	// Npm is direct (dagbump runs npm publish), ci (a workflow publishes on
	// the tag; dependents wait for npm to show it) or none.
	Npm           string `yaml:"npm,omitempty"`
	GitHubRelease *bool  `yaml:"github_release,omitempty"`
	// NpmProvenance adds --provenance to a direct npm publish. npm accepts
	// it only from a CI run with OIDC, such as GitHub Actions.
	NpmProvenance bool `yaml:"npm_provenance,omitempty"`
}

// SigningConfig picks which of dagbump's git objects get signed.
type SigningConfig struct {
	Tags    bool `yaml:"tags,omitempty"`
	Commits bool `yaml:"commits,omitempty"`
}

// NotesConfig says where release notes land in the repo. Empty fields are
// auto: CHANGELOG.md when the repo has one, docs/releases/{V}.md when the
// repo has a docs/releases folder. "none" turns a target off.
type NotesConfig struct {
	Changelog string `yaml:"changelog,omitempty"`
	File      string `yaml:"file,omitempty"`
}

// HooksConfig are shell commands run in the repo root with V and NOTES set.
type HooksConfig struct {
	PreTag      []string `yaml:"pre_tag,omitempty"`
	PostTag     []string `yaml:"post_tag,omitempty"`
	PostRelease []string `yaml:"post_release,omitempty"`
}

// PathList is a list of folder globs where an empty list ([]) means "none"
// and a missing one means "the default".
type PathList []string

// IsZero lets yaml omit only a missing list, so [] survives a round trip.
func (l PathList) IsZero() bool { return l == nil }

// AllUnits returns the units, the top-level one when units is empty.
func (c *RepoConfig) AllUnits() []*UnitConfig {
	if len(c.Units) > 0 {
		return c.Units
	}
	return []*UnitConfig{&c.UnitConfig}
}

// LoadRepoConfig reads dir/.dagbump.yaml. It returns nil, nil when there is none.
func LoadRepoConfig(dir string) (*RepoConfig, error) {
	data, err := os.ReadFile(filepath.Join(dir, RepoConfigFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c := &RepoConfig{}
	node, err := loadConfigNode(filepath.Join(dir, RepoConfigFile), data, nil, &c.presets)
	if err != nil {
		return nil, err
	}
	if err := node.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", RepoConfigFile, err)
	}
	if err := c.validate(RepoConfigFile); err != nil {
		return nil, err
	}
	return c, nil
}

// validate checks field values, naming the file they came from.
func (c *RepoConfig) validate(name string) error {
	if len(c.Units) > 0 && (len(c.Modules) > 0 || len(c.Npm) > 0) {
		return fmt.Errorf("%s: put modules and npm either at the top level or under units, not both", name)
	}
	if err := c.Tools.validate(name); err != nil {
		return err
	}
	if err := validateIgnorePaths(c.IgnorePaths); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	for _, u := range c.AllUnits() {
		switch u.Versioning {
		case "", "lockstep", "changed":
		default:
			return fmt.Errorf("%s: versioning %q must be lockstep or changed", name, u.Versioning)
		}
		switch u.PinFollowers {
		case "", "root", "all", "none":
		default:
			return fmt.Errorf("%s: pin_followers %q must be root, all or none", name, u.PinFollowers)
		}
		for _, f := range u.VersionFiles {
			if err := f.validate(); err != nil {
				return fmt.Errorf("%s: version_files: %w", name, err)
			}
		}
		switch u.Publish.Npm {
		case "", "direct", "ci", "none":
		default:
			return fmt.Errorf("%s: publish.npm %q must be direct, ci or none", name, u.Publish.Npm)
		}
		switch u.Vet {
		case "", "baseline", "strict", "off":
		default:
			return fmt.Errorf("%s: vet %q must be baseline, strict or off", name, u.Vet)
		}
	}
	return nil
}

// loadConfigNode parses one config file and merges it over the presets
// it extends. chain holds the files that led here, for cycle and depth
// checks; presets collects every preset read.
func loadConfigNode(path string, data []byte, chain []string, presets *[]Preset) (*yaml.Node, error) {
	name := RepoConfigFile
	if len(chain) > 0 {
		name = CompactPath(path)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if len(doc.Content) > 0 {
		root = doc.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: want a mapping of config fields", name)
	}
	var own RepoConfig
	if err := root.Decode(&own); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := own.validate(name); err != nil {
		return nil, err
	}
	merged := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, e := range own.Extends {
		if len(chain) >= maxExtendsDepth {
			return nil, fmt.Errorf("%s: extends goes deeper than %d presets", name, maxExtendsDepth)
		}
		p := ExpandPath(e)
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(path), p)
		}
		for _, prev := range append(chain, path) {
			if prev == p {
				return nil, fmt.Errorf("%s: extends %s makes a cycle", name, CompactPath(p))
			}
		}
		d, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("%s: extends %s: %w", name, e, err)
		}
		sum := sha256.Sum256(d)
		*presets = append(*presets, Preset{Path: p, Hash: hex.EncodeToString(sum[:6])})
		base, err := loadConfigNode(p, d, append(append([]string{}, chain...), path), presets)
		if err != nil {
			return nil, err
		}
		merged = mergeNodes(merged, base)
	}
	if len(chain) > 0 {
		root = withoutKey(root, "extends")
	}
	return mergeNodes(merged, root), nil
}

// mergeNodes lays mapping src over mapping dst: a key in both whose values
// are both mappings merges key by key; any other key in src replaces dst's.
func mergeNodes(dst, src *yaml.Node) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: append([]*yaml.Node{}, dst.Content...)}
	for i := 0; i+1 < len(src.Content); i += 2 {
		k, v := src.Content[i], src.Content[i+1]
		found := false
		for j := 0; j+1 < len(out.Content); j += 2 {
			if out.Content[j].Value != k.Value {
				continue
			}
			if old := out.Content[j+1]; old.Kind == yaml.MappingNode && v.Kind == yaml.MappingNode {
				v = mergeNodes(old, v)
			}
			out.Content[j+1] = v
			found = true
			break
		}
		if !found {
			out.Content = append(out.Content, k, v)
		}
	}
	return out
}

func withoutKey(m *yaml.Node, key string) *yaml.Node {
	out := &yaml.Node{Kind: m.Kind, Tag: m.Tag}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != key {
			out.Content = append(out.Content, m.Content[i], m.Content[i+1])
		}
	}
	return out
}

// VersionFile is one version_files entry. In YAML it is either a string
// (File alone: a plain file, or file.json:dotted.key) or a mapping
// {file, match}. Match is an RE2 regex with exactly one capture group, and
// a release replaces that group in every match with the new version.
type VersionFile struct {
	File  string `yaml:"file"`
	Match string `yaml:"match,omitempty"`
}

// UnmarshalYAML accepts the string form and the {file, match} mapping,
// and rejects mapping keys other than those two.
func (f *VersionFile) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&f.File)
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: a version_files entry is a string or {file, match}", n.Line)
	}
	for i := 0; i < len(n.Content); i += 2 {
		switch k := n.Content[i].Value; k {
		case "file", "match":
		default:
			return fmt.Errorf("line %d: version_files entry has unknown key %q (want file and match)", n.Content[i].Line, k)
		}
	}
	type plain VersionFile
	return n.Decode((*plain)(f))
}

// MarshalYAML writes an entry without Match as a plain string, so configs
// written before the mapping form round-trip unchanged.
func (f VersionFile) MarshalYAML() (any, error) {
	if f.Match == "" {
		return f.File, nil
	}
	type plain VersionFile
	return plain(f), nil
}

func (f VersionFile) validate() error {
	if f.File == "" {
		return fmt.Errorf("an entry with match `%s` needs a file", f.Match)
	}
	if f.Match == "" {
		return nil
	}
	re, err := regexp.Compile(f.Match)
	if err != nil {
		return fmt.Errorf("%s: match `%s` does not compile: %w", f.File, f.Match, err)
	}
	if re.NumSubexp() != 1 {
		return fmt.Errorf("%s: match `%s` has %d capture groups, want one capture group around the version", f.File, f.Match, re.NumSubexp())
	}
	return nil
}

// Marshal renders the config as YAML.
func (c *RepoConfig) Marshal() ([]byte, error) {
	data, err := yaml.Marshal(c)
	if err != nil {
		return nil, err
	}
	header := "# dagbump release config: `dagbump release` reads this instead of Make targets.\n" +
		"# Fields: https://github.com/panyam/devloop/tree/main/cmd/dagbump#per-repo-config\n"
	return append([]byte(header), data...), nil
}

// globMatch matches a module folder ("" for the root) against a pattern
// where "." is the root, * is one segment and ** is any number.
func globMatch(pattern, dir string) bool {
	pattern = strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/")
	if pattern == "." || pattern == "" {
		return dir == ""
	}
	q := regexp.QuoteMeta(pattern)
	q = strings.ReplaceAll(q, `\*\*`, "\x00")
	q = strings.ReplaceAll(q, `\*`, `[^/]*`)
	q = strings.ReplaceAll(q, "\x00", `.*`)
	ok, _ := regexp.MatchString("^"+q+"$", dir)
	return ok
}

func matchAny(patterns []string, dir string) bool {
	for _, p := range patterns {
		if globMatch(p, dir) {
			return true
		}
	}
	return false
}

// validateIgnorePaths rejects ignore_paths entries git would read as
// something other than a glob under the repo root.
func validateIgnorePaths(globs []string) error {
	for _, g := range globs {
		switch {
		case strings.TrimSpace(g) == "":
			return fmt.Errorf("ignore_paths: an entry is empty")
		case strings.HasPrefix(g, "/"), strings.HasPrefix(g, ":"), strings.HasPrefix(g, "~"):
			return fmt.Errorf("ignore_paths: %q must be a glob relative to the repo root", g)
		}
		if _, err := path.Match(g, ""); err != nil {
			return fmt.Errorf("ignore_paths: %q: %w", g, err)
		}
	}
	return nil
}

// Package graphview draws dagbump's graph: one view per unit, a layout in release waves, and
// the SVG and HTML page that dagbump list --html writes and devci serves at /tree.
package graphview

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/panyam/devloop/dagbump"
)

type UnitView struct {
	Name       string           `json:"name"`
	Project    string           `json:"project"`
	Path       string           `json:"path"`
	Remote     string           `json:"remote"`
	Kind       string           `json:"kind"`
	Versioning string           `json:"versioning"`
	Config     bool             `json:"has_config"`
	Version    string           `json:"version"`
	Modules    []string         `json:"tagged_modules"`
	Npm        []string         `json:"npm_packages"`
	NpmTools   []string         `json:"npm_tools,omitempty"`
	Unreleased []dagbump.Commit `json:"unreleased"`
	Lagging    []EdgeView       `json:"lagging"`
	DependsOn  []string         `json:"depends_on"`
	Warnings   []string         `json:"warnings"`
	Error      string           `json:"error,omitempty"`
	Presets    []string         `json:"presets,omitempty"`
}

type EdgeView struct {
	To         string `json:"to"`
	Kind       string `json:"kind"`
	Module     string `json:"module"`
	In         string `json:"in"`
	Required   string `json:"required"`
	Latest     string `json:"latest"`
	Lagging    bool   `json:"lagging"`
	Propagates bool   `json:"propagates"`
}

func ViewEdge(e *dagbump.Edge) EdgeView {
	in := e.FromDir
	switch e.Kind {
	case "go":
		in = filepath.Join(e.FromDir, "go.mod")
	case "npm":
		in = filepath.Join(e.FromDir, "package.json")
	}
	return EdgeView{To: e.To.Name, Kind: e.Kind, Module: e.Module, In: in, Required: e.Required,
		Latest: e.Latest, Lagging: e.Lagging, Propagates: e.Propagates}
}

func ViewUnit(g *dagbump.Graph, u *dagbump.Unit) UnitView {
	p := u.Project
	v := UnitView{Name: u.Name, Project: p.Name, Path: dagbump.CompactPath(p.Dir), Remote: p.Remote, Kind: u.Kind(),
		Versioning: "lockstep", Config: p.HasConfig, Version: u.Version, Unreleased: u.Unreleased,
		Warnings: p.Warnings, DependsOn: g.DependsOn(u)}
	if !u.Lockstep() {
		v.Versioning = "changed"
	}
	for _, m := range u.Modules {
		v.Modules = append(v.Modules, dot(m.Dir))
	}
	for _, n := range u.PublicNpm() {
		v.Npm = append(v.Npm, n.Name)
	}
	if p.LoadErr != nil {
		v.Error = p.LoadErr.Error()
	}
	if p.Config != nil {
		for _, ps := range p.Config.Presets() {
			v.Presets = append(v.Presets, dagbump.CompactPath(ps.Path))
		}
	}
	v.Lagging = []EdgeView{}
	for _, e := range g.LaggingDeps(u, false) {
		v.Lagging = append(v.Lagging, ViewEdge(e))
	}
	v.Warnings = append([]string{}, v.Warnings...)
	v.Unreleased = append([]dagbump.Commit{}, v.Unreleased...)
	v.DependsOn = append([]string{}, v.DependsOn...)
	for _, n := range u.Npm {
		v.NpmTools = append(v.NpmTools, fmt.Sprintf("%s: %s (%s)", filepath.Join(n.Dir, "package.json"), n.Manager, n.ManagerFrom))
	}
	return v
}

func dot(d string) string {
	if d == "" {
		return "."
	}
	return d
}

const (
	nodeW   = 190
	nodeH   = 46
	colGap  = 80
	rowGap  = 16
	marginX = 24
	marginY = 40
)

type Node struct {
	Name       string `json:"name"`
	Wave       int    `json:"wave"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Kind       string `json:"kind"`
	Version    string `json:"version"`
	Unreleased int    `json:"unreleased"`
	Lagging    int    `json:"lagging"`
	Warnings   int    `json:"warnings"`
	Error      bool   `json:"error"`
}

type Edge struct {
	From       string `json:"from"` // the dependent
	To         string `json:"to"`   // the dependency
	Lagging    bool   `json:"lagging"`
	Propagates bool   `json:"propagates"`
	Detail     string `json:"detail"`
	path       string
}

type Layout struct {
	Nodes  []*Node `json:"nodes"`
	Edges  []*Edge `json:"edges"`
	Waves  int     `json:"waves"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
}

// NewLayout places the units that have edges in columns, one per release
// wave, and orders each column by the mean row of its neighbours to cut
// down on crossings.
func NewLayout(g *dagbump.Graph, views map[string]UnitView) (*Layout, error) {
	set := map[*dagbump.Unit]bool{}
	for _, e := range g.Edges {
		if e.From != e.To {
			set[e.From], set[e.To] = true, true
		}
	}
	waves, err := g.Waves(set)
	if err != nil {
		return nil, err
	}

	type key struct{ from, to string }
	merged := map[key]*Edge{}
	var edges []*Edge
	for _, e := range g.Edges {
		if e.From == e.To {
			continue
		}
		k := key{e.From.Name, e.To.Name}
		le := merged[k]
		if le == nil {
			le = &Edge{From: e.From.Name, To: e.To.Name}
			merged[k] = le
			edges = append(edges, le)
		}
		le.Lagging = le.Lagging || e.Lagging
		le.Propagates = le.Propagates || e.Propagates
		d := fmt.Sprintf("%s %s requires %s", e.Kind, e.Module, dash(e.Required))
		if e.Lagging {
			d += ", latest " + dash(e.Latest)
		}
		if le.Detail == "" {
			le.Detail = d
		} else if !strings.Contains(le.Detail, d) {
			le.Detail += "\n" + d
		}
	}

	cols := make([][]string, len(waves))
	waveOf := map[string]int{}
	for i, w := range waves {
		for _, u := range w {
			cols[i] = append(cols[i], u.Name)
			waveOf[u.Name] = i
		}
	}
	nbrs := map[string][]string{}
	for _, e := range edges {
		nbrs[e.From] = append(nbrs[e.From], e.To)
		nbrs[e.To] = append(nbrs[e.To], e.From)
	}
	rowOf := func() map[string]float64 {
		m := map[string]float64{}
		for _, col := range cols {
			for r, n := range col {
				m[n] = float64(r)
			}
		}
		return m
	}
	sweep := func(i, ref int) {
		pos := rowOf()
		bary := map[string]float64{}
		for _, n := range cols[i] {
			sum, cnt := 0.0, 0
			for _, m := range nbrs[n] {
				if waveOf[m] == ref || (ref < i && waveOf[m] < i) || (ref > i && waveOf[m] > i) {
					sum += pos[m]
					cnt++
				}
			}
			if cnt > 0 {
				bary[n] = sum / float64(cnt)
			} else {
				bary[n] = pos[n]
			}
		}
		sort.SliceStable(cols[i], func(a, b int) bool { return bary[cols[i][a]] < bary[cols[i][b]] })
	}
	for pass := 0; pass < 4; pass++ {
		for i := 1; i < len(cols); i++ {
			sweep(i, i-1)
		}
		for i := len(cols) - 2; i >= 0; i-- {
			sweep(i, i+1)
		}
	}

	l := &Layout{Waves: len(waves)}
	maxRows := 0
	for _, col := range cols {
		maxRows = max(maxRows, len(col))
	}
	colH := func(n int) int { return n*nodeH + (n-1)*rowGap }
	l.Height = marginY*2 + colH(maxRows)
	l.Width = marginX*2 + len(cols)*nodeW + (len(cols)-1)*colGap
	nodes := map[string]*Node{}
	for i, col := range cols {
		top := marginY + (colH(maxRows)-colH(len(col)))/2
		for r, name := range col {
			v := views[name]
			n := &Node{Name: name, Wave: i + 1, X: marginX + i*(nodeW+colGap), Y: top + r*(nodeH+rowGap),
				Kind: v.Kind, Version: v.Version, Unreleased: len(v.Unreleased), Lagging: len(v.Lagging),
				Warnings: len(v.Warnings), Error: v.Error != ""}
			nodes[name] = n
			l.Nodes = append(l.Nodes, n)
		}
	}
	for _, e := range edges {
		a, b := nodes[e.To], nodes[e.From]
		x1, y1 := a.X+nodeW, a.Y+nodeH/2
		x2, y2 := b.X, b.Y+nodeH/2
		dx := max(40, (x2-x1)/2)
		e.path = fmt.Sprintf("M%d,%d C%d,%d %d,%d %d,%d", x1, y1, x1+dx, y1, x2-dx, y2, x2-6, y2)
	}
	// Draw lagging and propagating edges last so they sit on top.
	sort.SliceStable(edges, func(i, j int) bool {
		rank := func(e *Edge) int {
			if e.Lagging {
				return 2
			}
			if e.Propagates {
				return 1
			}
			return 0
		}
		return rank(edges[i]) < rank(edges[j])
	})
	l.Edges = edges
	return l, nil
}

const svgStyle = `
  .dg { font: 12px ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif; }
  .dg .bg { fill: #ffffff; }
  .dg .wave { fill: #6b7280; font-size: 11px; letter-spacing: .06em; }
  .dg .edge { fill: none; stroke: #9ca3af; stroke-width: 1.2; opacity: .45; }
  .dg .edge.weak { stroke-dasharray: 4 3; opacity: .3; }
  .dg .edge.lag { stroke: #dc2626; opacity: .4; }
  .dg .node rect.box { fill: #f9fafb; stroke: #9ca3af; stroke-width: 1.2; }
  .dg .node.app rect.box { stroke-dasharray: 5 3; }
  .dg .node.lagging rect.box { stroke: #d97706; stroke-width: 2; fill: #fffbeb; }
  .dg .node.error rect.box { stroke: #dc2626; stroke-width: 2; fill: #fef2f2; }
  .dg .node .name { font-weight: 600; fill: #111827; }
  .dg .node .meta { fill: #4b5563; font-size: 11px; }
  .dg .node .meta .lag { fill: #b45309; }
  .dg .node .meta .unrel { fill: #1d4ed8; }
  .dg .node .meta .warn { fill: #6b7280; }
  .dg marker path { fill: #9ca3af; }
  .dg marker#arrow-lag path { fill: #dc2626; }
  @media (prefers-color-scheme: dark) {
    .dg .bg { fill: #111318; }
    .dg .edge { stroke: #5b6170; }
    .dg .edge.lag { stroke: #f87171; }
    .dg .node rect.box { fill: #1b1e25; stroke: #5b6170; }
    .dg .node.lagging rect.box { stroke: #f59e0b; fill: #2a2112; }
    .dg .node.error rect.box { stroke: #f87171; fill: #2c1515; }
    .dg .node .name { fill: #e5e7eb; }
    .dg .node .meta { fill: #9ca3af; }
    .dg .node .meta .lag { fill: #fbbf24; }
    .dg .node .meta .unrel { fill: #93c5fd; }
    .dg marker path { fill: #5b6170; }
    .dg marker#arrow-lag path { fill: #f87171; }
  }
`

func esc(s string) string { return template.HTMLEscapeString(s) }

// RenderSVG draws the layout. standalone adds the XML namespace and a
// background so the file reads on its own.
func RenderSVG(l *Layout, standalone bool) string {
	var b strings.Builder
	ns := ""
	if standalone {
		ns = ` xmlns="http://www.w3.org/2000/svg"`
	}
	fmt.Fprintf(&b, `<svg%s class="dg" viewBox="0 0 %d %d" width="%d" height="%d">`, ns, l.Width, l.Height, l.Width, l.Height)
	fmt.Fprintf(&b, "<style>%s</style>", svgStyle)
	b.WriteString(`<defs>` +
		`<marker id="arrow" viewBox="0 0 8 8" refX="1" refY="4" markerWidth="7" markerHeight="7" orient="auto"><path d="M0,0 L8,4 L0,8 z"/></marker>` +
		`<marker id="arrow-lag" viewBox="0 0 8 8" refX="1" refY="4" markerWidth="7" markerHeight="7" orient="auto"><path d="M0,0 L8,4 L0,8 z"/></marker>` +
		`</defs>`)
	if standalone {
		fmt.Fprintf(&b, `<rect class="bg" width="%d" height="%d"/>`, l.Width, l.Height)
	}
	for i := 0; i < l.Waves; i++ {
		fmt.Fprintf(&b, `<text class="wave" x="%d" y="%d">WAVE %d</text>`, marginX+i*(nodeW+colGap), marginY-16, i+1)
	}
	for _, e := range l.Edges {
		cls, marker := "edge", "arrow"
		if e.Lagging {
			cls, marker = "edge lag", "arrow-lag"
		} else if !e.Propagates {
			cls += " weak"
		}
		fmt.Fprintf(&b, `<path class="%s" data-from="%s" data-to="%s" d="%s" marker-end="url(#%s)"><title>%s → %s&#10;%s</title></path>`,
			cls, esc(e.From), esc(e.To), e.path, marker, esc(e.From), esc(e.To), esc(e.Detail))
	}
	for _, n := range l.Nodes {
		cls := "node " + n.Kind
		if n.Error {
			cls += " error"
		} else if n.Lagging > 0 {
			cls += " lagging"
		}
		fmt.Fprintf(&b, `<g class="%s" data-name="%s" transform="translate(%d,%d)">`, cls, esc(n.Name), n.X, n.Y)
		fmt.Fprintf(&b, `<rect class="box" width="%d" height="%d" rx="7"/>`, nodeW, nodeH)
		fmt.Fprintf(&b, `<text class="name" x="10" y="19">%s</text>`, esc(n.Name))
		b.WriteString(`<text class="meta" x="10" y="36">`)
		ver := n.Version
		if ver == "" {
			ver = n.Kind
		}
		b.WriteString(esc(ver))
		if n.Unreleased > 0 {
			fmt.Fprintf(&b, ` · <tspan class="unrel">%d unrel</tspan>`, n.Unreleased)
		}
		if n.Lagging > 0 {
			fmt.Fprintf(&b, ` · <tspan class="lag">%d lag</tspan>`, n.Lagging)
		}
		if n.Warnings > 0 {
			fmt.Fprintf(&b, ` · <tspan class="warn">⚠%d</tspan>`, n.Warnings)
		}
		b.WriteString(`</text>`)
		fmt.Fprintf(&b, `<title>%s</title></g>`, esc(n.Name))
	}
	b.WriteString(`</svg>`)
	return b.String()
}

//go:embed list.html.tmpl
var listHTML string

// RenderHTML writes the page dagbump list --html writes: the graph, a details panel and a table.
func RenderHTML(w io.Writer, l *Layout, views []UnitView, manifest string) error {
	return RenderPage(w, Page{Title: "dagbump list", Layout: l, Units: views, Manifest: manifest})
}

// Page is what RenderPage draws. Data, Controls and Script let another server, such as devci's
// /tree, add its own data and behaviour to the page.
type Page struct {
	Title    string
	Layout   *Layout
	Units    []UnitView
	Manifest string
	// Data adds keys to the page's DATA object, beside units and layout.
	Data map[string]any
	// Controls go in the header after the built-in filters.
	Controls template.HTML
	// Script runs after DATA and hooks are set and before the page builds its table, so it can
	// register hooks (see list.html.tmpl).
	Script template.HTML
}

// RenderPage writes p as a self-contained HTML page.
func RenderPage(w io.Writer, p Page) error {
	d := map[string]any{"units": p.Units, "layout": p.Layout}
	for k, v := range p.Data {
		d[k] = v
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	t, err := template.New("list").Parse(listHTML)
	if err != nil {
		return err
	}
	return t.Execute(w, map[string]any{
		"Title":    p.Title,
		"SVG":      template.HTML(RenderSVG(p.Layout, false)),
		"Data":     template.JS(data),
		"Manifest": p.Manifest,
		"Controls": p.Controls,
		"Script":   p.Script,
	})
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Views lists every unit of g, plus a row with the error for each project that failed to load,
// sorted by name.
func Views(g *dagbump.Graph) []UnitView {
	var views []UnitView
	for _, u := range g.Units {
		views = append(views, ViewUnit(g, u))
	}
	for _, p := range g.NotLoaded() {
		views = append(views, UnitView{Name: p.Name, Project: p.Name, Path: dagbump.CompactPath(p.Dir), Remote: p.Remote,
			Config: p.HasConfig, Error: p.LoadErr.Error()})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
	return views
}

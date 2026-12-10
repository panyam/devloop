package devci

import (
	"fmt"
	"html"
	"html/template"
	"net/http"
	"strings"
)

// stageMark is the symbol a stage shows in a strip.
func stageMark(state string) string {
	switch state {
	case StageDone:
		return "✓"
	case StageFailed:
		return "✗"
	case StageRunning:
		return "◔"
	case StageWaiting:
		return "◷"
	default:
		return "○"
	}
}

// DAG layout, in pixels.
const (
	dagColWidth  = 250
	dagNodeWidth = 210
	dagNodeH     = 28
	dagRowH      = 40
	dagPad       = 10
)

// dagSVG draws a repo's DAG as four columns of boxes, PRs to releases, with a curve per edge.
// It's plain SVG, so the page needs no script from anywhere else.
func dagSVG(p *RepoPipeline) template.HTML {
	if len(p.Nodes) == 0 {
		return ""
	}
	pos := map[string][2]int{}
	rows := [4]int{}
	for _, n := range p.Nodes {
		x := dagPad + n.Column*dagColWidth
		y := dagPad + 24 + rows[n.Column]*dagRowH
		rows[n.Column]++
		pos[n.ID] = [2]int{x, y}
	}
	height := 0
	for _, r := range rows {
		height = max(height, r)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="dag" width="%d" height="%d" xmlns="http://www.w3.org/2000/svg">`, dagPad*2+3*dagColWidth+dagNodeWidth, dagPad*2+24+height*dagRowH)
	for i, h := range []string{"PRs", "main runs", "versions", "releases"} {
		fmt.Fprintf(&b, `<text class="dag-head" x="%d" y="%d">%s</text>`, dagPad+i*dagColWidth, dagPad+12, h)
	}
	for _, e := range p.Edges {
		a, ok1 := pos[e[0]]
		c, ok2 := pos[e[1]]
		if !ok1 || !ok2 {
			continue
		}
		x1, y1 := a[0]+dagNodeWidth, a[1]+dagNodeH/2
		x2, y2 := c[0], c[1]+dagNodeH/2
		mid := (x1 + x2) / 2
		fmt.Fprintf(&b, `<path class="dag-edge" d="M%d,%d C%d,%d %d,%d %d,%d"/>`, x1, y1, mid, y1, mid, y2, x2, y2)
	}
	for _, n := range p.Nodes {
		xy := pos[n.ID]
		label := n.Label
		if r := []rune(label); len(r) > 30 {
			label = string(r[:29]) + "…"
		}
		box := fmt.Sprintf(`<rect class="dag-node stage-%s" x="%d" y="%d" width="%d" height="%d" rx="4"/><text x="%d" y="%d">%s %s</text>`,
			n.State, xy[0], xy[1], dagNodeWidth, dagNodeH, xy[0]+8, xy[1]+18, stageMark(n.State), html.EscapeString(label))
		if n.Link != "" {
			fmt.Fprintf(&b, `<a href="%s"><title>%s</title>%s</a>`, html.EscapeString(n.Link), html.EscapeString(n.Label), box)
		} else {
			b.WriteString(box)
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

const pipelineStyle = `<style>
.strip{display:flex;flex-wrap:wrap;gap:.2rem .4rem;align-items:center;margin:.2rem 0}
.stage{padding:.1rem .45rem;border-radius:4px;border:1px solid #ddd;white-space:nowrap;font-size:13px}
.stage-done{background:#e8f5ec;border-color:#9ccfaa}.stage-failed{background:#fdecea;border-color:#e9a39b}
.stage-running{background:#fff6df;border-color:#e6c36a}.stage-waiting{background:#eef2fb;border-color:#a9badf}
.stage-none{color:#888;background:#fafafa}.arrow{color:#aaa}
svg.dag text{font:12px system-ui,sans-serif}svg.dag .dag-head{fill:#777;font-weight:600}
svg.dag rect.dag-node{stroke-width:1}svg.dag rect.stage-done{fill:#e8f5ec;stroke:#9ccfaa}
svg.dag rect.stage-failed{fill:#fdecea;stroke:#e9a39b}svg.dag rect.stage-running{fill:#fff6df;stroke:#e6c36a}
svg.dag rect.stage-waiting{fill:#eef2fb;stroke:#a9badf}svg.dag rect.stage-none{fill:#fafafa;stroke:#ddd}
svg.dag .dag-edge{fill:none;stroke:#bbb;stroke-width:1.5}
</style>`

const stripTmpl = `{{define "strip"}}<div class="strip">{{range $i, $s := .Stages}}{{if $i}}<span class="arrow">→</span>{{end}}<span class="stage stage-{{$s.State}}" title="{{$s.Name}}">{{mark $s.State}} {{$s.Name}}: {{if $s.Link}}<a href="{{$s.Link}}">{{$s.Text}}</a>{{else}}{{$s.Text}}{{end}}</span>{{end}}</div>{{end}}`

var pipelinePage = template.Must(template.New("pipeline").Funcs(template.FuncMap{"mark": stageMark, "dag": dagSVG, "short": short}).Parse(stripTmpl + `<!DOCTYPE html>
<html><head><title>Pipeline</title>` + style + pipelineStyle + `</head><body>
<p><a href="/">All runs</a></p>
<h1>Pipeline</h1>
<p>Each PR from its light CI run to its release's heavy checks. PRs merge into main runs, main runs land in versions, versions ship in releases. Open PRs and those merged since the release before the newest show here.</p>
{{range .}}<h2><a href="/pipeline?repo={{.Repo}}">{{.Repo}}</a></h2>
{{if .Err}}<p class="failed">{{.Err}}</p>{{end}}
{{dag .}}
<table>{{range .PRs}}<tr><td><a href="{{.PR.URL}}">#{{.PR.Number}}</a></td><td>{{.PR.Title}}</td></tr>
<tr><td></td><td>{{template "strip" .}}</td></tr>{{else}}<tr><td>No PRs in flight.</td></tr>{{end}}</table>
{{else}}<p>No watched repos yet.</p>{{end}}
</body></html>`))

// pipelineHandler serves /pipeline: every watched repo, or ?repo=owner/name.
func pipelineHandler(q *Queue) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var repos []string
		if repo := r.URL.Query().Get("repo"); repo != "" {
			repos = []string{repo}
		} else {
			watched, _ := q.LastScan()
			for _, wt := range watched {
				repos = append(repos, wt.Repo)
			}
		}
		var out []*RepoPipeline
		for _, repo := range repos {
			out = append(out, q.Pipeline(repo))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		pipelinePage.Execute(w, out)
	}
}

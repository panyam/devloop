package devci

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// runsPerPage is how many runs one page of the run list shows.
const runsPerPage = 100

// runQuery is the run list's view of the runs: a sort column and direction, a text filter, a
// chip and a page. It comes from the URL's query, so a link or a refresh keeps it.
type runQuery struct {
	Repo string // the repo filter, empty for every repo
	Sort string // a column: id, repo, branch, commit, pr, tags, state, steps, queued or took
	Desc bool
	Q    string // text a run's row must contain, any case
	Chip string // all, pr, nopr, default or release
	Page int    // 1 for the first page
}

// sortCols lists the columns the list sorts by. The numeric ones sort newest or largest first
// on the first click.
var sortCols = map[string]bool{"id": true, "repo": false, "branch": false, "commit": false, "pr": false, "tags": false, "state": true, "steps": true, "queued": true, "took": true}

func parseRunQuery(v url.Values) runQuery {
	rq := runQuery{Repo: v.Get("repo"), Sort: v.Get("sort"), Q: strings.TrimSpace(v.Get("q")), Chip: v.Get("f")}
	if _, ok := sortCols[rq.Sort]; !ok {
		rq.Sort = "id"
	}
	rq.Desc = v.Get("dir") != "asc"
	switch rq.Chip {
	case "pr", "nopr", "default", "release":
	default:
		rq.Chip = "all"
	}
	rq.Page, _ = strconv.Atoi(v.Get("page"))
	rq.Page = max(rq.Page, 1)
	return rq
}

// URL is the list's address for rq, leaving out each value at its default.
func (rq runQuery) URL() string {
	v := url.Values{}
	if rq.Repo != "" {
		v.Set("repo", rq.Repo)
	}
	if rq.Sort != "id" || !rq.Desc {
		v.Set("sort", rq.Sort)
		v.Set("dir", map[bool]string{true: "desc", false: "asc"}[rq.Desc])
	}
	if rq.Q != "" {
		v.Set("q", rq.Q)
	}
	if rq.Chip != "all" {
		v.Set("f", rq.Chip)
	}
	if rq.Page > 1 {
		v.Set("page", strconv.Itoa(rq.Page))
	}
	if len(v) == 0 {
		return "/"
	}
	return "/?" + v.Encode()
}

// PageURL is rq's address with page n.
func (rq runQuery) PageURL(n int) string {
	rq.Page = n
	return rq.URL()
}

// chip is one of the run list's buttons: F is its value in the URL.
type chip struct{ F, Label string }

var listChips = []chip{{"all", "All"}, {"pr", "With PR"}, {"nopr", "No PR"}, {"default", "Default branch"}, {"release", "Releases"}}

// PrevPage and NextPage are the pages either side of the one shown.
func (v listView) PrevPage() int { return v.Query.Page - 1 }
func (v listView) NextPage() int { return v.Query.Page + 1 }

// keep says whether the chip and the text filter let r through. A run whose links GitHub
// hasn't been asked for yet counts as neither with nor without a PR.
func (rq runQuery) keep(r listRow) bool {
	switch rq.Chip {
	case "pr":
		if !r.HasPR {
			return false
		}
	case "nopr":
		if r.HasPR || r.Linked.IsZero() {
			return false
		}
	case "default":
		if !r.OnDefault {
			return false
		}
	case "release":
		if !r.Release {
			return false
		}
	}
	return rq.Q == "" || strings.Contains(searchText(r), strings.ToLower(rq.Q))
}

// searchText is the text of a run's row that the filter matches: what the row shows, minus
// the relative times.
func searchText(r listRow) string {
	var b strings.Builder
	add := func(s ...string) {
		for _, x := range s {
			b.WriteString(strings.ToLower(x))
			b.WriteByte(' ')
		}
	}
	add(strconv.Itoa(r.ID), r.Repo, r.Branch, short(r.SHA), r.State)
	if r.Kind == "main" || r.Kind == "heavy" {
		add(r.Kind)
	}
	for _, p := range r.PRs {
		add("#"+strconv.Itoa(p.Number), p.State)
	}
	add(r.Tags...)
	if r.Tagged != nil {
		add(r.Tagged.Tags...)
	}
	if r.StepsPassed > 0 || r.StepsFailed > 0 {
		add(strconv.Itoa(r.StepsPassed)+" passed", strconv.Itoa(r.StepsFailed)+" failed")
	}
	return b.String()
}

// compare orders two rows by rq's column, ascending. Ties go by run ID.
func (rq runQuery) compare(a, b listRow) int {
	var c int
	switch rq.Sort {
	case "repo":
		c = cmp.Compare(strings.ToLower(a.Repo), strings.ToLower(b.Repo))
	case "branch":
		c = cmp.Compare(strings.ToLower(a.Branch), strings.ToLower(b.Branch))
	case "commit":
		c = cmp.Compare(a.SHA, b.SHA)
	case "pr":
		c = cmp.Compare(firstPR(a), firstPR(b))
	case "tags":
		c = cmp.Compare(strings.Join(a.Tags, " "), strings.Join(b.Tags, " "))
	case "state":
		c = cmp.Compare(stateRank(a.State), stateRank(b.State))
	case "steps":
		c = cmp.Or(cmp.Compare(a.StepsFailed, b.StepsFailed), cmp.Compare(a.StepsPassed, b.StepsPassed))
	case "queued":
		c = a.Enqueued.Compare(b.Enqueued)
	case "took":
		c = cmp.Compare(tookSecs(a.Job), tookSecs(b.Job))
	}
	return cmp.Or(c, cmp.Compare(a.ID, b.ID))
}

func firstPR(r listRow) int {
	if len(r.PRs) == 0 {
		return 0
	}
	return r.PRs[0].Number
}

// apply filters and sorts rows, and returns rq's page of them, how many rows matched, and how
// many pages they fill. A page past the last gives the last page.
func (rq *runQuery) apply(rows []listRow) (page []listRow, matched, pages int) {
	kept := make([]listRow, 0, len(rows))
	for _, r := range rows {
		if rq.keep(r) {
			kept = append(kept, r)
		}
	}
	slices.SortStableFunc(kept, func(a, b listRow) int {
		if rq.Desc {
			return rq.compare(b, a)
		}
		return rq.compare(a, b)
	})
	pages = max((len(kept)+runsPerPage-1)/runsPerPage, 1)
	rq.Page = min(rq.Page, pages)
	start := (rq.Page - 1) * runsPerPage
	return kept[start:min(start+runsPerPage, len(kept))], len(kept), pages
}

// stateRank orders states for sorting by urgency: failures, then work in progress, then the rest.
func stateRank(state string) int {
	return map[string]int{Failed: 0, Errored: 1, Running: 2, OnGitHub: 2, Queued: 3, Waiting: 4, Passed: 5, Skipped: 6, Superseded: 7}[state]
}

// tookSecs is how long a run took, or has taken so far, in seconds.
func tookSecs(j Job) int64 {
	switch {
	case j.Started.IsZero():
		return 0
	case j.Finished.IsZero():
		return int64(time.Since(j.Started).Seconds())
	default:
		return int64(j.Finished.Sub(j.Started).Seconds())
	}
}

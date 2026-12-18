package devci

import (
	"bytes"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// rowsFor makes n runs: IDs 1..n, enqueued a minute apart, alternating repos, every third
// failed, every fourth in a PR.
func rowsFor(n int) []listRow {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rows := make([]listRow, n)
	for i := range rows {
		id := i + 1
		j := Job{ID: id, State: Passed, Enqueued: base.Add(time.Duration(id) * time.Minute), Linked: base}
		j.Repo = map[bool]string{true: "panyam/alpha", false: "panyam/beta"}[id%2 == 0]
		j.Branch = fmt.Sprintf("b%d", id)
		j.SHA = fmt.Sprintf("%040x", id)
		if id%3 == 0 {
			j.State = Failed
		}
		r := listRow{Job: j}
		if id%4 == 0 {
			r.PRs = []PR{{Number: 1000 + id, State: "open"}}
			r.HasPR = true
		}
		rows[i] = r
	}
	return rows
}

func ids(rows []listRow) []int {
	out := make([]int, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

func query(raw string) runQuery {
	v, _ := url.ParseQuery(raw)
	return parseRunQuery(v)
}

func TestRunListPages(t *testing.T) {
	rows := rowsFor(250)
	rq := query("")
	page, matched, pages := rq.apply(rows)
	if matched != 250 || pages != 3 || len(page) != 100 || page[0].ID != 250 || page[99].ID != 151 {
		t.Fatalf("first page: matched %d, pages %d, ids %v", matched, pages, ids(page))
	}
	rq = query("page=3")
	if page, _, _ = rq.apply(rows); len(page) != 50 || page[0].ID != 50 || page[49].ID != 1 {
		t.Errorf("last page: ids %v", ids(page))
	}
	rq = query("page=9")
	if page, _, _ = rq.apply(rows); rq.Page != 3 || page[0].ID != 50 {
		t.Errorf("a page past the end gave page %d, ids from %d", rq.Page, page[0].ID)
	}
}

// The filter and the sort run over every run before paging, so page 1 of a filter holds the
// first matches out of all 250 runs, not the matches among the newest 100.
func TestRunListFiltersAndSortsBeforePaging(t *testing.T) {
	rows := rowsFor(250)
	rq := query("q=alpha&sort=id&dir=asc")
	page, matched, pages := rq.apply(rows)
	if matched != 125 || pages != 2 || page[0].ID != 2 || page[1].ID != 4 {
		t.Errorf("q=alpha ascending: matched %d, pages %d, ids from %v", matched, pages, ids(page[:2]))
	}
	rq = query("f=pr")
	if page, matched, _ = rq.apply(rows); matched != 62 || page[0].ID != 248 || !page[61].HasPR {
		t.Errorf("chip pr: matched %d, first %d", matched, page[0].ID)
	}
	rq = query("f=nopr")
	if _, matched, _ = rq.apply(rows); matched != 188 {
		t.Errorf("chip nopr matched %d, want 188", matched)
	}
	rq = query("sort=state&dir=asc")
	if page, _, _ = rq.apply(rows); page[0].State != Failed || page[0].ID != 3 || page[82].State != Failed || page[83].State != Passed {
		t.Errorf("failures first: %v", ids(page[:3]))
	}
	rq = query("q=%231248")
	if page, matched, _ = rq.apply(rows); matched != 1 || page[0].ID != 248 {
		t.Errorf("a PR number matched %d runs", matched)
	}
}

func TestRunQueryURL(t *testing.T) {
	for raw, want := range map[string]string{
		"":                       "/",
		"sort=id&dir=desc":       "/",
		"sort=bogus&f=bogus":     "/",
		"repo=panyam/x&page=2":   "/?page=2&repo=panyam%2Fx",
		"sort=repo&dir=asc&q=ab": "/?dir=asc&q=ab&sort=repo",
		"f=release&page=1":       "/?f=release",
	} {
		if got := query(raw).URL(); got != want {
			t.Errorf("%q gave %q, want %q", raw, got, want)
		}
	}
}

func TestRunListPageRenders(t *testing.T) {
	rq := query("q=alpha&page=2")
	rows := rowsFor(250)
	page, matched, pages := rq.apply(rows)
	var b bytes.Buffer
	if err := listPage.Execute(&b, listView{Jobs: page, Total: len(rows), Matched: matched, Pages: pages, Query: rq}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"125 of 250 runs, page 2 of 2",
		`<a href="/?q=alpha">« First</a>`,
		`<button data-f="all" class="on">`,
		`<th data-col="id" data-num class="sorted" data-dir="desc">`,
		`value="alpha"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(out, "Next ›") {
		t.Error("the last page links to a next page")
	}
}

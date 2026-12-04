package forgemirror

import (
	"fmt"
	"sort"
)

// Kind says how a mirror ref differs from GitHub's.
type Kind string

// A sync fixes Missing, Behind, Rewritten and Removed. Ahead and Extra mean
// the mirror's ref points at a commit GitHub never had, so a sync stops.
const (
	// Missing: GitHub has the ref and the mirror does not.
	Missing Kind = "missing"
	// Behind: GitHub's ref contains the mirror's commit.
	Behind Kind = "behind"
	// Rewritten: GitHub moved the ref off the mirror's commit, as a force
	// push does.
	Rewritten Kind = "rewritten"
	// Removed: GitHub no longer has the ref.
	Removed Kind = "removed"
	// Ahead: GitHub has the ref, and the mirror's commit was never on GitHub.
	Ahead Kind = "ahead"
	// Extra: only the mirror has the ref, and its commit was never on GitHub.
	Extra Kind = "extra"
)

// Blocks reports whether a ref of this kind stops a sync.
func (k Kind) Blocks() bool { return k == Ahead || k == Extra }

// Diff is one mirror ref that differs from GitHub's.
type Diff struct {
	Kind Kind
	Ref  string
	// Commits is how far behind a Behind ref is.
	Commits int
}

func (d Diff) String() string {
	if d.Kind == Behind {
		return fmt.Sprintf("%s %s %d commits", d.Kind, d.Ref, d.Commits)
	}
	return string(d.Kind) + " " + d.Ref
}

// classify compares a mirror's refs (theirs) with GitHub's (mine), sorted by
// ref. dir is the bare copy, which fetches from GitHub only: when it has a
// commit, GitHub had that commit, so replacing a ref that points at it loses
// nothing. A ref that matches what the last sync pushed (last) is safe too,
// which covers a bare copy that gc has since pruned.
func classify(dir string, last, mine, theirs map[string]string) []Diff {
	var out []Diff
	for _, ref := range sortedKeys(theirs) {
		sha := theirs[ref]
		gh, onGitHub := mine[ref]
		if gh == sha {
			continue
		}
		known := hasCommit(dir, sha)
		switch {
		case onGitHub && known && isAncestor(dir, sha, gh):
			out = append(out, Diff{Kind: Behind, Ref: ref, Commits: countCommits(dir, sha, gh)})
		case known || last[ref] == sha:
			if onGitHub {
				out = append(out, Diff{Kind: Rewritten, Ref: ref})
			} else {
				out = append(out, Diff{Kind: Removed, Ref: ref})
			}
		case onGitHub:
			out = append(out, Diff{Kind: Ahead, Ref: ref})
		default:
			out = append(out, Diff{Kind: Extra, Ref: ref})
		}
	}
	for ref := range mine {
		if _, ok := theirs[ref]; !ok {
			out = append(out, Diff{Kind: Missing, Ref: ref})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out
}

func blocking(diffs []Diff) []Diff {
	var out []Diff
	for _, d := range diffs {
		if d.Kind.Blocks() {
			out = append(out, d)
		}
	}
	return out
}

// rewrites reports whether a push for diffs must force-update or delete a
// ref, which branch protection refuses.
func rewrites(diffs []Diff) bool {
	for _, d := range diffs {
		if d.Kind != Behind && d.Kind != Missing {
			return true
		}
	}
	return false
}

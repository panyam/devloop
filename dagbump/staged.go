package dagbump

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

var githubMerge = regexp.MustCompile(`^Merge pull request (#\d+) from `)

// changeNotes lists what landed on u's first-parent line between base and
// tip: one line per merge (a GitHub merge as "#N title"), then the direct
// commits, minus the ignored subjects and paths. It returns "" when there
// is nothing to list.
func changeNotes(u *Unit, base, tip string) (string, error) {
	p := u.Project
	log := func(kind string) ([]string, error) {
		args := []string{"log", "--first-parent", kind, "--format=%h%x00%s%x00%b%x1e", base + ".." + tip, "--"}
		args = append(args, u.Pathspec()...)
		for _, g := range p.ignorePaths {
			args = append(args, ":(top,exclude,glob)"+g)
		}
		out, err := git(p.Dir, args...)
		if err != nil {
			return nil, err
		}
		var lines []string
		for _, rec := range strings.Split(out, "\x1e") {
			hash, rest, ok := strings.Cut(strings.TrimSpace(rec), "\x00")
			if !ok {
				continue
			}
			subject, body, _ := strings.Cut(rest, "\x00")
			if p.ignoredSubject(subject) {
				continue
			}
			title, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
			switch m := githubMerge.FindStringSubmatch(subject); {
			case kind == "--no-merges":
				lines = append(lines, fmt.Sprintf("- %s (%s)", subject, hash))
			case m != nil && title != "":
				lines = append(lines, fmt.Sprintf("- %s %s", m[1], title))
			case title != "":
				lines = append(lines, "- "+title)
			default:
				lines = append(lines, "- "+subject)
			}
		}
		return lines, nil
	}
	merges, err := log("--merges")
	if err != nil {
		return "", err
	}
	direct, err := log("--no-merges")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if len(merges) > 0 {
		b.WriteString("## Merged\n\n" + strings.Join(merges, "\n") + "\n")
	}
	if len(direct) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## Commits\n\n" + strings.Join(direct, "\n") + "\n")
	}
	return b.String(), nil
}

// writeChangeNotes writes changeNotes to a temporary file and returns its
// path, or "" when there is nothing to list.
func writeChangeNotes(u *Unit, base, tip string) (string, error) {
	text, err := changeNotes(u, base, tip)
	if err != nil || text == "" {
		return "", err
	}
	f, err := os.CreateTemp("", "dagbump-notes-*.md")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		return "", err
	}
	return f.Name(), nil
}

func (p *Project) ignoredSubject(subject string) bool {
	for _, re := range p.ignore {
		if re.MatchString(subject) {
			return true
		}
	}
	return false
}

// changelogNotes is the notes file for the changelog: none when dagbump
// generated the notes.
func (o ReleaseOptions) changelogNotes(notes string) string {
	if o.generatedNotes {
		return ""
	}
	return notes
}

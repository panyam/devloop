package main

import (
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/panyam/devloop/dagbump/graphview"
	"golang.org/x/term"
)

// ---- list --pretty ----

func termWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
		return w
	}
	if w, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && w > 0 {
		return w
	}
	return 160
}

// wrapText breaks s into lines of at most width runes, on spaces where it can.
func wrapText(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		for utf8.RuneCountInString(word) > width {
			if line != "" {
				lines = append(lines, line)
				line = ""
			}
			r := []rune(word)
			lines = append(lines, string(r[:width]))
			word = string(r[width:])
		}
		switch {
		case line == "":
			line = word
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= width:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" || len(lines) == 0 {
		lines = append(lines, line)
	}
	return lines
}

func pad(s string, w int) string {
	if n := utf8.RuneCountInString(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// printPrettyList draws a boxed table sized to the terminal. The last column
// (notes) takes the remaining width and wraps inside its cell, one warning
// per bullet.
func printPrettyList(out io.Writer, views []graphview.UnitView) {
	headers := []string{"NAME", "KIND", "VERSION", "MODS", "NPM", "UNREL", "LAG", "CFG", "NOTES"}
	rows := make([][]string, len(views))
	notes := make([][]string, len(views))
	for i, v := range views {
		cfg := "-"
		if v.Config {
			cfg = "yes"
		}
		rows[i] = []string{v.Name, v.Kind, dash(v.Version), strconv.Itoa(len(v.Modules)), strconv.Itoa(len(v.Npm)),
			strconv.Itoa(len(v.Unreleased)), strconv.Itoa(len(v.Lagging)), cfg}
		if v.Error != "" {
			notes[i] = []string{"ERROR: " + v.Error}
		} else {
			notes[i] = v.Warnings
		}
	}
	widths := make([]int, len(headers))
	for c, h := range headers {
		widths[c] = len(h)
	}
	for _, r := range rows {
		for c, cell := range r {
			widths[c] = max(widths[c], utf8.RuneCountInString(cell))
		}
	}
	// Each column takes "│ " + content + " ", plus the closing "│".
	fixed := 1
	for c := 0; c < len(headers)-1; c++ {
		fixed += widths[c] + 3
	}
	last := len(headers) - 1
	widths[last] = max(20, termWidth()-fixed-3)

	rule := func(l, m, r string) {
		var b strings.Builder
		b.WriteString(l)
		for c, w := range widths {
			b.WriteString(strings.Repeat("─", w+2))
			if c < last {
				b.WriteString(m)
			}
		}
		b.WriteString(r)
		fmt.Fprintln(out, b.String())
	}
	line := func(cells []string) {
		var b strings.Builder
		for c, w := range widths {
			b.WriteString("│ ")
			b.WriteString(pad(cells[c], w))
			b.WriteString(" ")
		}
		b.WriteString("│")
		fmt.Fprintln(out, b.String())
	}

	rule("┌", "┬", "┐")
	line(headers)
	rule("├", "┼", "┤")
	for i, r := range rows {
		var noteLines []string
		for _, n := range notes[i] {
			for j, l := range wrapText(n, widths[last]-2) {
				if j == 0 {
					noteLines = append(noteLines, "• "+l)
				} else {
					noteLines = append(noteLines, "  "+l)
				}
			}
		}
		if len(noteLines) == 0 {
			noteLines = []string{""}
		}
		for j, nl := range noteLines {
			cells := make([]string, len(headers))
			if j == 0 {
				copy(cells, r)
			}
			cells[last] = nl
			line(cells)
		}
		if i < len(rows)-1 {
			rule("├", "┼", "┤")
		}
	}
	rule("└", "┴", "┘")
}

// writeOutput writes to path, or stdout for "-", and opens the file when asked.
func writeOutput(path string, open bool, render func(io.Writer) error) error {
	if path == "-" {
		return render(os.Stdout)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := render(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "wrote", path)
	if open {
		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}
		return exec.Command(opener, path).Start()
	}
	return nil
}

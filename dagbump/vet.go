package dagbump

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// vetBaselineCmd is the check step that compares go vet's findings with
// the ones recorded before the update, instead of failing on any finding.
const vetBaselineCmd = "go vet ./... (new findings only)"

var vetPosnRe = regexp.MustCompile(`(:\d+){1,2}$`)

// vetFindings runs go vet -json in dir and returns its findings keyed by
// file (relative to base), check and message. Line numbers are left out of
// the key, because a carried plan can move code. go vet -json exits 0 with
// findings; a non-zero exit is a load or type-check failure and is an error.
func vetFindings(base, dir string, env []string) (map[string]bool, error) {
	cmd := exec.Command("go", "vet", "-json", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go vet -json ./... (in %s): %v: %s", CompactPath(dir), err, strings.TrimSpace(errb.String()))
	}
	// Older Go releases print the JSON on stderr.
	data := out.Bytes()
	if len(bytes.TrimSpace(data)) == 0 {
		data = errb.Bytes()
	}
	if b, err := filepath.EvalSymlinks(base); err == nil {
		base = b
	}
	found := map[string]bool{}
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var pkgs map[string]map[string]json.RawMessage
		if err := dec.Decode(&pkgs); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go vet -json ./... (in %s): reading its output: %w", CompactPath(dir), err)
		}
		for _, checks := range pkgs {
			for check, raw := range checks {
				var diags []struct{ Posn, Message string }
				if json.Unmarshal(raw, &diags) != nil {
					var e struct{ Error string }
					if err := json.Unmarshal(raw, &e); err != nil {
						return nil, fmt.Errorf("go vet -json ./... (in %s): check %s: %w", CompactPath(dir), check, err)
					}
					diags = append(diags, struct{ Posn, Message string }{Message: e.Error})
				}
				for _, d := range diags {
					file := vetPosnRe.ReplaceAllString(d.Posn, "")
					if f, err := filepath.EvalSymlinks(file); err == nil {
						file = f
					}
					if rel, err := filepath.Rel(base, file); err == nil && filepath.IsAbs(file) {
						file = filepath.ToSlash(rel)
					}
					found[file+": "+check+": "+d.Message] = true
				}
			}
		}
	}
	return found, nil
}

// vetNew returns the findings in after that before lacks, and the ones in
// both, each sorted.
func vetNew(before, after map[string]bool) (added, old []string) {
	for k := range after {
		if before[k] {
			old = append(old, k)
		} else {
			added = append(added, k)
		}
	}
	sort.Strings(added)
	sort.Strings(old)
	return added, old
}

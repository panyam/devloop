package agent

import (
	"os"
	"path/filepath"
)

// devGoWorkEnv points Go at the dev.go.work that dagbump dev on writes when a
// repo tracks its own go.work. Go reads only go.work unless GOWORK names
// another file, so a rule's go commands would otherwise skip the dev links.
// It looks from root up to the git root, and returns nil when GOWORK is set
// or there is no dev.go.work.
func devGoWorkEnv(root string) []string {
	if _, set := os.LookupEnv("GOWORK"); set {
		return nil
	}
	for dir := root; ; dir = filepath.Dir(dir) {
		f := filepath.Join(dir, "dev.go.work")
		if _, err := os.Stat(f); err == nil {
			return []string{"GOWORK=" + f}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil || filepath.Dir(dir) == dir {
			return nil
		}
	}
}

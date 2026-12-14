package devci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQueuedPRsKeepsTheLabelledOnesInNumberOrder(t *testing.T) {
	dir := t.TempDir()
	pulls := `[
 {"number": 12, "title": "late", "html_url": "u12", "labels": [{"name": "queue"}], "head": {"sha": "c12", "ref": "b12"}},
 {"number": 10, "title": "unlabelled", "html_url": "u10", "labels": [{"name": "bug"}], "head": {"sha": "c10", "ref": "b10"}},
 {"number": 11, "title": "early", "html_url": "u11", "labels": [{"name": "bug"}, {"name": "queue"}], "head": {"sha": "c11", "ref": "b11"}}
]`
	os.WriteFile(filepath.Join(dir, "pulls.json"), []byte(pulls), 0o644)
	script := "#!/bin/sh\necho \"$*\" >> " + filepath.Join(dir, "calls") + "\ncat " + filepath.Join(dir, "pulls.json") + "\n"
	os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")

	got, err := GH{}.QueuedPRs("panyam/fake", "queue")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 11 || got[1].Number != 12 || got[0].Head != "c11" || got[0].Branch != "b11" || got[0].State != "open" {
		t.Errorf("QueuedPRs = %+v, want #11 then #12", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "calls")); len(b) == 0 || !strings.Contains(string(b), "repos/panyam/fake/pulls?state=open") {
		t.Errorf("calls: %s", b)
	}
}

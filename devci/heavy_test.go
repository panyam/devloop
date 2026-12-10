package serve

import (
	"testing"
)

func TestHeavyWorkflow(t *testing.T) {
	for _, c := range []struct {
		name, body    string
		ok, publishes bool
		title         string
	}{
		{"block", "name: CodeQL\non:\n  release:\n    types: [published]\n  workflow_dispatch:\njobs:\n  a:\n", true, false, "CodeQL"},
		{"flow", "on: [release, workflow_dispatch]\n", true, false, "x"},
		{"quoted on", "\"on\":\n  release:\n  workflow_dispatch:\n", true, false, "x"},
		{"no dispatch", "on:\n  release:\n", false, false, "x"},
		{"push only", "on:\n  push:\n  workflow_dispatch:\n", false, false, "x"},
		{"a job named release", "on:\n  push:\n  workflow_dispatch:\njobs:\n  release:\n", false, false, "x"},
		{"pages", "name: docs\non:\n  release:\n  workflow_dispatch:\npermissions:\n  pages: write\n", true, true, "docs"},
		{"image push", "on:\n  release:\n  workflow_dispatch:\njobs:\n  b:\n    steps:\n      - uses: docker/build-push-action@x\n        with:\n          push: true\n", true, true, "x"},
		{"image build only", "on:\n  release:\n  workflow_dispatch:\njobs:\n  b:\n    steps:\n      - uses: docker/build-push-action@x\n        with:\n          push: false\n", true, false, "x"},
		{"npm", "on:\n  release:\n  workflow_dispatch:\njobs:\n  p:\n    steps:\n      - run: npm publish\n", true, true, "x"},
	} {
		w, ok := heavyWorkflow("x.yml", c.body)
		if ok != c.ok || (ok && (w.Publishes != c.publishes || w.Name != c.title)) {
			t.Errorf("%s: got %+v %v, want ok=%v publishes=%v name=%s", c.name, w, ok, c.ok, c.publishes, c.title)
		}
	}
}

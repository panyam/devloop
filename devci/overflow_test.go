package devci

import (
	"strings"
	"testing"
)

func TestOverflowWorkflow(t *testing.T) {
	guarded := `name: Tests
on:
  pull_request:
    branches: [main]
  workflow_dispatch:
jobs:
  test:
    if: vars.CI_MODE != 'local' || github.event.pull_request.head.repo.fork || github.event_name == 'workflow_dispatch'
    runs-on: ubuntu-latest
    steps:
      - run: make ci-test
`
	for name, c := range map[string]struct {
		body string
		want bool
	}{
		"opted in":         {guarded, true},
		"no dispatch":      {strings.Replace(guarded, "  workflow_dispatch:\n", "", 1), false},
		"guard lacks it":   {strings.Replace(guarded, " || github.event_name == 'workflow_dispatch'", "", 1), false},
		"release workflow": {strings.Replace(guarded, "  pull_request:", "  release:", 1), false},
		"flow-style on":    {strings.Replace(guarded, "on:\n  pull_request:\n    branches: [main]\n  workflow_dispatch:\n", "on: [push, workflow_dispatch]\n", 1), true},
	} {
		if got := overflowWorkflow("test.yml", c.body); got != c.want {
			t.Errorf("%s: overflowWorkflow = %v, want %v", name, got, c.want)
		}
	}
}

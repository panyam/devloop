package devci

import "strings"

// overflowGuard is the clause a guarded job adds so a dispatched run runs in local mode:
//
//	if: vars.CI_MODE != 'local' || github.event.pull_request.head.repo.fork || github.event_name == 'workflow_dispatch'
const overflowGuard = "github.event_name == 'workflow_dispatch'"

// overflowWorkflow reports whether devci can send a run to the workflow file: it runs on pull
// requests or pushes, a dispatch can start it, it isn't a release workflow, and its local-mode
// guard lets a dispatched run through.
func overflowWorkflow(file, body string) bool {
	_, on := workflowOn(file, body)
	return on["workflow_dispatch"] && (on["pull_request"] || on["push"]) && !on["release"] &&
		strings.Contains(body, "vars.CI_MODE != 'local'") && strings.Contains(body, overflowGuard)
}

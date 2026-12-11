package agent

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/panyam/devloop/testhelpers"
	"github.com/stretchr/testify/assert"
)

// TestGracefulShutdown verifies that devloop can be gracefully shut down,
// properly stopping all running processes and cleaning up resources without
// leaving orphaned processes or hanging operations.
func TestGracefulShutdown(t *testing.T) {
	testhelpers.WithTestContext(t, 20*time.Second, func(t *testing.T, tmpDir string) {
		// Get the project root to build the binary correctly.
		originalDir, err := os.Getwd()
		assert.NoError(t, err)

		// Get the actual project root (parent of agent directory)
		projectRoot := filepath.Dir(originalDir)

		// 1. Build the devloop executable from the project root.
		buildCmd := exec.Command("go", "build", "-o", filepath.Join(tmpDir, "devloop"), ".")
		buildCmd.Dir = projectRoot // Ensure build runs in the project root.
		buildCmd.Stdout = os.Stdout
		buildCmd.Stderr = os.Stderr
		err = buildCmd.Run()
		assert.NoError(t, err, "Failed to build devloop executable")

		// 2. Change into the temporary directory for the test execution.
		err = os.Chdir(tmpDir)
		assert.NoError(t, err)
		defer os.Chdir(originalDir) // Ensure we go back.

		// 3. Setup test files inside the temporary directory.
		multiYamlPath := filepath.Join(tmpDir, ".devloop.yaml")
		triggerFilePath := filepath.Join(tmpDir, "trigger.txt")
		heartbeatFilePath := filepath.Join(tmpDir, "heartbeat.txt")

		hp, err := testhelpers.FindAvailablePort()
		assert.NoError(t, err)
		gp, err := testhelpers.FindAvailablePort()
		assert.NoError(t, err)
		httpPort, grpcPort := fmt.Sprint(hp), fmt.Sprint(gp)
		multiYamlContent := fmt.Sprintf(`
rules:
  - name: "Heartbeat Rule"
    lro: true  # This is a long-running process
    watch:
      - action: include
        patterns:
          - "trigger.txt"
    commands:
      - bash -c "while true; do echo \"heartbeat\" >> %s; sleep 0.1; done"
`, heartbeatFilePath)
		err = os.WriteFile(multiYamlPath, []byte(multiYamlContent), 0644)
		assert.NoError(t, err)

		// 4. Run devloop as a subprocess from within the temp directory.
		cmd := exec.Command("./devloop", "-c", ".devloop.yaml", "--http-port", httpPort, "--grpc-port", grpcPort, "-v")
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err = cmd.Start()
		assert.NoError(t, err, "Failed to start devloop process: %v\nStdout: %s\nStderr: %s", err, stdout.String(), stderr.String())

		// Log the process ID for debugging
		t.Logf("Started devloop process with PID: %d", cmd.Process.Pid)

		// 5. Verify server readiness.
		client := &http.Client{Timeout: 1 * time.Second}
		serverURL := fmt.Sprintf("http://localhost:%s/", httpPort)
		assert.Eventually(t, func() bool {
			resp, err := client.Get(serverURL)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			return resp.StatusCode == http.StatusNotFound
		}, 10*time.Second, 500*time.Millisecond, "HTTP server did not become reachable")

		// Give the watcher time to initialize
		time.Sleep(2 * time.Second)

		// Verify we're in the right directory
		cwd, _ := os.Getwd()
		t.Logf("Current working directory: %s", cwd)
		t.Logf("Trigger file path: %s", triggerFilePath)

		// 6. Trigger the rule and verify activity.
		err = os.WriteFile(triggerFilePath, []byte("trigger"), 0644)
		assert.NoError(t, err)

		// Log that we created the file
		if _, err := os.Stat(triggerFilePath); err == nil {
			t.Logf("Successfully created trigger file at %s", triggerFilePath)
		}

		var initialHeartbeatContent []byte
		assert.Eventually(t, func() bool {
			content, readErr := os.ReadFile(heartbeatFilePath)
			if readErr == nil && len(content) > 0 {
				initialHeartbeatContent = content
				return true
			}
			return false
		}, 5*time.Second, 100*time.Millisecond, "Timeout waiting for heartbeat file")

		// 7. Send SIGINT and verify graceful shutdown.
		log.Println("Sending SIGINT to devloop process...")
		err = syscall.Kill(cmd.Process.Pid, syscall.SIGINT)
		assert.NoError(t, err, "Failed to send SIGINT to devloop process")

		waitDone := make(chan error, 1)
		go func() {
			waitDone <- cmd.Wait()
		}()
		select {
		case err := <-waitDone:
			assert.NoError(t, err, "devloop process did not exit cleanly")
		case <-time.After(10 * time.Second):
			t.Fatal("Timeout waiting for devloop process to exit")
		}

		time.Sleep(500 * time.Millisecond)

		finalHeartbeatContent, err := os.ReadFile(heartbeatFilePath)
		assert.NoError(t, err)

		// Allow for a small number of additional heartbeats during graceful shutdown
		// The LRO manager needs some time to terminate the process
		maxAdditionalBytes := 50 // Allow ~5 extra heartbeats during shutdown
		assert.LessOrEqual(t, len(finalHeartbeatContent), len(initialHeartbeatContent)+maxAdditionalBytes,
			"Heartbeat file should not grow significantly after shutdown")

		// Verify heartbeats actually stop by checking no further growth
		time.Sleep(1 * time.Second)
		veryFinalContent, err := os.ReadFile(heartbeatFilePath)
		assert.NoError(t, err)
		assert.Equal(t, len(finalHeartbeatContent), len(veryFinalContent),
			"Heartbeat file should stop growing after shutdown completes")

		// An exited process has closed its listeners. Its ports are free again, so another process
		// may own them by now, and dialing them proves nothing.
		assert.True(t, cmd.ProcessState != nil && cmd.ProcessState.Exited(), "devloop process should have exited")

		t.Logf("Devloop process stdout:\n%s", stdout.String())
		t.Logf("Devloop process stderr:\n%s", stderr.String())
	})
}

// TestRuleRunnerShutdownTimeout verifies that RuleRunner.Stop() doesn't hang
// when TerminateProcesses() takes too long, addressing the SIGTERM handling issue
func TestRuleRunnerShutdownTimeout(t *testing.T) {
	testhelpers.WithTestContext(t, 15*time.Second, func(t *testing.T, tmpDir string) {
		// Create a rule that runs a long-running process
		configContent := `
settings:
  project_id: "shutdown-test"
  prefix_logs: false

rules:
  - name: "long-running"
    skip_run_on_init: false
    commands:
      - "sleep 10"  # Long running process that might not respond to SIGTERM quickly
`

		configPath := filepath.Join(tmpDir, ".devloop.yaml")
		err := os.WriteFile(configPath, []byte(configContent), 0644)
		assert.NoError(t, err)

		// Create orchestrator and rule runner
		orchestrator, err := NewOrchestrator(configPath)
		assert.NoError(t, err)

		// Start() blocks until shutdown, so run it in a goroutine
		go orchestrator.Start()
		defer orchestrator.Stop()

		// Get the rule runner
		ruleRunner := orchestrator.GetRuleRunner("long-running")
		assert.NotNil(t, ruleRunner)

		// Wait a bit for the process to start
		time.Sleep(1 * time.Second)

		// Verify the rule is running
		status := ruleRunner.GetStatus()
		t.Logf("Rule status: %s", status.LastBuildStatus)

		// Test that Stop() completes within a reasonable timeout
		startTime := time.Now()

		stopDone := make(chan error, 1)
		go func() {
			stopDone <- ruleRunner.Stop()
		}()

		select {
		case err := <-stopDone:
			duration := time.Since(startTime)
			assert.NoError(t, err)
			assert.Less(t, duration, 5*time.Second, "RuleRunner.Stop() should complete within 5 seconds")
			t.Logf("Stop completed in %v", duration)
		case <-time.After(6 * time.Second):
			t.Fatal("RuleRunner.Stop() hung - this indicates a SIGTERM handling issue")
		}
	})
}

// TestTerminateProcessesTimeout verifies that TerminateProcesses() doesn't hang indefinitely
func TestTerminateProcessesTimeout(t *testing.T) {
	testhelpers.WithTestContext(t, 10*time.Second, func(t *testing.T, tmpDir string) {
		// Create a simple rule with a command that might not respond well to signals
		configContent := `
settings:
  project_id: "terminate-test"
  prefix_logs: false

rules:
  - name: "test-rule"
    skip_run_on_init: true  # Don't auto-start
    commands:
      - "sleep 5"
`

		configPath := filepath.Join(tmpDir, ".devloop.yaml")
		err := os.WriteFile(configPath, []byte(configContent), 0644)
		assert.NoError(t, err)

		orchestrator, err := NewOrchestrator(configPath)
		assert.NoError(t, err)

		// Start() blocks until shutdown, so run it in a goroutine
		go orchestrator.Start()
		defer orchestrator.Stop()

		// Wait for event loop to be ready
		time.Sleep(200 * time.Millisecond)

		ruleRunner := orchestrator.GetRuleRunner("test-rule")
		assert.NotNil(t, ruleRunner)

		// Manually start execution
		ruleRunner.TriggerManual()

		// Wait for process to start
		time.Sleep(500 * time.Millisecond)

		// Test that TerminateProcesses completes within timeout
		startTime := time.Now()

		terminateDone := make(chan error, 1)
		go func() {
			terminateDone <- ruleRunner.TerminateProcesses()
		}()

		select {
		case err := <-terminateDone:
			duration := time.Since(startTime)
			assert.NoError(t, err)
			assert.Less(t, duration, 4*time.Second, "TerminateProcesses should complete within 4 seconds")
			t.Logf("TerminateProcesses completed in %v", duration)
		case <-time.After(5 * time.Second):
			t.Fatal("TerminateProcesses() hung - timeout mechanism failed")
		}
	})
}

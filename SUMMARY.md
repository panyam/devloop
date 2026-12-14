# Devloop Project Summary

This document summarizes the design, progress, and future plans for the `devloop` tool.

## 1. Project Vision & Core Idea

`devloop` is envisioned as a generic, multi-variant tool combining functionalities of `air` (Go's live-reloading tool) and `make` (a build automation tool). Its primary purpose is to act as an intelligent orchestrator for development workflows, especially within Multi-Component Projects (MCPs).

**Key Principles:**
- **Configuration-driven:** Behavior defined in `.devloop.yaml`.
- **Glob-based Triggers:** Actions initiated by file changes matching defined globs. Paths can be relative to the config file or absolute.
- **Unopinionated Actions:** The tool focuses on change detection and lifecycle management, not the semantics of the commands themselves. Commands can be any shell script.
- **Idempotency at Trigger Level:** Debouncing ensures a rule is triggered only once per set of rapid changes.
- **Robust Process Management:** Graceful termination of previously spawned processes (and their children) before re-execution.

## 2. Architecture & Operating Modes

`devloop` has evolved to a gRPC-based architecture to provide a robust and flexible API for monitoring and interaction. The API is defined in Protobuf (`protos/devloop/v1/agents.proto`) and exposed via a gRPC-Gateway, providing both gRPC and RESTful HTTP/JSON endpoints.

**Current Architecture:**
The system consists of three main components:
1. **Orchestrator**: File watching daemon that monitors changes and manages rule execution
2. **Agent Service**: gRPC service that provides API access to the orchestrator
3. **Main**: Entry point that coordinates both the orchestrator and agent service

**MCP (Model Context Protocol) Integration:**
As of 2025-07-07, devloop supports simplified MCP integration for AI-powered development automation. The MCP server is enabled with the `--enable-mcp` flag and runs as an HTTP handler alongside the gRPC gateway. Tools are auto-generated from protobuf definitions using protoc-gen-go-mcp. Uses modern StreamableHTTP transport (MCP 2025-03-26 spec) for maximum compatibility.

The tool can operate in three distinct modes:

1.  **Standalone Mode (Default):**
    *   This is the standard mode for individual projects.
    *   `devloop` runs as a single daemon, watching files and executing commands as defined in `.devloop.yaml`.
    *   It runs an **in-process gRPC server and gateway**, allowing you to interact with it via the gRPC or HTTP API (e.g., to check status or trigger rules from a script).
    *   MCP integration is available via the `/mcp` HTTP endpoint when enabled.

2.  **Agent Mode:**
    *   In this mode, the `devloop` instance connects as a client to a central `devloop` instance running in **Gateway Mode**.
    *   It registers itself and streams its logs and status updates to the central gateway. This is ideal for multi-project setups where you want a single point of control and observation.

3.  **Gateway Mode:**
    *   This instance acts as a central hub.
    *   It runs the gRPC server and gateway, but does not perform any file watching or command execution itself.
    *   Its primary role is to accept connections from multiple `devloop` instances running in **Agent Mode**, aggregate their logs and statuses, and provide a unified API for clients to interact with the entire project ecosystem.
    *   **Note**: Gateway mode is temporarily removed and will be reimplemented using the grpcrouter library for simplified proxy and reverse tunnel functionality.

## 3. Recent Architectural Simplification (v0.0.80)

**Major Architectural Changes:**
The system has been significantly simplified to remove unnecessary complexity while maintaining all core functionality:

1. **Removed Scheduler/Worker Components**: Previously used callback-based triggers with complex routing through Scheduler → WorkerPool. Now uses direct execution in RuleRunner.

2. **Channel-Based Event Loop**: Replaced callback chains with clean Go channel patterns:
   - `fileChangeChan`: File change events from watcher
   - `timerChan`: Debounce timer expiration
   - `killChan`: Process termination requests
   - `stopChan`: Graceful shutdown signals

3. **Enhanced Status Tracking**: 
   - Improved field names: `start_time` → `last_started`, `last_build_time` → `last_finished`
   - Added `last_error` field for detailed error reporting
   - Real-time status updates during execution

4. **Unified Execution Model**: All rules now execute directly in RuleRunner instead of being routed through separate execution engines.

## 4. Execution Flow (Standalone Mode)

1.  **Startup:** `devloop` reads `.devloop.yaml`. Relative `watch` paths are resolved to absolute paths based on the config file's location.
2.  **Server Start:** The combined gRPC server and gRPC-Gateway proxy is started in the background.
3.  **File Watching:** Per-rule file watchers monitor directories independently.
4.  **Event Processing:** File changes are sent to RuleRunner via channels (fileChangeChan).
5.  **Debouncing (per rule):** Channel-based debouncing with timer reset on file changes.
6.  **Action Execution (per rule):**
    *   Timer expiration triggers executeNow via timerChan.
    *   Direct command execution with real-time status updates.
    *   Process termination with SIGTERM → SIGKILL progression.

## 4. Key Technical Decisions

**Glob Pattern Matching:**
- Switched from `gobwas/glob` to `bmatcuk/doublestar` library for conventional glob behavior
- Pattern `**` now matches zero or more directories (following git, VS Code, and other tools' conventions)
- Example: `src/**/*.go` matches both `src/main.go` AND `src/pkg/utils.go`

**File Watching:**
- **Per-Rule Watchers (2025-08-19):** Each rule now manages its own fsnotify.Watcher instance
- Rules independently determine which directories to watch based on their patterns
- Eliminates union policy conflicts and enables better debugging
- File watcher starts from the project root (directory containing the config file)
- All relative patterns in config are resolved to absolute paths relative to the config file location
- This ensures consistent behavior regardless of where devloop is executed from

**Code Organization:**
- Core logic moved to `agent/` directory for better modularity
- `main.go` remains at project root as the entry point
- Utilities moved to `utils/` directory
- Clear separation between agent logic, gateway logic, and main application

## 5. Architecture Evolution

**Current Orchestrator Architecture (as of 2025-08-19):**
- **Per-Rule File Watching:** Each rule manages its own fsnotify.Watcher for independent file monitoring
- **Simplified Architecture:** Single orchestrator implementation with no version distinction
- **Separation of Concerns:** File watching moved to individual RuleRunners from centralized Orchestrator
- **RuleRunner Pattern:** Each rule has its own RuleRunner instance managing its lifecycle, debouncing, process management, and file watching
- **Agent Service Integration:** gRPC service provides API access to orchestrator functionality
- **Improved Process Management:** Platform-specific handling (Linux uses Pdeathsig, Darwin uses Setpgid) prevents zombie processes
- **Sequential Execution:** Commands within a rule execute sequentially with proper failure propagation (like GNU Make)
- **Gateway Preparation:** Architecture designed to support future grpcrouter-based gateway implementation
- **Simplified MCP Integration:** MCP server runs as HTTP handler using the same Agent Service

## 6. Configuration Enhancements

**Rule-Specific Settings:**
```yaml
rules:
  - name: "backend"
    debounce_delay: 1s    # Override default debounce
    verbose: true         # Enable verbose logging for this rule
    color: "blue"         # Custom color for this rule's output
    workdir: "./backend"  # Custom working directory
    disabled: true        # Skip this rule without removing config
    commands: [...]
```

**Shell Files & Reusable Commands:**
```yaml
settings:
  shell_files: ["./env.sh"]       # Sourced before every command
  commands:                        # Reusable named commands
    build-proto: "buf generate"
  reset_env: false                 # Cascade env between commands (default)

rules:
  - name: "proto-gen"
    shell_files: ["./proto-env.sh"]  # Rule-level shell files
    reset_env: true                   # Per-rule override
    commands:
      - "$build-proto"               # References settings.commands
```

Shell file env vars are captured once before the command loop (avoiding re-execution of non-idempotent scripts like token fetches). Env vars cascade between sequential commands by default (`reset_env: false`). Shell files are still sourced per-command for functions/aliases. Shell files are sourced with `.` under `sh`, which is dash on Debian and Ubuntu, so they must use POSIX syntax. The `reset_env` flag can be set globally or per-rule (rule overrides global).

**Global Defaults:**
```yaml
settings:
  default_debounce_delay: 500ms
  verbose: false
  prefix_logs: true
  prefix_max_length: 10
  color_logs: true              # Enable colored output
  color_scheme: "auto"          # Auto-detect terminal theme
  custom_colors:                # Custom color mappings
    backend: "blue"
    frontend: "green"
```

## 7. dagbump

`cmd/dagbump` and `dagbump/` ship a second tool in this repo: dagbump releases a set of
dependent repos in dependency order. It reads a manifest of clones, builds the Go and npm
dependency graph, and runs releases through a `dagbump.plan` file. The flow goes from `plan
--write`, through bump and notes filled by an agent (`notes --agent`, or `notes --next/--set`
from an agent already running), to `apply`. `dagbump status` reports what is unreleased,
lagging or dirty across the manifest, and `ignore_paths` keeps docs-only commits out of
it. `plan --vuln` seeds a plan from govulncheck and npm, pnpm
or yarn audit findings, and `apply` runs a check step after each dependency update. Repos can
share config through `extends:` presets, and the manifest can set release windows, freezes and
per-host tokens. Releases and PR mode reach GitHub through `gh` and GitLab through `glab`, behind
one `Forge` interface. A release can also run in two stages: `release --next-patch
--no-github-release` tags each green merge, and `publish` later creates the forge release that
starts the heavy release workflows. User docs are in `cmd/dagbump/README.md`.

## 8. forgemirror

`cmd/forgemirror` and `forgemirror/` copy GitHub repos to GitLab and Forgejo hosts once a day. GitHub
is the only source, and a sync refuses to overwrite a mirror ref whose commit GitHub never had.
The tool talks to the forges over their REST APIs, not through `glab`, since it needs repo
creation, visibility, default branches, branch protection and deletion. It has its own config
(`forgemirror.yml`) and shares nothing with dagbump. It ports `forge-mirror.sh` from the
dotfiles repo and keeps that script's cache layout (issue 71). User docs are in
`cmd/forgemirror/README.md`.

## 9. ciaffected

`cmd/ciaffected` and `ciaffected/` pick the CI groups and Go packages a change needs, so a PR run
skips what the change can't break (panyam/agni#2544). A repo declares its groups in
`ci/affected.yaml`. The tool maps each changed file to a group's globs or to its Go package, then
follows the import graph from `go list` to every importer, test imports and other modules included.
A file nothing claims, or a git or `go list` failure, selects everything, and a merge-queue batch
runs with `--all`. `replay` checks the map against past failed runs. A repo pins it with
`go run github.com/panyam/devloop/cmd/ciaffected@<tag>`. The contract is
`cmd/ciaffected/README.md`.

## 10. Progress & Next Steps

**Current Status (as of 2025-08-01):**
- ✅ All core functionalities fully implemented and tested
- ✅ **Simplified Single Orchestrator Architecture:** Removed version distinction and simplified codebase
- ✅ **Agent Service Integration:** New gRPC service provides API access to orchestrator
- ✅ **Fixed Rule Matching Logic:** Resolved critical bug where exclude patterns were ignored
- ✅ Process management issues resolved (no more zombie processes)
- ✅ Sequential command execution with failure propagation
- ✅ Cross-platform command execution (Windows, macOS, Linux)
- ✅ **Color-coded rule output with configurable schemes:** Fixed YAML parsing and TTY detection issues
- ✅ Rule-specific configuration for fine-grained control
- ✅ **Action-Based File Filtering:** Rules now properly respect include/exclude actions
- ✅ **Configurable Default Behavior:** Rule-level and global `default_action` settings
- ✅ All tests passing with simplified test infrastructure
- ✅ **Port Configuration & Auto-Discovery:** Updated defaults to avoid conflicts, added automatic port discovery
- ✅ **Gateway Mode Preparation:** Architecture ready for grpcrouter-based gateway implementation
- ✅ **Simplified MCP Integration:** MCP server integration completed:
  - **MCP as HTTP Handler:** Enabled with `--enable-mcp` flag, runs on `/mcp` endpoint
  - Auto-generated MCP tools from protobuf definitions using protoc-gen-go-mcp
  - **StreamableHTTP Transport:** Uses MCP 2025-03-26 specification for modern compatibility
  - **Stateless Design:** No sessionId requirement - compatible with Claude Code and other MCP clients
  - **Simplified Architecture:** Uses same Agent Service as gRPC API
  - Core tools: GetConfig, GetRule, ListWatchedPaths, TriggerRule, StreamLogs
  - Manual project ID configuration support for consistent AI tool identification
- ✅ **Non-Blocking Auto-Restart:** Fixed critical blocking issue in startup retry system
  - **Problem Fixed:** Auto-restart was blocking file watching, preventing responses to file changes during startup
  - **Solution:** Moved retry logic from orchestrator startup to background rule execution
  - **Non-Blocking Startup:** File watching starts immediately while rules initialize in background
  - **Background Retry Logic:** Rules retry startup failures using exponential backoff in background goroutines
  - **Critical Failure Handling:** Added `criticalFailure` channel for rules with `exit_on_failed_init: true`
  - **Preserved Features:** All existing retry configuration and logging preserved
  - **Test Fix:** Corrected `TestDebouncing` to use proper `skip_run_on_init: true` configuration
- ✅ **Startup Resilience & Retry Logic:** Comprehensive startup retry system with exponential backoff
  - **Exponential Backoff Retries:** Configurable retry logic for failed rule startup (default: 10 attempts, 3s base backoff)
  - **Graceful Failure Handling:** Rules fail independently without stopping devloop unless explicitly configured
  - **Configurable Exit Behavior:** `exit_on_failed_init` flag for critical rules that must succeed
  - **Comprehensive Logging:** Detailed retry attempt logging with next retry time and success notifications
  - **Backward Compatibility:** Default behavior allows devloop to continue running despite startup failures

**Streaming Logs Overhaul (2026-03-05):**
- **Single-Poller-Per-Rule with Fan-Out (LogBroadcaster):** Replaced per-client file polling with a single `LogBroadcaster` per rule. New files: `utils/ring_buffer.go` (circular buffer for history), `utils/log_source.go` (`LogSource` interface + `FileLogSource` with truncation detection), `utils/log_broadcaster.go` (poller goroutine with fan-out to subscribers). Added `last_n_lines` field to `StreamLogsRequest` proto for history replay on connect. Fixed `finishedRules` bug where rules were stuck in finished state after re-run.

**Major Bug Fixes:**
- **RuleRunner Test Suite Fixes (2026-03-04):** Fixed 6 bugs in RuleRunner and associated tests
  - `Stop()` hang when eventLoop never started: added `started atomic.Bool` to skip `<-stoppedChan` wait
  - Inverted success/failure: `executeNow()` defer set "FAILED" on `err==nil`, swapped conditions
  - Shutdown tests called `orchestrator.Start()` synchronously (blocks forever), changed to `go orchestrator.Start()`
  - Double-close panic on `stopChan`: added `stopped atomic.Bool` with `Swap(true)` for atomic test-and-set
  - Debounce acted as rate limiter: event handler executed immediately on first event if time since last start exceeded debounce, changed to defer all file events to ticker-based execution after quiet period
  - `TestRelativePathPatterns` fragile timing: replaced fixed `time.Sleep` with `assert.Eventually` polling to handle ticker-based debounce timing
- **Directory Watching Logic (Critical):** Fixed shouldWatchDirectory ignoring FIFO order and exclude patterns (2025-08-18)
  - Before: Directory watching ignored pattern order and action types, causing massive over-watching of excluded directories
  - Root Cause: `patternCouldMatchInDirectory` was too permissive - specific files like `buf.yaml` incorrectly matched unrelated directories like `web/node_modules`
  - After: Respects FIFO order within each rule (first pattern match wins), distinguishes specific files from glob patterns, implements union policy across rules
  - Impact: Exclude patterns like `node_modules/**` now work correctly, reducing watched directories from ~8,000 to ~50 and dramatically improving performance
- **Rule Matching Logic (Critical):** Fixed orchestrator ignoring `Action` field in matchers
  - Before: Exclude patterns matched but still triggered rules
  - After: Exclude patterns properly skip rule execution
  - Impact: Projects with exclusion patterns now work correctly
- **Port Configuration & Auto-Discovery (Critical):** Eliminated most common startup failure cause
  - Before: Default ports 8080/50051 frequently conflicted with other services
  - After: New defaults 19080/19051 with --auto-ports flag for automatic conflict resolution
  - Impact: `devloop` now starts reliably without manual port configuration
- **Architecture Simplification (Critical):** Removed complexity from dual orchestrator implementations
  - Before: Complex factory pattern with V1/V2 switching
  - After: Single orchestrator implementation with Agent Service wrapper
  - Impact: Cleaner codebase and easier maintenance
- **MCP Integration Simplification (Enhancement):** Streamlined MCP server implementation
  - Before: Complex MCP mode with separate service management
  - After: Simple HTTP handler using existing Agent Service
  - Impact: Easier maintenance and better integration with core functionality
- **Startup Resilience Enhancement (Critical):** Added comprehensive retry logic for startup failures
  - Before: Devloop quit entirely if any rule failed during startup, preventing development workflow
  - After: Rules retry with exponential backoff (3s, 6s, 12s...), devloop continues running even with failed rules
  - Impact: Major usability improvement - eliminates frustration of devloop quitting on transient startup failures
- **Non-Blocking Auto-Restart Fix (Critical):** Fixed auto-restart blocking file watching behavior
  - Before: Auto-restart blocked file watching startup, preventing response to file changes during rule initialization
  - After: File watching starts immediately while rules initialize in background with retry logic
  - Impact: File changes now trigger during startup, enabling continuous development workflow
- **Color Scheme Prefix Fix (Enhancement):** Fixed color configuration parsing and TTY detection
  - Before: Color schemes not working on prefixes despite `color_logs: true` configuration due to YAML parsing and TTY detection issues
  - After: Proper YAML-to-protobuf parsing for color fields and global TTY control instead of per-subprocess checks
  - Impact: Rule prefixes now display in configured colors with proper ANSI codes for enhanced visual distinction
- **Subprocess Color Suppression Fix (Enhancement):** Fixed devloop suppressing colors from subprocess output
  - Before: Subprocess tools (npm, go test, etc.) output appeared in black and white while devloop prefixes were colored
  - After: Decoupled devloop's color control from subprocess color decisions, added environment variables for color detection
  - Impact: Full color preservation - npm errors show in red, success in green, while devloop prefixes maintain their colors

**Current Architecture Strengths:**
- **Unified WorkerPool Architecture (2025-08-21):** Simplified single-execution system for all job types
- **Clean Separation of Concerns:** RuleRunner (watching/debouncing), Scheduler (routing), WorkerPool (all process management)
- **Intelligent Process Management:** Debounce-aware killing with manual trigger bypass for immediate restart
- **Global Concurrency Control:** Single `max_parallel_rules` setting applies to all jobs
- **Status Callback Architecture:** Execution engines update RuleRunner status via clean callback interface
- **Simplified Single Implementation:** Single orchestrator implementation with no version complexity
- **Correct Pattern Matching:** First-match semantics with proper action-based filtering
- **Agent Service Integration:** Clean gRPC service layer providing API access to orchestrator
- **Streamlined MCP Integration:** MCP runs as HTTP handler using existing Agent Service
- **Auto-generated MCP Tools:** Leverages protoc-gen-go-mcp for automatic tool generation from protobuf
- **Modern MCP Transport:** StreamableHTTP (2025-03-26) for stateless, serverless-ready deployment
- **Universal Client Compatibility:** Works with Claude Code, Python SDK, and other MCP implementations
- **Port Conflict Resolution:** Automatic port discovery eliminates common startup failures
- **User-Friendly Defaults:** Non-conflicting default ports (19080/19051) for seamless operation
- **Modular Design:** Clear separation between file watching (Orchestrator) and API access (Agent Service)
- **Gateway Ready:** Architecture prepared for future grpcrouter-based gateway implementation
- **Comprehensive Testing:** 57% test coverage with dedicated LRO and integration tests
- **Cross-Platform Support:** Works reliably on Windows, macOS, and Linux
- **Flexible Configuration:** Rule-level and global configuration options

**Next Steps:**
- ✅ Orchestrator simplification completed
- ✅ Rule matching logic fixed
- ✅ Port configuration & auto-discovery implemented
- ✅ Agent Service integration completed
- ✅ MCP integration simplified and working
- ✅ **CLI Restructuring with Cobra (2025-07-07):** Complete refactoring to modern CLI structure
  - **Professional CLI Experience:** Replaced flag-based CLI with Cobra framework
  - **Subcommand Architecture:** Added client commands for interacting with running server
  - **Default Behavior:** `devloop` starts server, subcommands act as client
  - **Signal Handling Fix:** Resolved Ctrl-C interrupt issues in server mode
  - **Code Organization:** Modular structure with `cmd/`, `server/`, `client/` packages
- ✅ **Project Initialization Command (2025-08-07):** Added `devloop init` for quick project bootstrapping
  - **Profile-Based Configuration:** Embedded YAML templates for common project types (Go, TypeScript, Python Flask)
  - **Multiple Profile Support:** Create multi-service configurations with single command (`devloop init go ts py`)
  - **Smart Aliases:** Convenient shortcuts (`go` for `golang`, `ts` for `typescript`, `py` for `python`)
  - **Flexible Output:** Customizable file location and force overwrite options
  - **Zero Dependencies:** All profiles embedded in binary using `//go:embed`
  - **Extensible Architecture:** Easy addition of new profiles by creating YAML files in `cmd/profiles/`
- ✅ **Watcher Robustness & Pattern Resolution Fix (2025-07-08):** Fixed critical pattern resolution and watcher reliability issues
  - **Workdir-Relative Patterns:** Patterns now resolve relative to rule's working directory instead of project root
  - **Dynamic Directory Watching:** Added support for directories created/deleted after startup
  - **Pattern-Based Exclusions:** Replaced hard-coded exclusions with intelligent pattern-based logic
  - **Cross-Rule Isolation:** Rules with different workdirs now properly isolate their pattern matching
  - **Comprehensive Testing:** Added tests for workdir-relative patterns and pattern resolution
- ✅ **Event-Driven LRO Architecture (2025-08-20):** Revolutionary dual-execution system implementation
  - **Problem Solved:** Long-running processes (dev servers) were blocking semaphore slots, preventing short-running jobs (builds/tests)
  - **Solution Implemented:** Dual-execution architecture with intelligent job routing based on `lro: true/false` flag
  - **New Components Created:**
    - **Scheduler:** Event-driven routing component that receives TriggerEvents and routes to appropriate execution engine
    - **LROManager:** Dedicated manager for long-running processes with proper process replacement and lifecycle management
    - **TriggerEvent:** Clean messaging system between RuleRunner and Scheduler
    - **Status Callbacks:** Execution engines update RuleRunner status via clean callback interface
  - **Architecture Benefits:**
    - **No Semaphore Blocking:** LRO processes run unlimited concurrency, don't consume worker semaphore slots
    - **Clean Separation:** RuleRunner focuses on file watching/debouncing, Scheduler handles execution routing
    - **Process Replacement:** LRO processes are properly killed and restarted on file changes with port cleanup
    - **Graceful Termination:** Proper SIGTERM → SIGKILL progression with 5-second grace period
    - **Status Consistency:** Single source of truth for rule execution state in RuleRunner
  - **Testing Achievement:** Added comprehensive test suite with 57% coverage including LRO lifecycle and integration tests
  - **Configuration Enhancement:** Added `lro: true/false` field to protobuf and YAML with proper parsing
- ✅ **Per-Rule File Watchers (2025-08-19):** Fundamental architecture improvement to eliminate rule conflicts
  - **Independent Watchers:** Each rule now has its own fsnotify.Watcher instance for complete isolation
  - **No More Union Policy:** Eliminated complex union policy that caused rule watching conflicts
  - **Better Debugging:** Enhanced logging shows which rule/pattern causes directory skipping
  - **Resource Efficiency:** Benchmarked ~2-5KB memory overhead per watcher (minimal impact)
  - **Cleaner Configuration:** Rules can't interfere with each other's file watching requirements
  - **New Watcher Class:** Created dedicated `agent/watcher.go` for manageable file watching logic
- Implement grpcrouter-based gateway mode
- Add comprehensive tests for the gRPC API endpoints
- Enhance Agent Service with streaming capabilities
- Add distributed logging and monitoring for gateway mode
- Consider adding streaming log support to MCP tools

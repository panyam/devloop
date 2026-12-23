# Devloop Release Notes

## [v0.9.6] - 2026-12-22

## Merged

- #152 Check for build artifacts with local-ci check-binaries
- #150 dagbump push: skip the push when nothing was pinned and HEAD is on origin
- #149 devci: page the run list, 100 runs a page
- #147 dagbump dev release: get a repo's dev work onto main, then release up to it
- #146 dagbump dev tag: tag a repo in dev mode as a -dev prerelease over its pins
- #145 dagbump push: push a clone's dev branch before pinning, and add the top-level command
- #144 dagbump apply: release from a clean tree, resume a half-done release, skip the proxy wait for private repos
- #142 dagbump: list a project's dev-mode dependents, and keep dev-mode plans to the repo
- #141 dagbump dev on: give a repo its own worktree of a clone it can't share
- #139 devci: send a run to GitHub Actions when the local queue backs up
- #137 devci: install -workers, and a per-repo cap
- #136 dagbump dev: share clone links between repos in dev mode
- #134 dagbump dev on: link clones' own sibling deps, and print a grouped summary
- #132 dagbump dev: a pre-push guard, and -dev prereleases for npm links

## Commits

- dagbump plan: warn about an npm update to a version npm doesn't serve (c48f8b3)
- dagbump dev check: say "pull it" when origin has a newer release than a clone (8120035)
- dagbump dev check: count from the repo's vX.Y.Z tags, and clip the dev push steps (86d3e32)
- dagbump dev check: say why a push stopped, and give the command for each way on (51a3de4)
- devci: drop a branch's runs once its PR merges or closes (eeeb742)
- devci install takes -per-repo (38ee191)

## [v0.9.0] - 2026-12-17

This release adds dagbump dev mode. A repo can build against local clones of the projects it depends on, so a change in a library shows up without tagging and releasing it first. It also stops a watched binary from restarting its own rule on macOS.

Added
- `dagbump dev on` links a repo to the local clone of every manifest project below it. Go links go in an untracked go.work, or dev.go.work when the repo tracks its own. npm links replace the installed node_modules entries. No tracked file changes. `--to name=folder` links one project to another worktree (issue 128, PR 129).
- `dagbump dev off` removes the links, and `dagbump dev status` shows each linked clone's HEAD, and whether it moved, has uncommitted changes, or is pushed (PR 129).
- `dagbump dev push` pins the Go requires on clones that moved since dev on to their pushed HEADs, commits "Pin dev deps" and pushes. When one picked clone requires another, it pins and pushes the requiring clone first. `--only` and `--all` pick the clones. `dagbump dev off --pin` pins without pushing (PR 129).
- `dagbump dev off --release` writes a plan that releases the moved clones up to the repo (PR 129).
- `dagbump plan --to <project>` keeps a plan to that project and what it depends on, leaving other dependents out (PR 129).
- `dagbump dev watch` runs each linked npm package's watch, dev or build:watch script until stopped (issue 130, PR 129).
- `dagbump dev on` warns when the repo and a linked clone would load two copies of a peer such as solid-js (issue 130, PR 129).
- devloop sets GOWORK for rule commands when it finds a dev.go.work between the project root and the git root (issue 130, PR 129).

Changed
- `dagbump release` refuses a unit that requires a pseudo-version of a manifest module, and `dagbump plan` releases that module first (PR 129).
- `dagbump apply` runs each project in the clone its plan was written from, when that differs from the manifest's (issue 130, PR 129).

Fixed
- On macOS, running a watched binary or reading a watched source no longer triggers its rule. A chmod-only event counts only when the file's modification time moved, so touch still triggers (issue 126, PR 127).

## [v0.8.16] - 2026-12-14

This release adds ciaffected. A repo can use it to run only the CI groups and Go packages a change touches. agni pins it by tag for panyam/agni#2544.

### Added

- `cmd/ciaffected` reads a repo's `ci/affected.yaml` and the changed files, then prints the CI groups and Go packages the change needs, each with its reason (PR 124).
- The Go import graph comes from `go list -e` for each module, including test imports and imports across modules. A package that imports a changed package is selected too. A file belongs to the package in its own folder or its `testdata` (PR 124).
- `--github-output` writes the selection as step outputs (`<group>`, `go_pkgs`, `go_pkgs_<module>`), so a job's `if:` can skip and `go test` can take the package list (PR 124).
- `--all` selects everything, for a merge-queue batch or the default branch. A file the map doesn't claim also selects everything, and so does a git or `go list` failure. A broken map exits 2 (PR 124).
- `ciaffected replay` checks the map against a fixture of past failed runs. It exits 1 when the map would have skipped a group that failed (PR 124).

## [v0.8.7] - 2026-12-10

This release only moves devloop to the latest gocurrent.

Dependencies
- github.com/panyam/gocurrent v0.1.5 -> v0.1.7. gocurrent changed only its CI and its toolchain pin, and its API is unchanged.

## [v0.8.4] - 2026-12-10

## Merged

- #108 dagbump: a release from a detached HEAD counts the commits HEAD has
- #107 dagbump publish adds the version's changelog entry
- #106 devci: tag-next's result sees a tag on the green commit itself
- #104 make tag-next: tag the next patch after each green merge

## [v0.8.2] - 2026-12-10

A patch release for devci's `make tag-next`, after the first real runs in massrelay and oneauth.

Fixed
- devci skipped CI on a release commit only when the folder it was pushed from still existed. `tag-next` pushes from devci's own worktree, which is gone by the time the run lands, so massrelay's version commit ran full CI. The skip and `tag-next` now use another clone when a run's folder is gone (PR 105).
- The tag result finds a version tag below the new head, as oneauth's release leaves it, instead of saying no version tag was pushed (PR 105).

Run `devci install` after updating.

## [v0.8.1] - 2026-12-10

A patch release so devci can tag each green merge with `make tag-next`.

Added
- `dagbump release --branch <name>` releases from a HEAD detached at `origin/<name>`, as in devci's tag-next worktree, and refuses any other detached HEAD (PR 102).

Fixed
- devci skips a run on the default branch when every commit since a passed run starts with `release: `, such as the version commit `make tag-next` pushes and oneauth's commit that restores in-repo replaces. These ran full CI again before (PR 102).

A repo's target:

```make
tag-next:
	go run github.com/panyam/devloop/cmd/dagbump@v0.8.1 release --next-patch --no-github-release --allow-lagging --branch $(LOCAL_CI_BRANCH)
```

Run `devci install` after updating.

## [v0.8.0] - 2026-12-10

This release adds devci's /tree page: dagbump's graph of every repo, with each repo's CI.

Added
- http://localci:7317/tree draws every unit in dagbump's manifest in release waves, with each repo's CI on top. Each unit gets a dot for its newest main run, and its panel lists the main and heavy runs, runs in flight, open PRs, and PRs merged but not released. `failing` and `in flight` filters sit beside dagbump's own, and Fetch runs `git fetch --tags` in every clone. The page refreshes every 5 seconds (PR 97).
- `devci serve -manifest` and `-tree-every`. `devci install` writes the dagbump manifest it found into the login item, since launchd doesn't see the shell's `DAGBUMP_MANIFEST` (PR 97).

Changed
- `dagbump list --html`'s page moved into the `dagbump/graphview` package, so devci serves the same page. Its output is unchanged apart from empty hooks (PR 97).

Run `devci install` after updating to restart the daemon with /tree.

## [v0.7.0] - 2026-12-10

This release adds devci, the local-ci daemon, which moved here from panyam/ci-actions with its history.

Added
- `devci` runs local-ci in the background for every repo on the machine. In `CI_MODE=local`, ci-actions's pre-push hook hands it each pushed commit. It runs CI, posts `ci/local` and a check run, watches default branches, tags releases, and serves a dashboard at http://127.0.0.1:7317. It was `local-ci-serve` in ci-actions up to v0.5.1 (PR 95).
- `devci install` copies the binary into `~/.cache/local-ci/serve/bin` and starts it at login on macOS. It replaces local-ci-serve's launch agent and keeps its state, port and GitHub App. `devci status`, `devci stop` and `devci serve` replace ci-actions's `serve.sh` (PR 95).
- `make install-devci` installs devci (PR 95).

Install with `go install github.com/panyam/devloop/cmd/devci@v0.7.0`, then run `devci install`.

## [v0.6.2] - 2026-12-09

A fix release so dagbump plans from origin's tags, stops a release whose version moved after the plan, and reads a package listed in both peer and dev dependencies the same way on every run.

Fixed
- `dagbump plan` fetches origin's tags into every clone before it reads versions, so a release made from another clone shows as the unit's current version. A clone that fails to fetch gets a warning (PR 86, issue 85).
- `dagbump apply` refuses a release unit whose newest tag moved since the plan, before it commits anything. It used to release a new version above the moved tag without an error (PR 86, issue 85).
- A package in both `peerDependencies` and `devDependencies` keeps both ranges. dagbump judges lag by both and raises both in an update. Before, it read one of the two at random, so the same repo could lag on one run and not the next (PR 88, issue 87).

## [v0.6.1] - 2026-12-09

A fix release for two dagbump failures seen in a release cascade, plus a gocurrent update.

Fixed
- dagbump no longer fails every fetch in a repo whose CI moves a rolling tag such as `latest`. It takes a moved non-version tag from origin and refuses a version tag that differs from origin's. Plan, status and preflight all fetch this way (PR 80).
- dagbump's dependency update now commits files its build check creates, such as new content-hashed bundle chunks. Files that were untracked before the update stay out of the commit (PR 80, chakra issue 511).

Dependencies
- github.com/panyam/gocurrent v0.1.4 -> v0.1.5

## [v0.6.0] - 2026-12-08

This release makes a dagbump cascade survive three failures from the 2026-12-06 run: old go vet findings, an npm publish that failed after the push, and a stale pnpm login.

### Added

- `dagbump release <unit> --resume` finishes a release whose tags are already on origin. It reads the tags, packages and notes from git, skips a package npm already serves, then waits for the proxy and creates the GitHub release (issue 76, PR 78).
- `apply` resumes a `failed` unit whose planned tag is on origin, where it used to refuse the moved repo (issue 76, PR 78).
- `release` runs `npm whoami` or `pnpm whoami` before it writes anything, and `apply` runs it for every npm release before its first unit. The error names pnpm's own auth config, which shadows `~/.npmrc` (issue 77, PR 78).
- `--otp` and the manifest's `npm_otp_cmd` pass a one-time code to each npm publish (issue 77, PR 78).
- A `vet:` field in `.dagbump.yaml` picks the vet mode: `baseline` (the default), `strict` or `off` (issue 75, PR 78).

### Changed

- A Go dependency update fails only on go vet findings it adds. Findings from before the update print as a warning. In this mode `go test` runs with `-vet=off`. Set `vet: strict` to keep the old behaviour (issue 75, PR 78).

### Fixed

- Tags that carry notes keep their markdown headings. git dropped lines such as `### Changed` as comments, and the v0.5.1 tag lost both of its headings (PR 78).

## [v0.5.1] - 2026-12-05

This release fixes two problems from forgemirror's first nights. New GitLab mirrors could get a dependabot branch as their default, and the nightly launchd job ran during a sleeping Mac's brief dark wake with no network.

### Changed

- `forgemirror --install` now starts the job every hour with `--daily`. `--daily` syncs only when no clean full run finished in the last 20 hours, and only when github.com and every target host resolve. A run that loses the network partway doesn't count as clean, so the next hourly start tries again (PR 74).

### Fixed

- A sync sets each mirror's default branch to GitHub's. GitLab and Forgejo make the first branch pushed the default, and refuse to delete it, so `push --prune` failed on those mirrors (PR 74).

## [v0.5.0] - 2026-12-04

This release adds forgemirror, a second command that mirrors GitHub repos to GitLab and Codeberg every night. It replaces the forge-mirror.sh script from the dotfiles repo and keeps that script's cache files, so it picks up from the script's state.

### Added

- `forgemirror` copies each owner's non-fork GitHub repos to GitLab and to Forgejo hosts such as Codeberg, with a `public_only` option per target. It creates missing mirrors up to `max_new` per run, pushes changed refs 25 per push, and syncs `jobs` repos at a time. Install it with `make install-forgemirror`, and schedule it daily with `forgemirror --install` (issue 71, PR 72).
- A sync skips a mirror whose ref points at a commit GitHub never had, and notifies. `--overwrite` with `--only` syncs it anyway (issue 71, PR 72).
- `forgemirror --status` prints the last run, counts per target, diverged mirrors and mirrors not synced in two days. With `--only` it compares each ref with GitHub, live (issue 71, PR 72).
- A sync deletes a mirror when GitHub answers 404 for its repo, or when the repo was renamed to a mirrored name. A `public_only` target loses mirrors of repos that turned private. It deletes only the mirrors it created, and none when more than `max_delete` are due (issue 71, PR 72).

## [v0.4.1] - 2026-12-03

This release lets dagbump ignore commits that only change docs, so a checkpoint commit no longer makes a repo look due for a release.

### Added

- `ignore_paths` in the manifest and in a repo's `.dagbump.yaml`: globs relative to each repo's root. A commit counts as unreleased only when it touches a file outside them, in `status`, `plan --changed` and the module choice under `versioning: changed`. There is no default (issue 69, PR 70).

## [v0.4.0] - 2026-12-02

This release adds shared config and release controls to dagbump, and lets it release repos on GitLab.

### Added

- `version_files` takes `{file, match}` entries. `match` is a Go regex with one capture group, and a release replaces that group in every match, so a version in a Dockerfile, a Helm chart or a doc moves with the release (issue 39, PR 58).
- `extends:` in `.dagbump.yaml` merges preset files under the repo's config. Mappings merge key by key, and any other field the repo sets replaces the preset's. The plan file records a hash of each preset, and `apply` refuses a unit whose preset changed since the plan (issue 38, PR 60).
- `release_windows` and `freeze` in the manifest. `apply` and `release` stop outside every window or on a frozen unit, and leave the unit pending. `--ignore-window` overrides a window but not a freeze (issue 40, PR 62).
- `apply --max-releases N` stops before the next release once N units released in the run. A rerun goes on (issue 40, PR 62).
- `signing: {tags, commits}` in `.dagbump.yaml` signs dagbump's tags and commits with the key in your git config (issue 44, PR 64).
- `publish.npm_provenance` adds `--provenance` to a direct npm publish, and `plan` warns where it cannot work (issue 44, PR 64).
- `hosts.<host>.token_cmd` in the manifest gives gh or glab a token for repos on that host (issue 42, PR 65).
- GitLab support through `glab`: releases, and PR mode through merge requests and their pipelines. gitlab.com is detected, and `hosts.<host>.forge: gitlab` marks a self-hosted GitLab (issue 43, PRs 66 and 68).

### Changed

- The Go proxy wait sends credentials from `$NETRC` or `~/.netrc`, and stops at once on a 401 or 403 instead of polling until the timeout (issue 42, PR 65).

### Fixed

- A project whose `.dagbump.yaml` fails to load is no longer silent. `release` and `plan` name the config error, `list` shows it, `status` counts a clone warning, and the plan file lists it under `not_loaded` (issues 39 and 57, PRs 58 and 59).

## [v0.3.3] - 2026-12-02

This release keeps pnpm security fixes inside the installed major, and commits the overrides file they need.

### Fixed

- `plan --vuln` drops a pnpm advisory whose fix needs a new major, or that names no fixed version, and prints a note instead. Each installed version of a package is judged on its own (issue 55, PR 56).
- `apply` writes pnpm security fixes as overrides in `pnpm-workspace.yaml`, one per package and caret range, instead of running `pnpm audit --fix`. The fix commit adds the file when it is new, and the update stops on pnpm 9 and earlier (issue 55, PR 56).
- yarn v1 treats a fix from 0.x to the next 0.y as a new major, as npm's caret does (PR 56).

## [v0.3.2] - 2026-12-01

This release adds security releases to dagbump: plan --vuln seeds a plan from vulnerability findings, and apply checks every dependency update before it commits.

### Added

- `dagbump plan --vuln` scans each manifest repo with govulncheck and npm, pnpm or yarn audits, and seeds the plan with the units that have findings. `--vuln-severity` sets the lowest npm advisory severity, moderate by default (issue 41, PR 52).
- Units with security findings sort first in their wave, and their commit subject names the advisory IDs (PR 52).
- yarn v1 and yarn 2+ audits for `plan --vuln`. yarn v1 fixes direct dependencies only, and reports transitive advisories as notes (issue 53, PR 54).
- The plan file lists folders the scan could not read under `not_scanned`, and `apply` prints their count (issue 53, PR 54).
- `apply` runs a check step after each dependency update, with `CI=true`. `--check-level` picks `test` (the default) or `build` (issue 25, PR 51).

## [v0.3.1] - 2026-12-01

This release lets npm-only apps join a dagbump plan when their package.json is private.

### Added
- `npm_dev_deps` in `.dagbump.yaml` sets whether devDependencies pull a unit into a plan. Apps default to true and libraries to false (PR 50).

### Fixed
- An app whose package.json is private now joins a plan through its npm dependencies (issue 49, PR 50).
- The `plan --write` summary counts only the release units still missing a bump or notes (PR 50).

## [v0.3.0] - 2026-12-01

This release lets dagbump land its commits through pull requests, report the state of every repo to a pinned issue, and warm the Go proxy without tripping GitHub's rate limits.

### Added
- PR mode for `apply`, `update` and `release` (`--pr`, `--pr-timeout`, or `pr: true` and `pr_timeout` in `.dagbump.yaml`). The commits go through a PR, dagbump waits for its checks and merges it with a merge commit, and only then pushes the tags (PR 46).
- `dagbump status --fetch` fetches every clone first, and warns when a clone is behind its origin (PR 45).
- `dagbump status --post owner/repo[#N]` writes the report to a pinned "dagbump status" issue, creating it when needed. `--dry-run` prints the gh commands (PR 45).
- The status report ends with the next command to run (PR 45).

### Changed
- The Go proxy wait asks for one module at a time, root first and then in in-repo dependency order, and backs off from 15s to 1m between polls (PR 48).
- `gh release create` now runs after the proxy wait, on both release paths. A repo can run tag CI on `release: published` and find every module served. On a proxy timeout the release is still created before the error is reported (PR 48).
- A dry run prints the order the proxy wait would warm the modules in (PR 48).

## [v0.2.0] - 2026-11-30

This minor release closes the gaps the November 30 cascade hit in dagbump. It adds `dagbump status` for a weekly view of what needs releasing, and lets an agent that is already running write the release notes itself.

### Added
- `dagbump status` reports libraries with unreleased commits (most first), units lagging a dependency, each clone's warnings, and the waves `plan --changed` would release. `--markdown` prints it for a GitHub issue, and `--json` gives the data (PR 33, issue 32).
- `dagbump plan --write --carry <old plan>` rewrites a plan after a repo moves. It keeps bump, version, notes, only and skip for units still at the same version, and warns about commits added since. Units the old plan skipped stay skipped, and their dependents no longer wait on them (PR 28, issue 27).
- `dagbump notes --next`, `--prompt <unit>` and `--set <unit>` let an agent already driving the cascade take each unit's prompt and hand back its reply. `--agent` uses the same prompt (PR 31, issue 30).
- The notes prompt carries `counted_commits`, which leaves out dependency bumps and `docs:`/`chore:` commits, and asks for at least a minor bump above 10 (PR 31).
- `version_files` takes `file.json:dotted.key`, such as `docs/content/SiteMetadata.json:version`, and changes only that string in the file (PR 28).

### Changed
- `release` and `apply` wait after the push until the Go module proxy serves each tagged module, so a dependent's CI does not cache a 404 for hours. `--proxy-wait` sets the limit (default 10m, 0 skips). It reads your `GOPROXY` and skips modules matching `GOPRIVATE` or `GONOPROXY`. Releases through make targets wait too (PR 28, issues 27 and 29).
- `notes` leaves skipped units out of `planned_versions` and `waits_for` (PR 28).

### Fixed
- With `strip_replaces`, the tagged commit no longer keeps a replace that the release's pin step or a `pre_tag` hook added, so `go install <module>@V` works (PR 35, issue 34).
- The update build check runs `go build -o /dev/null ./...`, so it no longer writes a binary that can collide with a folder of the same name (PR 26).
- `pnpm add` at a pnpm workspace root now passes `-w` (PR 26).

## [v0.1.5] - 2026-11-29

This patch release fixes dagbump's build check in repos that commit a `go.work` file, and leaves zero pseudo-version requires alone at a release. It also moves devloop to gocurrent v0.1.4.

### Fixed
- dagbump now runs its go commands with `GOWORK=off`. In a repo that commits a `go.work`, the build check used to run in workspace mode and fail, because workspace mode refuses `-mod=mod`. The check now builds against the `go.mod` requires, so it uses the released dependencies (PR 22).

- At a release, a follower module whose require of a tagged module is Go's zero pseudo-version (`v0.0.0-00010101000000-000000000000`, which `go mod edit` writes beside a replace) keeps that require, as a `v0.0.0` require already did (PR 23).

### Dependencies
- github.com/panyam/gocurrent v0.1.3 -> v0.1.4

## [v0.1.4] - 2026-11-21

devloop v0.1.4 fixes a dagbump release failure on followers whose replace names a version, and builds with go1.26.11.

### Fixed
- `dagbump release` stopped at `go mod tidy` when a follower had `replace M vOld => ../`. That replace only covers vOld, so once the release pinned M at the new version, tidy looked up the untagged version online. dagbump now rewrites the replace without its version, keeping the same folder (PR 20, issue 19).
- `dagbump update` waits for the published version when a local replace names an older one, since the replace no longer applies (PR 20).

### Changed
- `dagbump list` warns separately about a local replace that names a version, because it stops applying once the require moves past it (PR 20).
- `go.mod` sets `toolchain go1.26.11`, so CI and govulncheck use a patched standard library. The minimum Go version stays 1.26.0 (PR 18).

### Dependencies
- gocurrent v0.1.2 to v0.1.3 (PR 21).

## [v0.1.3] - 2026-11-21

devloop v0.1.3 fixes `shell_files` on Linux and three ways shutdown could hang or leave processes behind.

### Fixed
- `shell_files` failed on Linux with exit 127. The source prefix used `source`, which `sh` lacks on Debian and Ubuntu. It now uses `.` (PR 14).
- Shutdown could hang when a file event arrived while devloop was stopping. The watcher blocked sending the event after the rule's event loop had exited (PR 14).
- Shutdown could deadlock when a matched file was removed, or a directory created, while the watcher was stopping (PR 16).
- A rule could start its next command after shutdown began, leaving an orphaned process (PR 14).

### Added
- CI runs `make test` on pushes and PRs, and govulncheck runs weekly and on each tag (PR 14).

### Dependencies
- The vue-components example moves to vitest ^4.1.11 (PR 15).

## [v0.1.2] - 2026-11-21

devloop v0.1.2 updates gRPC to fix open security advisories. Building devloop now requires Go 1.26.

### Security
- grpc v1.79.1 to v1.85.0. This fixes the `:path` authorization bypass, the HTTP/2 DATA frame memory exhaustion and the xDS advisories (PR 13).
- x/net v0.48.0 to v0.63.0, for the HTML parser DoS (PR 13).
- The examples pick up fixed versions of x/crypto, x/net, protobuf, gin-contrib/cors, requests, vite and vitest (PR 13).

### Changed
- The `go` directive moves from 1.24 to 1.26, because grpc v1.85.0 requires it.

### Fixed
- `TestGracefulShutdown` picks free ports instead of 8888 and 50051 (PR 13).

## [v0.1.1] - 2026-11-21

devloop v0.1.1 adds three views to `dagbump list`, and `make install` now builds dagbump alongside devloop.

### Added
- `dagbump list --pretty` draws a boxed table sized to the terminal. Each warning wraps inside the notes cell, so long warnings no longer break the table (PR 12).
- `dagbump list --html FILE` writes a self-contained page with the DAG in release waves. Hovering a unit traces its deps and dependents. Clicking it shows lagging deps, unreleased commits and warnings. Below the graph is a sortable, filterable table (PR 12).
- `dagbump list --svg FILE` writes the graph alone. `--open` opens the written file (PR 12).
- `make install` installs dagbump too.

## [v0.1.0] - 2026-11-09

devloop v0.1.0 removes the MCP server, moves the default ports, and adds dagbump, a command that cascades releases across dependent repos.

### Breaking
- The MCP server and the `--enable-mcp` flag are gone. Use the gRPC API or the HTTP gateway.
- The default ports moved from 5555 (gRPC) and 9999 (HTTP) to 19051 and 19080. Pass `--grpc-port 5555 --http-port 9999` to keep the old ones.

### Added
- `dagbump` (`go install github.com/panyam/devloop/cmd/dagbump@v0.1.0`). It finds the release DAG across local clones of Go modules and npm packages, writes a plan file, and applies dependency updates and releases wave by wave (PR 11).
- `disabled: true` on a rule turns it off without deleting it (issue 3).
- `append_on_restarts` keeps a rule's log file across re-runs.
- `shell_files` captures the environment from shell files once and passes it between a rule's commands.
- HTTP gateway routes for the gRPC API, and structured `LogEvent` messages in `StreamLogsResponse`.
- Log streaming fans out from one poller per rule.

### Fixed
- HTTP 404 on gateway routes, and a hang on Ctrl-C at shutdown.
- Six bugs in `RuleRunner` and its tests, and append-mode restarts with log streaming.
- `TerminateProcesses` only signals processes that are running.

### Dependencies
- gocurrent v0.0.10 to v0.1.2.

## v0.0.80 (2025-08-29)

### Simplified Architecture & Enhanced Status Tracking

**Major Architectural Simplification**
- **Replaced callback-based triggers with channel-based event loop** - Eliminated complex callback chains and multiple trigger methods
- **Removed scheduler and worker complexity** - Direct execution in RuleRunner for cleaner code paths
- **Channel-driven event handling** - File changes → channels → execution with proper Go concurrency patterns
- **Unified process management** - Single execution flow with proper status tracking

**Enhanced Status & Error Tracking**
- **Improved protobuf field names** for clarity:
  - `start_time` → `last_started` (when most recent execution started)
  - `last_build_time` → `last_finished` (when most recent execution finished) 
- **Added `last_error` field** to RuleStatus - Captures actual error messages from failed executions
- **Real-time status updates** - Proper "RUNNING" → "SUCCESS"/"FAILED" status transitions
- **Enhanced status display** - `devloop status` now shows detailed error information

**Event Flow Simplification**
```
Old: File Change → Callback → TriggerDebounced → Complex Timer Logic → Scheduler → Worker
New: File Change → fileChangeChan → handleFileChangeEvent → timerChan → executeNow
```

**Breaking Changes**
- Removed LRO (Long-Running Operations) distinction - all rules now execute directly
- Removed `lro: true/false` configuration flag - no longer needed
- Test interfaces changed from internal method access to channel-based behavior testing

## v0.0.70 (2025-08-20)

### LRO (Long-Running Operations) Architecture

**Architectural Changes**
- **Problem**: Long-running processes (dev servers, databases) were consuming worker semaphore slots indefinitely, blocking short-running jobs (builds, tests)
- **Solution**: Implemented dual-execution architecture with job routing based on `lro: true/false` flag
- **Result**: Dev servers can run indefinitely while builds/tests execute in parallel without resource starvation

**New Components**
- **Scheduler**: Event-driven routing component that receives TriggerEvents and routes to appropriate execution engines
- **LROManager**: Process lifecycle manager with process replacement and graceful termination
- **ProcessManager**: Process tree cleanup with SIGTERM to SIGKILL progression and process group verification
- **TriggerEvent**: Messaging system decoupling RuleRunner from execution concerns

**Configuration Changes**
```yaml
rules:
  - name: "build"
    lro: false  # Short-running - uses WorkerPool with semaphore
    commands:
      - "go build -o bin/server"
      
  - name: "dev-server"
    lro: true   # Long-running - uses LROManager, unlimited concurrency
    commands:
      - "./bin/server --dev"
```

**Implementation Details**
- LRO processes run with unlimited concurrency
- File changes trigger process kill and restart cycle with process tree cleanup
- RuleRunner handles watching/debouncing, Scheduler handles routing, Execution engines handle running
- Single source of truth for rule execution state via callback architecture
- Default `lro: false` maintains existing behavior

### Testing Infrastructure

**Test Coverage**
- 57% test coverage with LRO lifecycle and integration tests
- Process cleanup tests for process tree termination and race conditions
- Integration tests for scheduler routing and mixed workload scenarios

**Developer Tools**
- Makefile coverage targets: `make coverage-agent-html`, `make coverage-open`
- Test artifacts organized in `reports/` directory with HTML output
- Test categories: LRO tests, scheduler tests, stress tests

### Process Management

**Process Cleanup**
- Process group termination with proper SIGTERM to SIGKILL progression
- Mutex protection preventing multiple processes for same rule
- 5-second grace period before force termination
- Process verification ensuring complete process tree cleanup

## v0.0.60 (2025-08-01)

### 🚀 Enhanced Debouncing System

**Intelligent Build Consolidation**
- **Fixed**: Critical issue where multiple file edits during long builds would queue up multiple executions
- **Before**: 10 edits during 20s build = 10 queued builds (200s total)
- **After**: 10 edits during 20s build = 1 active + 1 pending (40s total)
- **Benefit**: ~80% reduction in wasted build time for rapidly changing files

**Smart Execution Management**
- Multiple triggers during rule execution now consolidate to single pending execution
- Only the most recent file changes trigger the final build
- No more wasteful intermediate builds from outdated file changes
- Thread-safe pending execution state management with proper mutex protection

**Enhanced Logging**
- Verbose mode shows when triggers are consolidated vs queued
- Clear visibility into debouncing decisions and pending execution replacements
- Better debugging for build timing and trigger behavior

### 🛠️ Bug Fixes & Improvements

**Configuration Parsing**
- Fixed `prefix_max_length` YAML parsing that was preventing proper prefix padding
- Prefix alignment now works correctly (e.g., `[prefix    ] output`)

**Test Infrastructure**
- Fixed `TestGracefulShutdown` by removing obsolete `--mode` CLI flag
- Fixed `TestPrefixing` with proper prefix length configuration parsing
- Added comprehensive test coverage for new debouncing behavior

### Configuration Example

```yaml
settings:
  default_debounce_delay: "500ms"  # Smart debouncing now prevents build queuing
  verbose: true                    # See debouncing decisions in logs
  
rules:
  - name: "frontend"
    commands:
      - "npm run build"  # Long builds no longer queue up!
```

**Result**: Developers experience dramatically faster feedback loops with no wasted build cycles.

---

## v0.0.59 (2025-08-01)

### 🎨 Enhanced Color Management

**Subprocess Color Preservation**
- **Fixed**: Devloop no longer suppresses colors from subprocess output
- **Before**: Tools like `npm build`, `go test`, etc. appeared in black and white
- **After**: Full color preservation - npm errors show in red, success messages in green
- **Benefit**: Significantly improved developer experience with native tool colors

**New Configuration Option**
- Added `suppress_subprocess_colors: false` (default) to settings
- Set to `true` to disable subprocess colors if preferred
- Backwards compatible - existing configs work unchanged

**Technical Improvements**
- Decoupled devloop prefix colors from subprocess color control
- Enhanced ANSI color code handling with proper regex patterns
- Added environment variables for subprocess color detection (`FORCE_COLOR`, `CLICOLOR_FORCE`, `COLORTERM`)
- Terminal output preserves colors, file logs remain clean without ANSI codes
- Comprehensive test coverage for color preservation functionality

### Configuration Example

```yaml
settings:
  color_logs: true                     # Enable devloop prefix colors
  suppress_subprocess_colors: false    # Preserve subprocess colors (default)
  
rules:
  - name: "frontend"
    commands:
      - "npm run build"    # Now shows colored output!
```

**Result**: Devloop prefixes stay colored (`[frontend]` in blue) while npm output shows its native colors (errors in red, success in green).

---

## Previous Releases

See [NEXTSTEPS.md](NEXTSTEPS.md) and [SUMMARY.md](SUMMARY.md) for complete feature history and technical details.
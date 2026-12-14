
## Understand the Project First
- I am continuing with a previous project.  You will find the summaries in SUMMARY.md files located in the top level as various sub folders.  NEXTSTEPS.md is used to note what has been completed and what are next steps in our roadmap.  Thorougly understand it and give me a recap so we can continue where we left off.

## Coding Style and Conservativeness
- Be conservative on how many comments are you are adding or modifying unless it is absolutely necessary (for example a comment could be contradicting what is going on - in which case it is prudent to modify it).  
- When modifying files just focus on areas where the change is required instead of diving into a full fledged refactor.
- Make sure you ignore 'gen' and 'node_modules' as it has a lot of files you wont need for most things and are either auto generated or just package dependencies
- When updating .md files and in commit messages use emojis and flowerly languages sparingly.  We dont want to be too grandios or overpromising.
- Make sure the playwright tool is setup so you can inspect the browser when we are implementing and testing the Dashboard features.
- Do not refer to claude or anthropic or gemini in your commit messages
- Do not rebuild the server - it will be continuosly be rebuilt and run by the air configs.  Output of the server will be written to /tmp/sdlserver.log.  Build errors will also be shown in this log file.
- Find the root cause of an issue before figuring out a solution.  Fix problems.
- Do not create workarounds for issues without asking.  Always find the root cause of an issue and fix it.
- The web module automatically builds when files are changed - DO NOT run npm build or npm run build commands.
- Proto files are automatically regenerated when changed - DO NOT run buf generate commands.

## Test Instructions
- Run tests with `make test`. CI lives in `scripts/ci.sh`: `make ci` runs every group, and
  `.github/workflows/test.yml` sets up Go and runs `make ci-test` on Linux. Workflows only set up
  tools and call `make ci-<group>` (panyam/ci-actions local-ci). `make hooks` installs the pre-push hook.
- CI runs only for PRs into main and pushes to main. A PR stacked on another branch gets no run
  until it is retargeted to main, so retarget it before merging (PR 52).
- CI runs on Linux, where `sh` is dash and file watching uses inotify. Shell syntax, process
  handling and watcher timing can pass on macOS and fail there (PR 14). To reproduce a Linux-only
  failure, run the tests in a `golang:1.26` container as a non-root user with no git config.
- Tests that need git commits must set a git identity themselves. CI has none (see
  `dagbump/dagbump_test.go` TestMain).
- On a heavily loaded machine the dagbump package takes minutes, and `agent`'s debounce tests
  (`TestChannelBasedDebouncing`) can fail on timing. Rerun them alone before chasing a failure.

## Releases
- devci tags each green merge to main with `make tag-next`: the next patch, a `VERSION` commit,
  and no GitHub release. `dagbump publish` makes the release for the newest tag: it adds the
  `RELEASE_NOTES.md` entry from the merges since the last published release, then creates the
  GitHub release. Add `--dry-run` first. For a minor or major version, or hand-written notes, use
  `dagbump release --version vX.Y.Z --notes notes.md`.
- `make install-dagbump` installs only dagbump and leaves `.LAST_BUILT_AT` alone. dagbump's
  own notes for working on it are in `dagbump/CLAUDE.md`.
- `make install-forgemirror` installs forgemirror, which mirrors GitHub repos to GitLab and
  Codeberg. Its notes are in `forgemirror/CLAUDE.md`.
- `make install-devci` installs devci, the local-ci daemon, and `devci install` restarts it. Run
  both: `devci install` copies `~/go/bin/devci`, so alone it restarts the old binary. Its notes
  are in `devci/CLAUDE.md`.
- `cmd/ciaffected` picks the CI groups a change needs (agni#2544). Its contract is
  `cmd/ciaffected/README.md`. Repos pin it by tag, so a change there needs a tag and their bump.
- A PR's screenshots go on an orphan `pr-assets/<N>` branch under `pr-<N>/`, never merged (PR 97).
- `make install` rewrites the tracked `.LAST_BUILT_AT`, and dagbump refuses to release with
  uncommitted changes. Restore the file with `git checkout .LAST_BUILT_AT` before releasing.
- `go.mod` pins `toolchain go1.26.x` so CI and govulncheck use a patched standard library. Raise
  it when vulncheck reports standard library advisories (issue 17).

## Summary instructions

- When you are using compact, please focus on test output and code changes

- For the ROADMAP.md always use the top-level ./ROADMAP.md so we have a global view of the roadmap instead of being fragemented in various folders.

## Session Workflow Memories
- When you checkpoint update all relevant .md files with our latest understanding, statuses and progress in the current session and then commit.


# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. PR 92 merged (#91): `release --next-patch --no-github-release` tags a green
  head without a GitHub Release, and `dagbump publish` creates the release later.
- Next for #91's consumer: cut a devloop release so repos can install the new dagbump, add the
  two commands to the `/dagbump` skill, then each repo's `make tag-next` (panyam/ci-actions#45).
- The 2026-12-08 stack cascade released devloop v0.6.0 and 11 others, up to declaire v0.2.1.
  Left over, outside this repo: notation (commit 4c86568 unpushed, its local-ci hook needs
  Docker), thambura (thambura issue 216), the tsappkit-dock bump in notations, and the dirty
  clones diffpp, excaliframe and lilbattle.
- declaire is private, so the Go proxy can't serve it. Its plan unit stays `failed` until
  `github.com/panyam/declaire` is in `GOPRIVATE`.
- dagbump follow-ups from the cascade: #81 (resume waits for npm), #82 (config flips an app to
  a lib), #83 (`--changed` misses lagging apps), #84 (`--quiet` hides git errors), #79 (per-repo
  holds and hand-off).
- Older open work, all P3: #24, #61, #63, #67, #73.
- 2026-12-09: GitHub Free runs 20 jobs at once per account, and cascade bursts queued jobs for
  10+ minutes. Twelve repos now run image builds, docs, conformance, interop and CodeQL only on a
  published release, and prereleases skip them. Scorecard runs weekly.
- ci-actions v0.2.1 ships `local-ci-serve`. It runs on this Mac as a launch agent at
  http://localci:7317. In `CI_MODE=local` the pre-push hook hands it each commit, and it posts
  `ci/local`. goapplib, servicekit and oneauth are on local-ci, with the hook installed, and all
  three still run in github mode. goapplib and servicekit pin v0.3.0 (servicekit PR 77, which
  prints a log for each CI step); oneauth still pins v0.2.1.
- Next on CI speed, not started: switch those repos to `CI_MODE=local`, dev prerelease tags
  (`vX.Y.Z-dev.N`) from dagbump, and npm publishes of prereleases under the `dev` dist-tag
  (ci-actions npm-publish and goapplib `publish.yml`).
- This run: merged PR 92; dropped the PR 80 and PR 89 notes, since both merged.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Twelve remote branches besides main remain. All are merged except `otel`, which holds one
  unmerged commit from 2025-08. Deleting them waits on the user.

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
- local-ci (panyam/ci-actions v0.5.0) runs CI on this Mac through local-ci-serve
  (http://localci:7317): it watches main, posts check runs, shows /pipeline. goapplib,
  servicekit and oneauth run in `CI_MODE=local` (v0.5.0 bumps: goapplib 331, servicekit 78,
  oneauth 605). devloop (PR 93), tlex, goutils, gocurrent, templar, megh, massrelay and declaire
  moved onto local-ci and still run in github mode; switching them waits on the owner's OK.
  Still to move: mcpkit, chakra, jaala, then agni (parallel groups, Windows on GitHub).
- This run: merged PR 93 (devloop onto local-ci); merged PR 92; dropped the PR 80 and PR 89 notes, since both merged.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Twelve remote branches besides main remain. All are merged except `otel`, which holds one
  unmerged commit from 2025-08. Deleting them waits on the user.

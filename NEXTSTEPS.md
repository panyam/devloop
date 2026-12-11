# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open branches or PRs. main is at v0.8.10 (#113 Repos panel, #115 devci keeps its own
  clone of each onboarded repo).
- #99 (devci run page): part 1 merged (PR 101). Next: part 2, following a running step's log
  from its `ci: <step> start` line, then part 3, the timeline. After that, #96 (SQLite history).
- All planned repos are on local-ci. 22 run in `CI_MODE=local`, the last waves being mcpkit,
  chakra, jaala, tsutils, galore, s3gen, slyds and notations. agni is migrated (agni#2368,
  #2370) but stays in github mode: its `make ci` takes 19 minutes here. Its pre-push hook was
  removed, so its browser suite runs only on GitHub. #24 looks done; close it if nothing is left.
- Every repo with release workflows runs them one at a time (`<workflow>-release` concurrency
  group, cancel-in-progress false), so an older tag can't finish after a newer one.
- Follow-ups outside this repo: chakra#518 and sdl#245 (load-sensitive tests), ci-actions#63
  (`defaults: run: working-directory:` counts as a stray step), gofmt in s3gen and slyds, slyds
  CLAUDE.md over the 10,000 cap, galore needs `.dagbump.yaml` for `SiteMetadata.json`. The
  notations clone has another session's uncommitted changes and hasn't pulled main.
- 2026-12-08 cascade leftovers: notation (its hook needs Docker), thambura issue 216, the
  tsappkit-dock bump in notations, dirty clones diffpp, excaliframe and
  lilbattle. declaire's plan unit stays `failed` until it's in `GOPRIVATE`.
- dagbump follow-ups: #79, #81, #82, #83, #84, #90. Older P3: #61, #63, #67, #73, #94.
- This run: dropped the tagging rollout and the "repos still to move" lines (done); merged PRs
  110 to 115.

## Across threads

- New work goes through a PR. The public local-ci repos, devloop included, require `ci/local` on
  main, with admins exempt so `tag-next`, `dagbump publish` and checkpoints can push. Auto-merge
  is off: a person merges, or runs /automerge.
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Remote branches besides main and `ci-reports` are merged, except `otel` (one commit from
  2025-08). Deleting them waits on the user.

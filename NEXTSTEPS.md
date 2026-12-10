# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- devci-run-page-layout — PR 101 (#99), another session's: devci's run page with a step sidebar
  and per-step logs. `ci: <step> start` lines now reach it from all 11 local-ci repos.
- devci, the local-ci daemon, moved here from panyam/ci-actions with its history (PR 95, v0.7.0).
  /tree, dagbump's graph with each repo's CI, shipped in PR 97 (v0.8.0). Next for devci after
  #99: #96 (SQLite history, state.json as the snapshot).
- Repos still to move onto local-ci: mcpkit, chakra, jaala, then agni (parallel groups, Windows
  on GitHub). #24 (this repo's move) looks done by PR 93; close it if nothing is left.
- `make tag-next` isn't in any repo yet, so devci tags nothing after a pass. Each repo needs the
  target, using `dagbump release --next-patch --no-github-release` (PR 92, in v0.7.0).
- 2026-12-08 cascade leftovers, outside this repo: notation (its local-ci hook needs Docker),
  thambura issue 216, the tsappkit-dock bump in notations, dirty clones diffpp, excaliframe and
  lilbattle. declaire's plan unit stays `failed` until it's in `GOPRIVATE`.
- dagbump follow-ups: #79, #81, #82, #83, #84. Older P3: #61, #63, #67, #73, #94.
- This run: merged PRs 95, 97, 98 and 100; released v0.7.0 and v0.8.0; dropped the local-ci
  status line (all 11 repos are in local mode under devci) and the #91 note (PR 92 merged).

## Across threads

- New work goes through a PR. 10 public local-ci repos, devloop included, require `ci/local` on
  main, with admins exempt so `tag-next` and checkpoints can push. Auto-merge is off: a person
  merges, or runs /automerge.
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Remote branches besides main and PR 101's are merged, except `otel` (one commit from
  2025-08). Deleting them waits on the user.

# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- #99 part 1 merged (PR 101): devci's run page has a step sidebar and a log pane per step, and
  the daemon runs it. Next: part 2, which follows a running step's log from its `ci: <step>
  start` line (all 11 local-ci repos print it), then part 3, the timeline.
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
- This run: merged PR 101 and restarted the daemon on it; dropped its thread line.

## Across threads

- New work goes through a PR. 10 public local-ci repos, devloop included, require `ci/local` on
  main, with admins exempt so `tag-next` and checkpoints can push. Auto-merge is off: a person
  merges, or runs /automerge.
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Remote branches besides main and `ci-reports` are merged, except `otel` (one commit from
  2025-08). Deleting them waits on the user.

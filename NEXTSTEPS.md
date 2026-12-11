# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open branches or PRs. devci and dagbump run at v0.8.5 on this Mac.
- #99 (devci run page): part 1 merged (PR 101). Next: part 2, following a running step's log
  from its `ci: <step> start` line, then part 3, the timeline.
- Tagging works end to end: 9 local-ci libraries run `make tag-next` pinned to `dagbump@v0.8.4`
  (PRs 102, 105, 106, 108). `dagbump publish` makes the release and the changelog entry (PR
  107); devloop v0.8.4 was the first. goapplib, tlex, servicekit, massrelay and templar publish
  npm and goreleaser assets only on `release: published`.
- devci's `TestTagNextAfterAPass` waits 10s for a tag result and failed once under load (run
  142, passed on re-run). Worth a ticket if it fails again.
- Repos still to move onto local-ci: mcpkit, chakra, jaala, then agni. #24 looks done by PR 93;
  close it if nothing is left. Next for devci after #99: #96 (SQLite history).
- 2026-12-08 cascade leftovers, outside this repo: notation (its hook needs Docker), thambura
  issue 216, the tsappkit-dock bump in notations, dirty clones diffpp, excaliframe and lilbattle.
  declaire's plan unit stays `failed` until it's in `GOPRIVATE`.
- dagbump follow-ups: #79, #81, #82, #83, #84. Older P3: #61, #63, #67, #73, #94.
- This run: merged PRs 102 and 104–109; dropped the "no repo has tag-next" line.

## Across threads

- New work goes through a PR. 10 public local-ci repos, devloop included, require `ci/local` on
  main, with admins exempt so `tag-next`, `dagbump publish` and checkpoints can push. Auto-merge
  is off: a person merges, or runs /automerge.
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Remote branches besides main and `ci-reports` are merged, except `otel` (one commit from
  2025-08). Deleting them waits on the user.

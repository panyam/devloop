# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open devloop branches. PR 129 merged `dagbump dev` (#128, #130): `dev on` links a repo to
  local clones, `dev push` pins moved clones, `dev off --release` plans up to the repo. Nobody has
  run it on a real goapplib change in agni yet; do that before trusting `dev push` without
  `--dry-run`. #126 stays open for `run_on_init`, unknown keys, `after:` and `ready:`.
- agni's merge queue is on: `CI_QUEUE=on`, `devci add panyam/agni`, and a `queue` label. Its first
  batch was #2169. PR pushes skip `browser-test`, which runs on `mq/**` batches and main
  (agni#2541). Queue follow-ups: #125 (skip drafts, a batch-only status).
- agni#2544 (PR CI runs only what a change touches): devloop's half merged in #124. agni's half
  (`ci/affected.yaml`, a replay fixture of past failures, ci.yml wiring) is on local commits in
  `~/projects/Agni/agni-affected`, branch `ci/affected-2544`, unpushed. Next: review it, pin
  `ciaffected` to v0.8.16, run `replay`, open the agni PR. Then #2544's Go cache split.
- local-ci: dotfiles moved to `CI_MODE=local` (dotfiles#5). Still to move: iplane,
  notation_demos, agni-samples, declaire-bench, each with an open "Move CI onto" ticket.
- Follow-ups outside this repo: chakra#518 and sdl#245 (load-sensitive tests), ci-actions#63
  (`defaults: run: working-directory:` counts as a stray step), gofmt in s3gen and slyds, slyds
  CLAUDE.md over the 10,000 cap, galore needs `.dagbump.yaml` for `SiteMetadata.json`.
- 2026-12-08 cascade leftovers: notation (its hook needs Docker), thambura issue 216, the
  tsappkit-dock bump in notations, dirty clones diffpp, excaliframe and
  lilbattle. declaire's plan unit stays `failed` until it's in `GOPRIVATE`.
- dagbump follow-ups: #79, #81, #82, #83, #84, #90. Older P3: #61, #63, #67, #73, #94.
- This run: merged PR 129 and closed #128 and #130. PRs 127 and 129 are on main untagged;
  the newest tag is v0.8.16, and `make tag-next` tags them after main's CI passes.

## Across threads

- New work goes through a PR. The public local-ci repos, devloop included, require `ci/local` on
  main, with admins exempt so `tag-next`, `dagbump publish` and checkpoints can push. Auto-merge
  is off: a person merges, runs /automerge, or labels an agni PR `queue`.
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Remote branches besides main and `ci-reports` are merged, except `otel` (one commit from
  2025-08). Deleting them waits on the user.

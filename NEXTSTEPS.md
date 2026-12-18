# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open devloop branches. #140 (the dev-mode flow) is in progress: #141 gave `dev on` its own
  worktree of a clone another dev-mode repo moved, or one that is dirty or off its default
  branch. #142 made `dev status` list a project's dev-mode dependents and kept a dev-mode `plan`
  to the repo (`--cascade` adds dependents). Neither has run on a real dev on yet. Next in #140:
  `dagbump push` (push moved clones, then pin), `dev tag` (`-dev.N` prerelease), `dev release`
  (merge main into each `dev/` branch, fast-forward main, then a scoped apply), the pnpm
  `enable-global-virtual-store` trial. The `/dagbump` skill
  (`~/newstack/skills/main/skills/dagbump/SKILL.md`) doesn't cover `--share`, `--cascade` or
  dependents yet; another session has uncommitted edits there.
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
- PR 144 closed #143: `apply` runs each unit in a clean worktree beside the clone
  (`<repo>/dagbump-apply`), resumes a release whose push failed, skips the proxy wait for a
  private repo, and keeps going past a failure. No live cascade has used it yet; watch the first
  npm unit (a fresh tree has no `node_modules` beyond what the update installs) and PR mode.
- This run: merged PR 144 (closes #143).

## Across threads

- New work goes through a PR. The public local-ci repos, devloop included, require `ci/local` on
  main, with admins exempt so `tag-next`, `dagbump publish` and checkpoints can push. Auto-merge
  is off: a person merges, runs /automerge, or labels an agni PR `queue`.
- The `/dagbump` skill (`~/newstack/skills/main/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Remote branches besides main and `ci-reports` are merged, except `otel` (one commit from
  2025-08). Deleting them waits on the user.

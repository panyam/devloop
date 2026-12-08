# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. PR 80 merged: dagbump takes moved rolling tags from origin, and an update
  commits the files its check creates.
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
- This run: merged PR 80; dropped the forgemirror cutover (launchd now runs `forgemirror
  --daily`, and `shared/forge-mirror.sh` is gone).

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Twelve remote branches besides main remain. All are merged except `otel`, which holds one
  unmerged commit from 2025-08. Deleting them waits on the user.

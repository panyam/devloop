# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. v0.3.2 shipped the dagbump check step (#25), `plan --vuln` (#41), and yarn
  audits with `not_scanned` (#53).
- Open work: #24 (move CI onto local-ci), and the P3 dagbump follow-ups #38 to #40 and #42
  to #44.
- First real `plan --vuln` run: diffpp, leetcoach, lilbattle and sdl went to `not_scanned`
  (missing go.sum entries, or a locallinks replace). Those repos need fixes before a security
  cascade can cover them.
- This run: dropped the oneauth vulncheck note (oneauth already runs it on `release: published`).

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents `plan --vuln`,
  `not_scanned`, `notes --next/--set`, `--carry` and `status`. Change it with any dagbump CLI
  change it depends on.
- Ten merged or abandoned remote branches remain (ci, dagbump, go-toolchain, vitest-4 and
  others). `otel` holds one unmerged commit from 2025-08. Deleting them waits on the user.

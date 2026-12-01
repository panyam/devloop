# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. v0.3.0 shipped dagbump PR mode (#36), the status report (#37) and
  one-at-a-time proxy warming with the GitHub release after it (#47).
- Open dagbump work: #25 (test dependency updates before tagging), the P3 Renovate-style
  follow-ups #38 to #44. CI move: #24.
- This run: released v0.3.0 with `/dagbump devloop`.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) uses `notes --next/--set`,
  `--carry` and `status`. Change it with any dagbump CLI change it depends on.
- oneauth can now move its tag vulncheck to `release: published` (dagbump v0.3.0 ships #47).

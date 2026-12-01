# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. main is ahead of v0.2.0 with dagbump PR mode (#36), the status report (#37)
  and one-at-a-time proxy warming with the GitHub release after it (#47). Not released yet.
- Open dagbump work: #25 (test dependency updates before tagging), the P3 Renovate-style
  follow-ups #38 to #44. CI move: #24.
- This run: dropped the v0.2.0 release note; PRs 45, 46 and 48 merged.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) uses `notes --next/--set`,
  `--carry` and `status`. Change it with any dagbump CLI change it depends on.
- oneauth can move its tag vulncheck to `release: published` once a dagbump release ships #47.

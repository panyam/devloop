# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. main is v0.1.5 plus 8 unreleased commits: dagbump PRs 26, 28, 31 and 33
  (`--carry`, the Go proxy wait, JSON `version_files`, `notes --next/--prompt/--set`, `status`).
  The next release ships them.
- Open dagbump work: #25 (test dependency updates before tagging). CI move: #24.
- This run: no threads to merge in. Other branches carry only the old-format file this one
  replaced.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) uses `notes --next/--set`,
  `--carry` and `status`. Change it with any dagbump CLI change it depends on.

# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. main is at v0.2.0, which shipped dagbump `status`, `plan --carry`,
  `notes --next/--prompt/--set`, the Go proxy wait and JSON `version_files`.
- Open dagbump work: #25 (test dependency updates before tagging). CI move: #24.
- This run: released v0.2.0 with `/dagbump devloop`; dropped the unreleased-commits note.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) uses `notes --next/--set`,
  `--carry` and `status`. Change it with any dagbump CLI change it depends on.

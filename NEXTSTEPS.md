# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. v0.4.0 shipped regex version files (#39), load errors in list, status and
  plan (#57), `extends:` presets (#38), release windows, freezes and `--max-releases` (#40),
  signing and npm provenance (#44), per-host tokens and netrc (#42), and GitLab (#43).
- Next action: update the `/dagbump` skill in dotfiles for the v0.4.0 features (see below).
- Open work, all P3: #24 (move CI onto local-ci), #61 (parallel units in a wave), #63 (approval
  policy, waiting on a second releaser) and #67 (Bitbucket, Gitea, Azure DevOps).
- This run: dropped the v0.3.2 notes; #38 to #44 and #57 closed.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. It does not
  yet cover `extends`, `release_windows`, `freeze`, `--max-releases`, `--ignore-window`,
  `hosts` or GitLab. Change it with any dagbump CLI change it depends on.
- Twelve remote branches besides main remain. All are merged except `otel`, which holds one
  unmerged commit from 2025-08. Deleting them waits on the user.

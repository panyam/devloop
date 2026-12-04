# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
Maintained by /checkpoint: one thread per branch, pruned when the branch merges.

## At a glance

- No open threads. v0.4.0 shipped regex version files (#39), load errors in list, status and
  plan (#57), `extends:` presets (#38), release windows, freezes and `--max-releases` (#40),
  signing and npm provenance (#44), per-host tokens and netrc (#42), and GitLab (#43).
- Next action: run the stack cascade (`dagbump plan --changed --write`, 13 releases) once the
  dirty clones are clean: diffpp, excaliframe, lilbattle, mcpcontribs, notation, thambura.
- Open work, all P3: #24 (move CI onto local-ci), #61 (parallel units in a wave), #63 (approval
  policy, waiting on a second releaser) and #67 (Bitbucket, Gitea, Azure DevOps).
- forgemirror shipped in v0.5.0 (issue 71, PR 72). Next action: the dotfiles cutover. Add
  `shared/forgemirror.yml` (keychain `token_cmd`s), run `forgemirror --install`, and delete
  `shared/forge-mirror.sh`. Until then launchd runs the script, and both share
  `~/.cache/forge-mirror`.
- This run: merged PR 72 and released v0.5.0.

## Across threads

- New work goes through a PR, so CI's Linux run checks it before merge. macOS hides dash and
  inotify differences (see CLAUDE.md, Test Instructions).
- The `/dagbump` skill (dotfiles, `shared/claude/skills/dagbump`) documents the CLI. Change it
  with any dagbump CLI change it depends on.
- Twelve remote branches besides main remain. All are merged except `otel`, which holds one
  unmerged commit from 2025-08. Deleting them waits on the user.

# forgemirror

forgemirror copies GitHub repos to GitLab and to Forgejo hosts such as Codeberg. The copies are
a backup, and a way off GitHub if one is ever needed.

GitHub is the only source. Each sync makes a mirror's branches and tags match GitHub's, and prunes
the rest. Work pushed straight to a mirror would be lost by that, so a sync checks first and
refuses (see [Divergence](#divergence)).

## Install

```
make install-forgemirror
forgemirror --install        # start --daily every hour through launchd (macOS)
```

`--install` writes `~/Library/LaunchAgents/com.panyam.forge-mirror.plist`. The agent runs the
installed binary every hour with `--daily`, and with `--config` set to the config's absolute
path. Logs go to `~/Library/Logs/forge-mirror/launchd.log`. `--uninstall` removes the agent.

A laptop is often asleep at any fixed hour. launchd then runs a missed job in a short dark wake,
and the Mac goes back to sleep with the run's network gone. So `--daily` syncs only when no clean
full run finished in the last 20 hours, and github.com plus every target host resolve. Otherwise
it exits at once, with one log line when a host doesn't resolve. A clean run is a full run with
no failure that came from the network, so a run that loses the network partway counts for
nothing, and the next hourly start tries again.

## Config

The config is `$FORGEMIRROR_CONFIG`, else `~/.config/forgemirror/forgemirror.yml`, or `--config`.

```yaml
owners: [panyam, turnforge]     # GitHub users and orgs; their non-fork repos get mirrored
skip: [panyam/turnengine]       # stay on GitHub only; so do repos named .*
max_new: 20                     # mirrors created per run (default 20; 0 creates none)
max_delete: 5                   # more deletions due than this, and none run (default 5)
jobs: 4                         # repos synced at a time (default 4)
# cache: ~/.cache/forge-mirror  # bare copies and sync records
targets:
  - name: gitlab                # the key in the state file; renaming it orphans the mirrors
    forge: gitlab
    host: gitlab.com
    user: panyam                # the token's account; other owners become groups
    token_cmd: security find-generic-password -a panyam -s forge-mirror-gitlab -w
  - name: codeberg
    forge: forgejo              # Forgejo and Gitea
    host: codeberg.org
    user: panyam                # other owners become orgs
    public_only: true           # private repos stay off this target
    token_cmd: security find-generic-password -a panyam -s forge-mirror-codeberg -w
```

`token_cmd` runs once per run. The token reaches git through a credential helper and the
environment, so it never shows in `ps`.

- GitLab needs a personal access token with the `api` scope.
- Codeberg needs repository and organization read and write, plus user read and write.

`api` and `git_url` override a target's API base and git URL base, for a self-hosted forge.

## Usage

```
forgemirror                          sync now
forgemirror --dry-run                print what a sync would create, push and delete
forgemirror --only owner/name        sync one repo; skips deletions
forgemirror --status                 last run, counts, diverged and stale mirrors
forgemirror --status --only o/name   compare each of the repo's refs with GitHub, live
forgemirror --only o/name --overwrite
                                     sync a diverged mirror anyway
```

## What a sync does

1. Lists each owner's non-fork repos with `gh repo list --source`. A failure here stops the run,
   since a repo missing from the list would look deleted.
2. For each repo and target, `jobs` repos at a time:
   - When the mirror exists, its visibility follows GitHub's.
   - When it is missing, it gets created. Issues, pull requests and wiki are off, and the
     description reads "Mirror of <GitHub URL>". A run creates at most `max_new` repos, so a
     first sync spreads over several days.
   - Fetches the repo into its bare copy (`<cache>/repos/<owner>/<name>.git`).
   - Pushes the refs that differ, 25 per push, then pushes once more with `--prune`. Codeberg
     answers 504 to a single push of a few hundred refs.
3. Deletes mirrors:
   - when GitHub answers 404 for the repo;
   - when the repo was renamed and its new name is mirrored;
   - from a `public_only` target, when the repo turned private.

   It only deletes mirrors listed in `<cache>/state`, which are the ones forgemirror created.
   With more than `max_delete` due, it deletes none and notifies. GitLab schedules a deletion
   and removes the project about a week later.

A forge's HTTP 429 gets up to five retries, after the wait its `Retry-After` header asks for.

## Divergence

Before pushing, a sync classifies each mirror ref against GitHub's:

| kind | meaning | sync |
| --- | --- | --- |
| missing | GitHub has the ref, the mirror lacks it | pushes it |
| behind | GitHub's ref contains the mirror's commit | fast-forwards |
| rewritten | GitHub moved the ref off the mirror's commit, as a force push does | force-pushes |
| removed | GitHub deleted the ref | prunes it |
| ahead | the mirror's commit was never on GitHub | skips the mirror |
| extra | a ref only the mirror has, on a commit never on GitHub | skips the mirror |

The bare copy fetches only from GitHub. When it has the mirror's commit, GitHub had that commit,
so replacing the ref loses nothing. A ref that matches what the last sync pushed
(`<cache>/pushed/`) is safe too, which covers a bare copy that git gc has pruned.

A skipped mirror gets a notification and shows under `--status`. To keep its commits, push
them to GitHub and the next sync fast-forwards. To drop them, run
`forgemirror --only owner/name --overwrite`.

Before a GitLab push that force-updates or deletes a ref, the sync removes branch protection.
GitLab protects the default branch on the first push, and protection refuses both.

Each sync also sets the mirror's default branch to GitHub's. A new mirror takes the first branch
pushed to it as its default, and a sorted push can send a dependabot branch before `main`. GitLab
and Forgejo both refuse to delete a default branch. So when GitHub's default already exists on
the mirror, the sync moves the default before the push prunes the old branch. Otherwise it sets
the default once the push has created the branch.

## Cache layout

forge-mirror.sh used the same files, so either tool can pick up from the other.

- `state`: `<target> <owner>/<name>` for each mirror forgemirror created.
- `pushed/<target>/<owner>/<name>`: `sha<TAB>ref` for each ref the last sync pushed. Its mtime
  is when that sync finished.
- `diverged/<target>/<owner>/<name>`: the refs that stopped the last sync.
- `last-run`: the last full run's summary.
- `last-clean`: when the last full run with no network failure finished. `--daily` reads it.
- `repos/<owner>/<name>.git`: bare copies.

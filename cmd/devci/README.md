# devci

devci runs local-ci in the background, one daemon for every repo on the machine. In
`CI_MODE=local`, the pre-push hook from [panyam/ci-actions](https://github.com/panyam/ci-actions)
hands it each pushed commit, and the push goes through at once. devci runs the commit's CI, posts
`ci/local`, watches default branches, tags releases, and serves a dashboard at
http://127.0.0.1:7317. It moved here from ci-actions, where it was `local-ci-serve`, at
ci-actions v0.5.1.

## Install

```
go install github.com/panyam/devloop/cmd/devci@latest   # or make install-devci in a clone
devci install
```

- `devci install` copies the binary to `~/.cache/local-ci/serve/bin/devci`, so a later
  `go install` doesn't replace the running daemon's file. On macOS it loads the launch agent
  `com.github.panyam.devci` with install's `PATH`, so runs find the same go, node, gh and make. It
  removes local-ci-serve's agent first, since both listen on 7317. It waits for launchd to drop the
  old agent, then checks `/health`. Elsewhere it prints how to run `devci serve`.
- `devci status` says whether the daemon answers, and lists unfinished runs.
- `devci stop` unloads the agent and removes it. Pushes in local mode then run `make ci` inline.
- `devci add [owner/name]` makes the daemon clone a repo before its first push. With no name it
  sends the current folder, whose origin names the repo. `devci remove owner/name` forgets a repo
  and deletes the daemon's clone. It refuses while the repo has a run in flight. `devci repos`
  lists the repos, and why each is or isn't watched.
- `devci serve [-addr] [-workers 3] [-keep 500] [-root] [-runner-root dir]... [-watch-every 1m] [-url] [-manifest] [-tree-every 1m]`
  runs the daemon in the foreground. The launch agent runs this.
- `LOCAL_CI_SERVE` is the URL `install` and `status` check (default `http://127.0.0.1:7317`).

State stays under `~/.cache/local-ci/serve`, where local-ci-serve kept it: `state.json`, `logs/`,
`artifacts/`, `wt/`, the GitHub App in `app/`, and the agent's `daemon.log`. The daemon's own
clones are in `repos/`, listed in `repos.json`.

## What ci-actions provides

ci-actions keeps the per-repo pieces, and each works without devci. devci depends on these:

- The hook sends `POST /enqueue` with JSON `{dir, repo, sha, branch, runner}`. `runner` is the
  `local-ci.sh` that `scripts/local-ci` downloaded under `~/.cache/ci-actions`, and devci runs
  only a runner under that folder or a `-runner-root`.
- devci runs `local-ci.sh --sha <sha> --branch <branch>` in a detached worktree, with
  `--target ci-heavy --context ci/local-heavy` for a heavy run. local-ci.sh posts the final status,
  the report and the PR comment.
- make sees `LOCAL_CI_ARTIFACTS`, a folder for step logs and reports, and prints
  `ci: <step> pass|FAIL, <details>` lines. devci's step tables and check runs read both.
- A main run uses the commit's own `scripts/local-ci`, and a pass runs the commit's
  `make tag-next`.

## The daemon

- The daemon waits for GitHub to have a queued commit, then posts a pending `ci/local` saying it's queued. dagbump's PR wait counts a PR with no checks after a minute as passing, so that status has to come early. Then it runs the hook's own `local-ci` with `--sha` and `--branch` in a detached worktree of the daemon's clone of the repo, 3 at a time. `local-ci` posts the final status, the report and the PR comment as it does inline.
- A newer push to the same branch supersedes an unfinished run, which gets an `error` status naming the newer commit. Commits on the default branch never supersede each other, so every merge commit gets a status.
- The dashboard at http://127.0.0.1:7317 lists runs with their passed and failed steps, the PRs that contain each commit and the tags on it, and `/?repo=<owner/repo>` lists one repo's. A run's page also lists GitHub's own checks on the commit, apart from skipped ones. A release's heavy jobs run on its tag, so the release commit's page shows them once the release is published. The daemon asks GitHub for PRs and checks when the commit lands and when the run ends, and the run page asks again when it's 30 seconds old.
- When a tag points at a run's commit, its page has a Release section: the previous release with the same tag prefix (prereleases skipped), each PR merged in between with its title, head and the local run of that head, and the commits pushed straight to the branch, such as the release commit. It reads first-parent history in the clone: a `Merge pull request #N` commit's second parent is the PR's head and its body holds the title, and a subject ending in `(#N)` is a squash merge. `/runs/<id>/release` serves it as JSON.
- A run's page lists the repo's release workflows at that commit, the ones that run on `release:` and also have `workflow_dispatch:`. Its Run button dispatches the ticked ones on the run's branch with `gh workflow run <file> --ref <branch>`, so a stack of merged PRs gets the heavy checks without a release. Their results show under GitHub checks. Workflows that deploy or publish start unticked: ones that ask for pages, id-token, packages or contents write, push an image, or run npm publish or a Pages deploy. A dispatch runs the branch's current head, so the page warns when the branch has moved past the run's commit. `POST /runs/<id>/heavy` with `{"workflows": [...]}` does the same, and accepts only workflows that list names. A run's page has a sidebar with Summary, Run output and one entry per step, from the `ci: <step> pass|FAIL, <details>` lines, with the leading duration of each step's details. Summary holds the step table, the checks and every file in the run's artifacts folder. Run output is the run's whole log, followed live. A step's pane shows its `<step>.log` with line numbers and ANSI colours. The URL hash picks the pane: `#summary`, `#output`, or a step's name, with `:L<n>` for a line, as in `/runs/64#make-test:L40`. A failed run opens on its first failed step, scrolled to the end. `/runs`, `/runs/<id>/steps` and `/runs/<id>/files` serve the same as JSON. Files are read through `os.Root`, so neither a path nor a symlink leaves the folder. With `127.0.0.1 localci local-ci` in `/etc/hosts`, http://localci:7317 and http://local-ci:7317 work too.
- Anything that reaches `/enqueue` picks the script it runs, so the daemon guards it three ways. It listens on loopback only. It answers only requests addressed to `127.0.0.1`, `localhost`, `localci` or `local-ci`, so a web page can't reach it through a domain that resolves to 127.0.0.1. `/enqueue` requires `Content-Type: application/json`, which a browser won't send cross-origin without a preflight. And it runs only a `local-ci.sh` under `~/.cache/ci-actions`, where `scripts/local-ci` downloads ci-actions. `-runner-root <dir>` adds a folder, such as a ci-actions checkout used with `LOCAL_CI_HOME`.
- `state.json` under `~/.cache/local-ci/serve` keeps the runs, and a restart runs unfinished ones again. It keeps the newest 500 finished runs (`-keep`), and an older run's log and artifacts folder go with it. `devci status` lists unfinished runs. `devci stop` unloads the daemon, and pushes run inline again.
- The daemon keeps its own clone of each repo it runs (#114), in `repos/<owner>_<name>`. A push names the folder it came from, which can be a worktree or a scratch clone that's deleted later. The first run of a repo clones it from that folder's origin with `--reference-if-able` and `--dissociate`, so the clone copies local objects and keeps no link to the folder. Each later run fetches its commit into the daemon's clone, from the pushing folder when it still has the commit, else from origin. Main runs, `make tag-next`, releases, reruns and heavy runs all use that clone. `make tag-next` pushes from it, and it has no pre-push hook, so those pushes queue no run; the watcher records them as skipped. When the daemon starts, each repo with runs from before #114 and a `local` CI_MODE gets a clone from its newest run's folder that's still a repository, or from `https://github.com/<repo>.git`.
- The daemon also watches the default branch of each repo it has a clone of, when the repo's `CI_MODE` is `local` (panyam/ci-actions#45). Every minute (`-watch-every`) it fetches the branch and every tag into its clone, and a head with no run yet gets one, run with the commit's own `scripts/local-ci`. So the merge commits GitHub makes get a run, and ten merges while the daemon was stopped get one run on the newest. A head with a version tag whose parent passed is recorded as skipped, with a green `ci/local`: it's the version commit `make tag-next` pushed.
- The dashboard's Repos panel (#112) lists each repo with a run here, newest run first, then each cloned repo with none: its CI_MODE on GitHub, the daemon's clone, its default branch, its last run, and whether it's watched. For a repo it doesn't watch, the panel gives the first reason it found: the daemon has no clone of it, its clone is broken, `CI_MODE` couldn't be read, `CI_MODE` isn't `local`, or the fetch from origin failed. A push with `CI_MODE=local` set only in the shell gets a run, but the watcher reads the GitHub variable, so that repo's merges get no run. A repo with neither a clone nor a run here doesn't appear. A push makes no run when its repo's mode is `github`, when it uses `--no-verify`, or when the daemon was down and the hook ran `make ci` inline. `/repos` serves the same as JSON. `POST /repos` with `{"repo", "dir"}` clones a repo, and `DELETE /repos/<owner>/<name>` removes one.
- After a run on the default branch passes, when the commit is still the head on origin and no version tag points at it, the daemon runs the commit's `make tag-next` in a fresh worktree detached at the commit, with `LOCAL_CI_BRANCH` and `LOCAL_CI_SHA` set. dagbump's README has the target to use. The commits it pushes start with `release: `, and a run on the default branch whose commits since a passed run are all `release:` commits is skipped with a green `ci/local`, whether the hook or the watcher queued it. The target makes the version commit and its tags and pushes them. A repo without the target isn't tagged. The run page shows the tags, or why nothing was tagged, with the target's log.
- devci's GitHub reads (commits, PRs, releases, check runs, statuses, comments and `CI_MODE`) use the App's installation token on repos the App is installed on, so they draw on the App's rate limit, not yours. Your token's 5,000 calls an hour are shared by everything `gh` does on the machine, and devci's polling once used them up. The App needs, besides checks: write, read access to Contents, Pull requests, Issues, Commit statuses and Variables. A read the App can't make falls back to `gh`'s login and is logged once. Writes (statuses, comments, dispatches, SARIF, PRs) always use `gh`'s login. `/api-usage` counts calls by kind and by whose limit they use, and the daemon logs them every 10 minutes. The watcher reads branch heads with `git ls-remote`, which costs no API call, and each repo's pipeline is reused for 5 minutes.
- With a GitHub App, each run also posts a `local-ci` check run (panyam/ci-actions#46): the step table, each failed step's last 40 lines, and annotations in the PR's diff from `path:line` findings and Go test failures. GitHub's Checks API takes only an App's token. http://localci:7317/setup/github-app creates a private App with no webhook through GitHub's manifest flow, and saves its ID and key under `~/.cache/local-ci/serve/app` with mode 0600. Install the App on the repos it should post to. The `ci/local` status still posts, so branch protection that requires it keeps working without the App.
- A run page's "Run heavy here" button runs the commit's `make ci-heavy` on this machine (panyam/ci-actions#47). The heavy run posts `ci/local-heavy` and a `local-ci heavy` check run, without touching the light run's PR comment or report. Heavy runs go one at a time in a lane of their own, so light runs never wait behind them. Every `.sarif` file a heavy run leaves in `$LOCAL_CI_ARTIFACTS` uploads to code scanning on the run's branch, so local CodeQL alerts land in the Security tab.
- http://localci:7317/pipeline shows where each PR is (panyam/ci-actions#50): light CI on its head, merge, the earliest main run that contains it, the earliest version tag and published release that contain it, and the heavy checks on that release's commit. It covers open PRs and those merged since the release before the newest. Each watched repo gets a DAG, PRs to main runs to versions to releases, drawn as plain SVG, and a strip of stages per PR. A run whose commit is a PR's head or merge commit shows that PR's strip.
- http://localci:7317/tree draws every unit in dagbump's manifest, in release waves, with each repo's CI. It's `dagbump list --html`'s page, built in-process from the `dagbump` package, plus devci's layer:
  - A dot on each unit shows its repo's newest main run: green passed, red failed, amber while any run is in flight, grey for no main run. Units from repos devci has no runs for get no dot.
  - The table gets a CI column. A unit's panel starts with a CI section: the main and heavy runs, runs in flight, open PRs, and PRs merged but not in a published release yet. PRs come from the repo's pipeline (GitHub's answer, read at most once a minute), so only watched repos have them.
  - Next to dagbump's lagging, unreleased and warnings filters, `failing` keeps units whose main run failed and `in flight` keeps units with a run going.
  - The graph is read from the local clones every `-tree-every` (1m), without fetching, so unreleased counts follow each clone's checkout. Fetch runs `git fetch --tags` in every clone, then rebuilds it. A clone on another branch or behind origin shows dagbump's warning in the table.
  - The page polls `/tree.json` every 5 seconds and reloads when the graph is rebuilt, keeping the selected unit in `#u=<name>`.
  - `-manifest` names dagbump's manifest. It defaults to `DAGBUMP_MANIFEST`, then dagbump's default, and `devci install` writes the one it found into the login item.
- After each watch scan, a PR merged since the daemon first followed PRs (`~/.cache/local-ci/serve/comments-since`) gets one comment, marked `<!-- local-ci pipeline -->`, with its stages. The daemon edits it as stages pass. Its run links go to the runs' ci-reports reports, which anyone reading the PR can open.
- A finished run's page has a Re-run button (`POST /runs/<id>/rerun`), for a run that failed for a reason outside its commit, such as Docker not running. On a branch other than the default it's refused when a newer commit there has a run.
- The run list sorts by any column (click its header, again to flip) and filters as you type. It refreshes its rows every 3 seconds, and keeps the sort and filter in the URL's hash. Chips keep runs with a PR, runs without one, runs on the default branch, or releases. A push run on a branch with no PR offers Open PR, which opens one into the default branch titled from the commit's message. On start the daemon links older runs to their PRs and tags, and until then a run counts as neither with nor without a PR.

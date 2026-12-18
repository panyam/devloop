# dagbump

You release goutils, and now servicekit, oneauth, mcpkit, chakra and jaala each need a new
version, in that order. dagbump works out that order and runs the mechanical steps.

```
make install                # devloop and dagbump; or: go install github.com/panyam/devloop/cmd/dagbump@latest
```

## The plan file

A cascade runs through one file, `dagbump.plan`:

```
dagbump plan mcpkit --write        # waves, each unit's commits and dependency updates
# fill in bump and notes for each release unit, by hand or through an agent:
dagbump notes --agent 'claude -p --permission-mode plan'
dagbump apply                      # check the file, print the table
dagbump apply --dry-run            # print every step
dagbump apply --yes                # update, release, push, publish, wave by wave
```

`plan` first fetches origin's tags into every clone, so each unit's current version is its newest
tag on origin. A clone that fails to fetch gets a warning, and its versions come from its local
tags. `plan --write` records each unit's wave, action, current version and the commit it was
planned against. It also records the unit's commits, changed folders and dependency updates. It leaves
`bump`, `version`, `notes`, `only` and `skip` empty for whoever writes the notes.

A release pulls in each unit that depends on it. A lib joins as a release when a module it tags
requires the new version, or when a public package.json depends on it outside
`devDependencies`. An app joins as an update through any of its go.mod or package.json files,
private or not. For `devDependencies`, `npm_dev_deps` in `.dagbump.yaml` decides: by default
they count in an app, since its bundler builds them in, and not in a lib. A package listed in
`peerDependencies` and in another section counts through either one, and an update raises both
ranges.

`notes --agent` runs a command once per release unit with empty notes, in that unit's repo
folder. Units in one wave run in parallel, up to `--jobs`. The command reads a prompt on stdin:
instructions, then the unit's context as JSON. `$DAGBUMP_CONTEXT` names a file holding the same
JSON. The command prints optional front matter (`bump: minor`) and then the notes. Claude in
plan mode can read the repo and run `git show`, and it cannot edit anything.

An agent that is already running, such as the one driving the cascade, can write the notes itself
from the same prompt:

```
dagbump notes --next                 # the next unit needing notes, then its prompt
dagbump notes --prompt <unit>        # the prompt for a named unit, to hand a wave to helpers
dagbump notes --set <unit> < reply   # front matter, then notes, as --agent prints them
```

`--next` goes in wave order, so each prompt lists the versions earlier waves picked. It prints
nothing once every release unit has notes. `--set` refuses a skipped or released unit, a bump
other than patch, minor or major, and empty notes. Front matter in the reply replaces both
`bump` and `version`.

The prompt's context carries `counted_commits`: the unit's commits, leaving out dependency bumps
and `docs:` and `chore:` commits. More than 10 asks for at least a minor bump.

`apply` refuses a unit whose repo has commits the plan did not see, since its notes would
describe the wrong change set. It also refuses a release unit whose newest tag on origin differs
from the plan's `current`, such as a release made from another clone after the plan. Before each unit it reloads the graph, so each unit sees the tags
pushed by the units before it. After each unit it writes `status`, `released`, `tags` and
`error` back into the file. A rerun skips the units marked done.

`apply` runs each unit in a clean worktree, beside the clone, such as `agni/dagbump-apply`. It
sits at the same depth as the clone, so a relative `replace` in a go.mod still resolves. Say
agni's clone is in dev mode, with a `go.work`, npm links and a pre-push hook that runs `dagbump
dev check`. The worktree is detached at origin's default branch and has none of those, so the
tests build against the go.mod requires and the push goes through. Uncommitted files in the clone
don't block a unit, and a unit never edits the clone (issue 143).

- The plan's `head` has to be on origin's default branch, since `apply` releases what origin
  has. A plan written from a clone with unpushed commits, or from a `dev/` branch, is refused
  with a message to push or merge first.
- After a unit succeeds, `apply` removes the worktree. It then fast-forwards the clone when the
  clone is on its default branch with no uncommitted changes to tracked files, and says so when
  it isn't.
- A failed unit keeps its worktree, and the error gives its path. A rerun goes on there, so
  the update commit is still there.
- `--in-place` runs each unit in the clone itself, as before.

A release can fail after its tags are pushed, for example when `npm publish` fails. The repo has
moved, but the rerun doesn't refuse it. When a `failed` unit's tag at the planned version is on
origin, `apply` resumes the release with `release --resume` (see [Release steps](#release-steps))
and marks the unit done (issue 76). A release can also fail at its push, for example when a
pre-push hook refuses it. Then the commit and tag exist only in the kept worktree. When HEAD is
that tag, or the commit restoring in-repo replaces after it, and the tag sits on top of origin's
default branch, the rerun pushes the branch and tags first, then resumes.

A failed unit holds back only the units that wait on it in `waits_for`, directly or through
another held unit. Those keep their status and get `waits for X, which failed` as their error.
Every other unit still runs. `apply` exits non-zero at the end, with one line per failure and
the number of units each one held back.

Before the first unit, `apply` checks the npm login of every release that publishes to npm
itself; see [npm login](#npm-login).

When a repo moves mid-cascade, write a fresh plan and keep the work in the old one:

```
mv dagbump.plan old.plan
dagbump plan mcpkit --write --carry old.plan
```

`--carry` copies `bump`, `version`, `notes`, `only` and `skip` for each unit still at the same
version whose commits include every commit the old plan saw. Commits added since become a
warning on the unit, so you can extend its notes. A unit released or rebased since carries
nothing. A unit the old plan skipped stays skipped and counts as at its current tag: its
dependents don't wait on it, and `notes` leaves it out of `planned_versions`.

Notes go into the repo as well. dagbump adds an entry at the top of `CHANGELOG.md` when the repo
has one. It writes `docs/releases/<V>.md` when the repo has a `docs/releases` folder. Both land
in the `release: V` commit. The notes also become the marker tag's annotation and the GitHub
release body. Set `notes: {changelog: ..., file: ...}` in `.dagbump.yaml` to choose other
paths, or `none` to turn one off.

### Security releases

`dagbump plan --vuln` seeds a plan from vulnerability findings (issue 41). It scans every unit
in the manifest:

- Go: `govulncheck` in each module the unit tags. dagbump runs it as
  `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0`, so it builds with the Go on PATH.
  `DAGBUMP_GOVULNCHECK` replaces the command.
- npm: each lockfile folder's own audit, for production dependencies only. Private packages in
  a lib are skipped, as in a plan.

  | Tool | Scan | Fix |
  |---|---|---|
  | npm | `npm audit --omit=dev` | `npm audit fix --omit=dev` |
  | pnpm | `pnpm audit --prod` | overrides in `pnpm-workspace.yaml`, then `pnpm install` |
  | yarn v1 | `yarn audit --groups dependencies` | `yarn upgrade <pkg>@^<fixed>` |
  | yarn 2+ | `yarn npm audit --environment production --recursive` | `yarn up -R <pkg>` |

  yarn v1 can't move a transitive package without `resolutions` in package.json, and dagbump
  doesn't write those. So for yarn v1, only a direct dependency whose fix stays in its caret
  range counts. The scan prints a note for each one it leaves. yarn 2+ reports no fixed version,
  so `yarn up -R` moves the package as far as the declared ranges allow.

  For pnpm, dagbump writes one override per package and caret range, such as
  `'nanoid@>=3.0.0 <3.3.18': ^3.3.18`, at the highest floor the findings in that range need.
  An override never moves a package into another major, and it covers only the plan's
  findings. pnpm reads overrides from `pnpm-workspace.yaml` from version 10, so the update
  stops on an older pnpm. When the file is new, the fix commit adds it.

It keeps the findings a unit can fix:

- A Go finding counts only when the code calls the vulnerable function. It goes to the unit
  that reaches that function without passing through another manifest module. When the path
  runs through one of your libraries, that library fixes it, and the cascade carries the fix down.
- A standard library finding seeds apps only. A lib's `toolchain` line doesn't change the Go
  its users build with, so for a lib the scan prints a note to upgrade your Go instead.
- An npm advisory counts at `--vuln-severity` or above, moderate by default, and only when
  the fix stays in the installed version's caret range (its major, or its minor for 0.x). pnpm
  can list one advisory for two installed versions, and each is judged on its own.

Each unit with a finding joins the plan as a seed and gets a `security:` list:

```yaml
security:
  - id: GO-2021-0113
    kind: go
    dir: ""
    module: golang.org/x/text
    version: v0.3.5
    fixed: v0.3.7
```

`apply` fixes them in the unit's dependency update, before the check step:

- Go: `go get <module>@<fixed>`, with the highest fixed version any finding needs. A standard
  library finding runs `go get toolchain@go<fixed>`.
- npm: the fix command from the table above, once per lockfile folder.

The commit reads `deps: fix GO-2021-0113, ...`. Within a wave, units with findings run first.
The notes prompt asks for a Security section listing each advisory. A folder that fails to scan
prints `! not scanned:` and the rest of the scan goes on. The plan file lists those folders
under `not_scanned:`, each with the first line of its error, and `apply` repeats the count
above its table. `--carry` from a `--vuln` plan scans
again.

A project whose clone or `.dagbump.yaml` fails to load has no units. No plan can include it,
and a release of a library it uses does not cascade into it. `plan` prints `! not loaded, left
out of the plan:` with the error, the plan file lists it under `not_loaded:`, and `apply`
repeats the count. `list` shows it with `ERROR:` in its notes, and `status` counts it as a
clone warning.

## The manifest

The manifest lists the projects, one clone each. dagbump reads `--manifest`, else
`$DAGBUMP_MANIFEST`, else `~/.config/dagbump/dagbump.yml`. Keep it in a dotfiles repo and point
`$DAGBUMP_MANIFEST` at it. To keep separate lists, such as personal and work repos, point the
variable at another file on that machine or in that shell. `dagbump manifest` prints the file in
use and where its path came from. The manifest holds no edges and no release steps.
Every run reads each project's tracked go.mod and package.json files and builds the edges.

```yaml
owners: [panyam, turnforge]
roots: [~/newstack, ~/projects]
ignore_commits: ['^release: ']      # commit subjects that are not unreleased work
ignore_paths: ['**/*.md']           # files whose changes alone are not unreleased work
tools: {npm: pnpm}                  # default tool; enforce: true makes it the rule
projects:
  - name: mcpkit
    path: ~/newstack/mcpkit/main
  - name: blog
    path: ~/projects/blog/master
    kind: app                         # lib | app; default: lib when the repo has a semver tag
    depends_on: [s3gen]               # manual edge
    # skip: true leaves the project out
```

`ignore_paths` takes globs relative to each repo's root, and `**/` matches any depth. A commit
counts as unreleased only when it touches a file outside them, so a commit that changes only
`NEXTSTEPS.md` doesn't make a release due, but one that changes `NEXTSTEPS.md` and `ops.go`
does. The same rule decides which modules changed under `versioning: changed`. There is no
default. A repo's `.dagbump.yaml` can add more globs (issue 69).

### Release windows and freezes

```yaml
release_windows:
  - days: [mon, tue, wed, thu]
    hours: "09:00-16:00"              # end exclusive; 22:00-02:00 runs past midnight
    tz: America/Los_Angeles           # default: the local zone
freeze:
  - units: [mcpkit, s3gen/cli]        # unit or project names; none means every unit
    from: 2026-12-20                  # optional; both dates inclusive, local zone
    until: 2027-01-04
    reason: holidays
```

With `release_windows` set, `apply` checks the clock before each unit and stops at the first
one outside every window. The unit stays `pending`, so a rerun inside a window goes on from it.
`release` checks the same windows. `--ignore-window` runs anyway. A unit under a freeze stops
`apply` and `release` the same way, and `--ignore-window` does not lift it. `plan` adds a
`frozen until` warning to each frozen unit. A dry run prints where a real run would stop and
goes on.

`apply --max-releases N` stops before the next release once N units released in this run. App
updates don't count. A rerun goes on, so a large cascade can go out a few units at a time.

### Credentials and private registries

dagbump runs git, gh, go and npm as you would, so each one finds its credentials the usual way.

- **git** fetch and push use your git credential helpers or ssh keys.
- **gh** and **glab** use their own logins. For a host that needs a different identity, such as
  a GitHub App or a GitHub Enterprise Server, give the manifest a `token_cmd` for that host:

  ```yaml
  hosts:
    github.com:
      token_cmd: your-app-token-helper   # any command that prints a token
    ghe.example.com:
      token_cmd: op read op://ci/ghe/token
    git.corp.example:
      forge: gitlab                    # a self-hosted GitLab
  ```

  dagbump runs a host's `token_cmd` once per run, the first time a repo on that host calls gh
  or glab, and never prints the token. gh gets it as `GH_TOKEN` for github.com and `*.ghe.com`, and as
  `GH_ENTERPRISE_TOKEN` with `GH_HOST` for any other GitHub host. glab gets `GITLAB_TOKEN` with
  `GITLAB_HOST`, and `GLAB_NO_PROMPT=1` on every call. `status --post` uses gh's own login.
- **The forge** is GitLab for gitlab.com and GitHub for any other host. A self-hosted GitLab sets
  `forge: gitlab` under its host, with or without a `token_cmd`. On GitLab a merge request takes
  the place of a PR, and its head pipeline takes the place of the checks. GitLab has no
  prerelease flag, so a prerelease version gets an ordinary release there.
- **The Go proxy wait** reads `GOPROXY`, `GONOPROXY` and `GOPRIVATE` from `go env`, so a private
  proxy such as Athens or Artifactory works. A repo the forge calls private or internal skips
  the wait, since a public proxy never serves it. It warns unless `GOPRIVATE` or `GONOPROXY`
  covers the module, because a dependent's `go get` asks the proxy too and fails. Credentials come from `$NETRC` or `~/.netrc`, the
  file the go command reads, or from a `user:pass@` in the `GOPROXY` URL. A 401 or 403 stops
  the wait at once.
- **npm** `view` and `publish` read `.npmrc`: scoped registries, `registry=` and `_authToken`.

#### npm login

npm answers an unauthenticated publish of a new package with `404 Not Found`, which doesn't
mention auth. The publish runs after the tags are pushed, so `release` runs `npm whoami` (or
`pnpm whoami` for a pnpm package) before it writes anything, and `apply` runs it for every npm
release before its first unit. An error or an empty answer stops the run (issue 77).

pnpm reads registry auth from its own global config before `~/.npmrc`. On macOS that file is
`~/Library/Preferences/pnpm/config.yaml`, under `_auth`. When it holds a stale token, `npm
whoami` works and `pnpm whoami` fails with 401. Run `pnpm login`, or delete the `_auth` entry
so pnpm falls back to `~/.npmrc`.

An npm account with 2FA needs a one-time code on every publish. `release --otp 123456` and
`apply --otp 123456` pass one code to each publish, but a code expires in about 30 seconds.
For a longer run, give the manifest a command that prints a fresh code. dagbump runs it at each
publish:

```yaml
npm_otp_cmd: op item get npm --otp
```

### Tools

Each npm package gets one tool, npm, pnpm or yarn, chosen in this order:

1. `tools: {npm: pnpm}` in the repo's `.dagbump.yaml`
2. `packageManager` in the package.json (the corepack pin)
3. the nearest lockfile, walking up to the repo root
4. `tools.npm` in the manifest
5. npm

dagbump warns when a declared tool disagrees with the lockfile. `update` installs with the
chosen tool, and a direct publish uses `pnpm publish` for pnpm packages, so `workspace:` specs
get rewritten. Setting a package's version is a plain edit of package.json, so no tool runs
for that step.

To make one tool the rule, set it in the manifest:

```yaml
tools:
  npm: pnpm
  enforce: true
```

With `enforce`, `update` refuses to install with another tool, and `release` refuses to
publish with one. The refusal names the fix (`pnpm import`, then commit `pnpm-lock.yaml`). A repo
opts out by naming its own tool in its `.dagbump.yaml`. `dagbump list --json` shows each
package's tool and where the choice came from.

`discover` scans each root's children and grandchildren for clones. It groups the clones by
remote and picks one per repo. A clone on the default branch wins, then a folder named main or
master, then a clean tree, then the newest commit. Existing entries keep their path.

## Per-repo config

Each repo can carry a `.dagbump.yaml` at its root. It says which Go modules and npm packages
share a version, and how a release runs. With the file present, `dagbump release` runs every
step itself, and the repo's `make tag`, `tag-push` and `bump-root` targets are no longer needed.
Without the file, dagbump falls back to those make targets. After the push it still waits for
the Go proxy to serve each module the targets tagged (step 9 below), then creates the GitHub
release. Version files other than `VERSION` are up to `make bump-root`, since `version_files`
lives in the file.

`dagbump init <project>` proposes the file from the repo's tags. It puts the modules tagged at
the latest release, every public package.json, and `VERSION` into one lockstep unit. Review the
proposal, then add `--write`.

A repo with one version line puts the fields at the top level:

```yaml
# goapplib: Go module, two npm packages and VERSION share one version; CI publishes npm.
modules: [.]
npm: [tsappkit, tsappkit-solid]
version_files: [VERSION]
publish: {npm: ci}
```

```yaml
# mcpkit: 22 sub-modules tagged with the root; strip in-repo replaces at the tag.
modules: [., cmd/*, ext/*, stores/redis, experimental/ext/**, experimental/integrations/*,
          examples/mcpskills-walkthrough, tests/e2e, tests/keycloak]
npm: [experimental/ext/rooms/ts]
strip_replaces: true
publish: {npm: ci}
hooks:
  pre_tag: [make -s verify-submodule-deps]
```

A repo with several version lines lists them under `units`. The first unit is the main unit.
It carries the root tag and takes every module and package that no other unit claims. Another
unit is named `project/unit` in plans, tags only its own `<dir>/vX` tags, and waits in the plan
until the units it depends on have released.

```yaml
units:
  - modules: [., ext/*]
  - name: agent
    modules: [agent/**]
    versioning: changed
```

| Field | Meaning |
|---|---|
| `modules` | go.mod folders tagged with the unit. `.` is the root, `*` one segment, `**` any depth. Default: every module with a tag of its own |
| `follow` | Untagged go.mod folders (examples, docs) that belong to the unit. Default for the main unit: every module nobody claims |
| `pin_followers` | Which pins a follower moves at a release: `root` (default), `all` or `none`. Requires at `v0.0.0` or the zero pseudo-version never move |
| `npm` | package.json folders that get the unit's version. Default for the main unit: every public package.json |
| `version_files` | Files that hold the bare version. Default: `VERSION` if tracked. A file that had no `v` keeps none. `file.json:dotted.key` sets one string inside a JSON file, such as `docs/content/SiteMetadata.json:version`. `{file: Dockerfile, match: 'ARG VERSION=(\S+)'}` replaces the one capture group in every match of a Go regex. Each match keeps a `v` only if it had one. A pattern that matches nothing stops the release before the tag. `plan` rejects a pattern that does not compile or has other than one group |
| `versioning` | `lockstep` (default) tags every module each release. `changed` tags the modules changed since their own last tag, plus the unit's modules that require them |
| `strip_replaces` | Tag a commit without in-repo replaces, then restore them, so `go install pkg@vX` works |
| `publish.npm` | `direct` (dagbump runs npm publish), `ci` (a workflow publishes on the tag) or `none`. Default: `ci` when a workflow mentions npm publish |
| `publish.github_release` | Default true |
| `publish.npm_provenance` | Adds `--provenance` to a direct npm publish. npm accepts it only from a CI run with OIDC, so `plan` warns when `apply` runs elsewhere, or when a workflow publishes the unit |
| `notes.changelog`, `notes.file` | Where notes land. Default: `CHANGELOG.md` if present, `docs/releases/{V}.md` if that folder exists. `none` turns one off |
| `hooks.pre_tag`, `post_tag`, `post_release` | Shell commands run in the repo root with `V` and `NOTES` set |
| `check` | Runs once after a dependency update, in place of the default check step. See [The check step](#the-check-step) |
| `vet` | How `go vet` gates a dependency update: `baseline` (default) fails only on findings the update adds, `strict` fails on any finding, `off` skips vet. See [The check step](#the-check-step) |
| `pr`, `pr_timeout` | `pr: true` runs this repo in PR mode on every `apply`, `release` and `update --push`; see [PR mode](#pr-mode). `pr_timeout` bounds the wait for checks. Default 30m |
| `tools.npm` | Top level only. This repo's npm tool: `npm`, `pnpm` or `yarn`. Overrides detection and the manifest's enforced choice |
| `kind`, `ignore_commits` | Top level only. Same meaning as in the manifest |
| `ignore_paths` | Top level only. Globs added to the manifest's `ignore_paths` for this repo |
| `npm_dev_deps` | Top level only. Whether a release of a package in `devDependencies` pulls this repo into a plan. Default: true for an app, false for a lib |
| `signing.tags`, `signing.commits` | Top level only. Sign the tags (`git tag -s`) and commits (`git commit -S`) dagbump makes, with the key and format in your git config: gpg, ssh or gitsign |
| `extends` | Top level only. Preset files merged under this one. See [Presets](#presets) |

### Presets

Repos that share `publish`, `hooks` or `notes` settings can keep them in one preset file:

```yaml
# ~/dotfiles/shared/dagbump/go-lib.yaml
publish: {npm: ci, github_release: true}
hooks:
  pre_tag: [make -s verify]
```

```yaml
# a repo's .dagbump.yaml
extends: [~/dotfiles/shared/dagbump/go-lib.yaml]
modules: [., cmd/*]
```

`extends` takes paths. A path starting with `~/` is under your home folder, and a relative path
is relative to the file that names it. dagbump merges the presets in list order, then the repo's
own fields on top. A mapping, such as `publish` or `hooks`, merges key by key. Any other field
the repo sets replaces the preset's, lists included, so `npm: []` in the repo means none even
when a preset lists packages. A preset can extend other presets, up to 5 deep. A missing preset,
a cycle or a bad field fails the load, and the error names the file. A rule that spans files,
such as `units` in a preset with `modules` in the repo, is checked after the merge and reported
against `.dagbump.yaml`.

The plan file records a hash of each preset under the unit's `presets:`. A preset can live
outside the repo, so it can change while the repo's HEAD stays put. `apply` refuses a unit whose
preset changed since the plan, as it does for a repo that moved.

To release one module of a lockstep unit without the rest, run
`dagbump release mcpkit --version v0.9.1 --only ext/auth`. That call tags `ext/auth` and every
module of the unit that requires it. The unit's other modules keep their versions.

### Moving a repo off its make targets

1. Run `dagbump init <project>` and compare its module list with the Makefile's tag list.
2. Commit `.dagbump.yaml`, then run `dagbump release <project> --version vX --dry-run` and
   compare the steps with `make tag-push`.
3. Replace the release targets with one call:
   `release: ; dagbump release --version $(V) $(if $(NOTES),--notes $(NOTES))`.
4. Keep the scripts that CI still runs, such as goapplib's `check-versions.sh`, mcpkit's
   `rooms-ts-version.sh check`, and `release-replaces.sh restore` in vulncheck.yml.

## Commands

| Command | What it does |
|---|---|
| `discover [roots] [--owner o] [--write]` | Scan folders and merge new repos into the manifest |
| `init [project] [--write]` | Propose a `.dagbump.yaml` from the repo's tags and files |
| `add <path>` / `remove <name>` | Edit the manifest by hand |
| `link <dependent> <dependency>` / `unlink` | Add or drop a manual edge |
| `list [--pretty] [--html f] [--svg f] [--open]` | Version, unreleased commits, lagging deps and warnings per project. `--pretty` draws a boxed table and wraps the notes inside their cell. `--html` writes a self-contained page with the DAG in waves and a sortable table. Hover a unit to trace its deps, click it for its commits and lagging deps. `--svg` writes the graph alone. devci serves the same page, with each repo's CI, at `/tree` (package `dagbump/graphview`) |
| `graph [--dot]` | The whole DAG in release waves |
| `status [--markdown] [--fetch] [--post owner/repo[#N]]` | What needs attention: libraries with unreleased commits, units lagging a dependency, clone warnings (including clones behind origin), and what `plan --changed` would release. `--markdown` prints it for a GitHub issue. `--fetch` fetches every clone first. `--post` writes the report to an issue; see [Status report](#status-report) |
| `plan <seeds> \| --changed \| --vuln [--exclude x] [--to y] [--write] [--carry old]` | The seeds plus everything downstream, in waves, with an action each. A project name seeds all its units. `--to agni` keeps only agni and what it depends on. `--write` saves `dagbump.plan` |
| `notes [plan] --agent cmd` | Fill bump and notes in the plan file through an agent |
| `apply [plan] [--dry-run \| --yes] [--proxy-wait 10m] [--check-level test\|build] [--max-releases N] [--ignore-window] [--otp code] [--in-place]` | Check the plan file, then run it wave by wave |
| `context <name>` | Commits, merges, diffstat and pending updates since the last tag, for writing notes |
| `update [name] [--push] [--wait 10m] [--check-level test\|build]` | Move deps on other units to their latest tags, tidy, check, commit. Waits for CI-published versions to appear |
| `release [name] --version vX \| --bump b [--notes f] [--only dirs] [--otp code]` | Tag, push, publish |
| `release [name] --resume [--version vX]` | Finish a release whose tags are already on origin. See [Release steps](#release-steps) |
| `release [name] --next-patch [--no-github-release]` | Tag the next patch, or exit 0 when nothing is unreleased. `--no-github-release` pushes the tags without a forge release. See [Staged releases](#staged-releases) |
| `publish [name] [--tag vX]` | Create the forge release for a tag that `--no-github-release` pushed |
| `dev on\|off\|push\|status\|watch [name]` | Build a repo against local clones of its dependencies. See [Dev mode](#dev-mode) |

Every command takes `--json`, and `update`, `release` and `publish` take `--dry-run`. `init`,
`context`, `update`, `release` and `publish` default to the repo holding the current folder, so a
Makefile can call `dagbump release` without a manifest.

## Status report

`dagbump status --fetch --post owner/repo` keeps one pinned issue up to date with the report.
It looks for the open issue titled "dagbump status" and replaces its body. When there is none,
it creates and pins one. `--post owner/repo#N` writes to issue N instead. `--fetch` runs `git
fetch --tags` in every clone first, so the report sees releases made on other machines or by
CI. It moves no working tree, so a clone behind origin shows up as a warning. `--dry-run` prints
the `gh` commands.

Run it nightly. With cron (`crontab -e`):

```
30 6 * * * zsh -lc 'dagbump status --fetch --post panyam/devloop' >> ~/.cache/dagbump-status.log 2>&1
```

With launchd, save this as `~/Library/LaunchAgents/dev.dagbump.status.plist` and load it with
`launchctl load` followed by that path:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>dev.dagbump.status</string>
  <key>ProgramArguments</key>
  <array><string>/bin/zsh</string><string>-lc</string><string>dagbump status --fetch --post panyam/devloop</string></array>
  <key>StartCalendarInterval</key><dict><key>Hour</key><integer>6</integer><key>Minute</key><integer>30</integer></dict>
  <key>StandardOutPath</key><string>/tmp/dagbump-status.log</string>
  <key>StandardErrorPath</key><string>/tmp/dagbump-status.log</string>
</dict>
</plist>
```

The login shell (`zsh -lc`) picks up `$DAGBUMP_MANIFEST` and the `gh` login.

## How it decides

- A module is *published* when it has its own tag (`v1.2.3`, or `ext/auth/v1.2.3` for a
  sub-module). An edge *propagates* when the requiring module is the repo root or a published
  sub-module. A release of the dependency then forces a release of the dependent. Edges from
  examples and docs sites don't propagate, but `update` still moves them.
- A dependency *lags* when its required version is below the latest tag for that module.
  For npm, dagbump compares the locked version, or the floor of the spec. A `*` spec with no
  lock never lags. It finds the lockfile by walking up from the package to the repo root:
  `pnpm-lock.yaml` (v6 and v9 importers, and v5), `yarn.lock` (v1 and berry), or
  `package-lock.json`. The lockfile also picks the tool `update` runs: `pnpm add` / `pnpm update`,
  `yarn add` / `yarn upgrade`, or `npm install` / `npm update`.
- Before a pnpm install, `update` adds the new version to `minimumReleaseAgeExclude` in
  `pnpm-workspace.yaml`, when the file keeps that list. Without that entry pnpm refuses a version
  published minutes ago.
- `plan` reads live state. Rerun it after each release to see what is left.

### The check step

`update` and `apply` check a dependency update before they commit it. The check runs after every
edit: the Go requires, `go mod tidy`, and the npm adds. So it sees the new versions on both sides
(issue 25).

| Level | Go module that changed | npm package that changed |
|---|---|---|
| `test` (default) | `go vet ./...`, then `go test -vet=off ./...` | its `build` script, then its `test` script |
| `build` | `go build ./...` | its `build` script |

- By default vet fails only on findings the update adds. Before the first edit, dagbump records
  `go vet -json ./...` findings in each Go folder it will change. After the edits it runs vet
  again and fails on findings missing from that first run. Older findings print as a warning on
  the unit. A finding matches on its file, check and message, and its line number doesn't
  count. `go test` runs with `-vet=off`, since its own subset of vet would fail on the old
  findings. `vet: strict` in `.dagbump.yaml` goes back to plain `go vet ./...` and `go test
  ./...`, and `vet: off` skips vet (issue 75).
- npm scripts run through the package's tool, such as `pnpm run build`. A package without the
  script skips it. So does the placeholder test script that `npm init` writes.
- The check runs with `CI=true`, so test runners like vitest and jest run once instead of
  watching.
- A repo's `check:` in `.dagbump.yaml` replaces all of this. It runs once, from the repo root.
  Set it when the tests need a database or Docker, or pass `--check-level build`.
- `--no-build` on `update` skips the check.
- With a local replace or `link:`, the check builds against the local clone. `plan` warns that
  the check proves nothing about the release.

## Release steps

`release` refuses when the tree is dirty, when the clone is off its default branch, when a
dependency lags, or when nothing is unreleased. With a `.dagbump.yaml` it runs these steps:

1. Write `V` to the version files and to each package.json in the unit.
2. Pin the tagged modules to `V` on each other, adding an in-repo replace where one is missing,
   so `go mod tidy` resolves `V` before it exists. A replace that names a version
   (`replace M v0.1.0 => ../`) would stop applying at `V`, so dagbump rewrites it without the
   version. Followers move per `pin_followers`. Tidy.
3. Run the `pre_tag` hooks and commit `release: V`.
4. With `strip_replaces`, commit the tree without in-repo replaces.
5. Tag. The marker tag goes first: the root tag for the main unit, and it carries the notes.
   Then a `<dir>/V` tag goes on each module.
6. Restore the replaces in a new commit, then run the `post_tag` hooks.
7. Push the branch, then the marker tag alone, then the rest in one push. GitHub raises no push
   event for a push carrying many tags, so the marker tag goes first on its own. In PR mode the
   commits reach the branch through a PR first; see below.
8. Run `npm publish` when `publish.npm` is direct.
9. Wait, up to `--proxy-wait` (default 10m, 0 skips), until the Go module proxy serves each
   tagged module's `@v/V.info`. A dependent's CI that asks the proxy for a tag before the proxy
   has seen it gets a 404. The proxy can cache that 404 for hours. The wait reads your own
   `GOPROXY` and skips modules matching `GOPRIVATE` or `GONOPROXY`, and it skips the check when
   the first proxy entry is `direct` or `off`. It asks for one module at a time, root first and
   then each module after the in-repo modules it requires, and moves on once that module serves.
   Polls of one module back off from 15s to 1m. Each first request makes the proxy fetch the
   repo from GitHub. A burst of them can get one refused, and the proxy then caches that failure
   for that module alone (issue 47).
10. Create the forge release (`gh release create`, or `glab release create` on GitLab), then the `post_release` hooks. The release comes after the proxy
    wait, so a workflow on `release: published` starts once every module serves. When the wait
    times out, dagbump still creates the release and then reports the error.

Steps 8 to 10 are the only ones that run after the push. When one fails, `release --resume`
finishes the release. It reads everything from git, so it needs no plan file. The version is
`--version` or the unit's latest tag. The tags are the unit's tags at that version. The npm
packages are those whose package.json at the tag holds the version. The notes come from the
marker tag's annotation. dagbump writes that annotation with `--cleanup=verbatim`, so markdown
headings survive. Resume refuses unless the marker tag is on origin and origin's default branch
contains it. It then runs steps 8 to 10. It skips a package npm already serves, the proxy wait
returns at once for a served module, and an existing GitHub release is left alone.

A repo whose tag CI fetches its own modules through the proxy, such as a vulncheck of each
module, can run on the release event to stay out of the race:

```yaml
on:
  release:
    types: [published]
```

## Staged releases

A repo in local CI mode can tag each green merge and run the heavy release checks later (issue
91). Two commands split a release in two:

```make
tag-next:
	go run github.com/panyam/devloop/cmd/dagbump@v0.8.1 release --next-patch --no-github-release --allow-lagging --branch $(LOCAL_CI_BRANCH)
```

`go run` with a version pins dagbump, so an old install on the machine can't break the target.
devci runs `make tag-next` in a worktree detached at the green commit, with `LOCAL_CI_BRANCH`
set. `--branch` lets a HEAD detached at `origin/<branch>` release as if on that branch, and
refuses any other detached HEAD. `--allow-lagging` tags what main tested, with the dependency
versions it pins; a cascade catches dependents up separately.

1. `release --next-patch` releases the next patch version. When nothing is unreleased since the
   last tag, it prints `nothing to tag` and exits 0. A version tag at HEAD leaves nothing
   unreleased, so a runner can call it after every green run.
2. `--no-github-release` runs steps 1 to 9 and stops before step 10. A direct npm publish (step 8) waits too, with its `npm whoami` check, so a runner with no npm login can tag. The tag push still starts
   tag workflows, such as an npm publish from CI. Without `--notes`, the marker tag's annotation
   lists the merges on the default branch's first-parent line since the last tag, a GitHub
   merge as `#N title`, then the direct commits. It skips `ignore_commits` subjects and
   `ignore_paths`. These notes go on the tag only, not into the changelog.
3. `dagbump publish` later creates the forge release for the unit's newest version tag, or
   `--tag vX.Y.Z`, which starts workflows on `release: published`. Before that, it adds the
   version's entry to the changelog (and notes file) from the same notes, and pushes it as
   `release: notes for vX.Y.Z`, unless the version has an entry already or the repo sets
   `notes.changelog: none`. Its notes list the merges and
   direct commits since the newest published release below that version. With no earlier
   release, or nothing to list, they are the tag's annotation. It refuses a tag that origin lacks,
   and a unit with `publish.github_release: false`. Then it runs steps 8 to 10 as `--resume`
   does, so a tag that already has a release is left alone.

`publish` honours release windows and freezes as `release` does.

A staged tag publishes no npm package until its release exists. A dependent's update then
waits for a version that never arrives, and fails after `--wait`. `dagbump plan` warns first.
It runs `npm view` on each npm version a unit's update moves to, when the plan doesn't release
that upstream itself. For each version npm doesn't serve, it prints a `! npm has no` line, and
then suggests `dagbump publish <upstream>`.

## Dev mode

Say you change goapplib for agni. Without dev mode, goapplib needs a tag and a release, and
agni needs its require bumped, before agni can build the change. Dev mode points agni at the
local clones instead.

```bash
cd ~/projects/Agni/main
dagbump dev on                          # link every manifest project below agni, print a summary
dagbump dev on --to goapplib=../gal-x   # link goapplib to a feature worktree instead
dagbump dev status                      # each link: HEAD, moved, uncommitted, pushed
dagbump dev watch                       # run each linked npm package's watch script
dagbump dev push                        # pin moved clones' pushed HEADs, commit, push
dagbump dev tag                         # tag agni vX.Y.Z-dev.N over those pins
dagbump dev check                       # what the pre-push hook runs; fails until dev push
dagbump dev release --agent '<cmd>' --yes  # land the work on main, release up to agni
dagbump dev off --release               # unlink and write a plan up to agni
dagbump dev off                         # unlink
```

`dev on` links every manifest project below the repo, not only its direct dependencies. A
local clone can require newer shared dependencies than the repo pins, and Go then lifts them
for the whole build. Linking one clone alone can then break the build. No tracked file changes:

- Go links are `replace` lines in an untracked `go.work`, listed in `.git/info/exclude`. When
  the repo tracks its own `go.work`, `dev on` writes `dev.go.work` beside it, with the tracked
  `use` lines. Go reads it only with `GOWORK` set to its path, and `dev on` prints the `export`
  line. devloop sets `GOWORK` for its rule commands when it finds `dev.go.work` between the
  project root and the git root.
- npm links replace the installed `node_modules` entries with links to the clones. A linked
  package serves the clone's built output. `dev watch` runs each linked package's `watch`,
  `dev` or `build:watch` script until stopped, and a devloop rule can run it. `pnpm install`
  puts the entries back, and `dev on` again relinks them.
- Node resolves a linked package's imports from the clone's real folder. Say agni and the
  goapplib clone both install solid-js. The page then loads two copies, and `dev on` warns.
  Have the bundler dedupe it, such as Vite's `resolve.dedupe`.
- A linked package can depend on another linked package. goapplib's tsappkit-solid devDepends
  on tsappkit `^0.1.0`, so its own `node_modules` holds the published 0.1.0. `dev on` links that
  entry to the goapplib clone's `tsappkit` too, and `dev off` puts it back.
- Two repos in dev mode can share such an entry. Say chakra's `dev on` linked it first. agni's
  `dev on` then records it as shared, and its summary shows `(chakra)`. `dev off` in agni
  leaves it alone. `dev off` in chakra leaves it linked too, and hands it to agni, so agni's
  own `dev off` restores the published copy.
- `dev on` saves what it did, and each clone's HEAD, in the git folder (`dagbump-dev.json`),
  so each worktree has its own dev mode. `dev off` undoes it and leaves the exclude lines,
  since worktrees share them.

Two repos in dev mode can need one clone. Say agni is in dev mode and has committed in
`~/newstack/servicekit/master`. chakra's `dev on` then links its own worktree,
`~/newstack/servicekit/dev-chakra-main`, on branch `dev/chakra-main` from origin's default
branch. Otherwise chakra's `dev push` would pin agni's commits. `dev on` makes a worktree like
this for a clone in three cases:

- another repo in dev mode works in it: the clone moved since that repo's `dev on`. A clone
  another repo only links is shared, since `dev on` links every project below a repo.
- it has uncommitted changes to tracked files.
- it is off its default branch.

A new worktree gets `install` and `build` for its public npm packages when the repo uses npm,
since a link serves built output. `dev on` prints each worktree and why, and `dev status`
marks it `own worktree`. Work on that dependency in the worktree. `dev on` again keeps it.
`dev off` removes it when it holds no uncommitted changes and no commits missing from every
remote branch. It also deletes the branch when the branch has no commits past the default
branch. `--share` links the clones as they are, as before.

Before you work in a dependency, run `dagbump dev status` in its folder. It lists each repo in
dev mode that links any folder of that project, the folder, and whether it is that repo's own
worktree or has moved since its `dev on`.

A plan run from a repo in dev mode keeps to that repo and what it depends on. Say chakra is in
dev mode and you run `dagbump plan goapplib` there. The plan releases goapplib and the projects
between it and chakra, then chakra. It leaves out jaala, agni and declaire, since they depend
on chakra. `plan` says so on stderr. `--cascade` adds the dependents, and `--to` and `--changed`
work as before. A seed above the repo, such as `plan agni` in chakra, also plans as before.

`dev push` makes the pushed branch build in CI without the links. It pins the Go requires on
each clone whose HEAD moved since `dev on` to that HEAD with `go get`, tidies, commits
`Pin dev deps`, and pushes. A HEAD at a tag pins to the tag, and an untagged HEAD pins to a
pseudo-version. `--only goapplib` pins only the clones it lists, and `--all` pins every link.
`dagbump push` runs the same command.

`dev push` first pushes each picked clone with a HEAD on no remote branch, when the clone is on a
branch other than its default. Say goapplib's change sits in `goapplib/dev-agni-main`, the worktree `dev on`
made for agni. `dev push` runs `git push -u origin dev/agni-main` there, then pins agni to that
HEAD. It refuses when the repo or a picked clone has uncommitted changes, and when a picked
clone's unpushed HEAD is detached or on its default branch: a push to main skips the repo's
review, so that push is yours. `dev off --pin` pins without pushing, then unlinks.

A picked npm package with commits since its last release gets a dev prerelease. Say goapplib
is at v0.8.36 and origin already has v0.8.37-dev.1. `dev push` cuts v0.8.37-dev.2:

- It checks out goapplib's HEAD detached, sets the version files, runs the `pre_tag` hooks,
  commits `release: v0.8.37-dev.2`, tags it, and pushes only the tag. goapplib's branch doesn't
  move, and `RELEASE_NOTES.md` gets no entry.
- npm gets the version under the `dev` dist-tag, and `latest` still points at v0.8.36. With
  `publish: {npm: direct}` dagbump runs the publish. With `ci`, the GitHub prerelease starts the
  repo's workflow. That workflow needs `--tag dev` for a prerelease. `dev push` waits up to
  `--wait` for npm to serve the version.
- agni pins `0.8.37-dev.2` exactly, and its Go requires on goapplib's unit pin to the tag. The
  install replaces the `node_modules` links, so `dev push` links them again.

A dev tag pins the commit it was cut from. Once goapplib moves past it, the next `dev push`
cuts v0.8.37-dev.3.

`dev tag` cuts the same kind of prerelease of the repo itself. Say agni is at v0.21.0 and `dev
push` has pinned goapplib's pseudo-version. `dev tag` tags agni v0.21.1-dev.1 on a detached
commit, pushes only the tag, and publishes any npm package under `dev`. A dependent can require
it to try the change before anything releases. It refuses until `dev check` passes, and when
agni has uncommitted changes or an unpushed HEAD.

`dev on` also makes the clone's pre-push hook run `dagbump dev check`. Say you commit in
goapplib and run a plain `git push` in agni. The check fails, lists goapplib and the steps `dev
push` would take, and the push stops. It fails too when a linked clone has uncommitted changes,
since CI can't build those. Outside dev mode the hook runs nothing. With no hook, `dev on` runs
`scripts/local-ci install-hook` when the repo has it, and otherwise writes a hook of its own.
It adds the guard block after the shebang of a shell hook that lacks it, and refuses a tracked
hook. local-ci's shim has the same block (panyam/ci-actions). `git push --no-verify` skips
the hook.

When one picked clone requires another, `dev push` pins the requiring clone first. Say
goapplib's change needs an unreleased servicekit change. `dev push` commits `Pin dev deps` in
goapplib, pinning servicekit, and pushes goapplib. Then agni pins goapplib's new HEAD.

`release` refuses a unit that requires a pseudo-version or a `-dev` prerelease of a manifest
module, and `plan` adds that module's unit as a release ahead of it. Once it releases, the require lags the tag and
`apply` updates it. `dev off --release` writes `dagbump.plan` seeded with the repo and each
moved clone that has unreleased commits, kept to the repo and what it depends on (`plan --to`).
Fill in bump and notes, then run `apply`. `apply` releases from a clean worktree of origin's
default branch beside the clone the plan was written from, so push or merge the work first.

`dev release` does that without leaving dev mode, and first gets the work onto main. Say agni changed
goapplib in `goapplib/dev-agni-main`, and `dagbump push` pinned it. `dev release` takes each
picked clone, dependencies first, and then agni:

- On another branch, such as `dev/agni-main`, it merges origin's default branch in, runs the
  unit's Go checks with `GOWORK=off`, pushes the branch and fast-forwards origin's default branch
  to it. If origin moved meanwhile, it merges again, up to three times. A conflict aborts the
  merge and stops.
- On the default branch, origin must already have HEAD. That push is yours.

Then it writes `dagbump.plan` kept to agni and what it depends on, from the folders dev mode
links. `--agent` fills bump and notes, and `--yes` applies the plan. After the apply, each link's
HEAD becomes the new dev on baseline, so the next `dagbump push` pins only later work.

dagbump's own Go commands run with `GOWORK=off`, so `update`, `release` and the check step
never build against the links.

## PR mode

A repo with branch protection rejects a direct push to its default branch. `--pr` on `apply`,
`release` and `update --push`, or `pr: true` in the repo's `.dagbump.yaml`, sends the commits
through a pull request instead:

1. Steps 1 to 6 run as usual, so the tags exist only in the local clone.
2. The commits go to branch `dagbump/<unit>-<V>` (`dagbump/<unit>-deps` for an update), and a
   PR opens against the default branch with the notes as its body.
3. dagbump waits up to `--pr-timeout` (default 30m) for the PR's checks. A PR with no checks
   after a minute counts as passing.
4. It merges with a merge commit (`gh pr merge --merge`, or `glab mr merge` on GitLab). A merge
   commit keeps the PR's commits, so the local tags still point at commits on the default
   branch. Squash and rebase merges would not, so PR mode refuses a GitHub repo with merge
   commits turned off, or a GitLab project whose merge method is fast-forward.
5. The local branch fast-forwards to the merge, and steps 7 to 9 push the tags and publish.

Checks run on the updated dependencies before any tag goes out (issue 25).

A failed check, a refused merge (an approval is missing) or a timeout stops the unit. dagbump
deletes the local tags and resets the branch to origin's, and the PR stays open. The rerun
rebuilds the commits. When the PR branch already holds commits with the same trees, dagbump
moves the tags onto them and skips the push, so the PR keeps its checks and approvals. In
`apply`, a unit in PR mode stays `pending` until its PR merges, so a rerun redoes the update.

PR mode needs a `.dagbump.yaml`, since the make-target path tags inside `make tag`. It needs
a github.com origin and the `gh` CLI, or a GitLab origin and the `glab` CLI.

`update` and `release` set GOPRIVATE to the projects' module paths. `go mod tidy` then
resolves a tag pushed a moment ago, without waiting for proxy.golang.org. npm specs that start
with `link:`, `file:` or `workspace:` count as local, like a Go replace, so dagbump never
updates them.

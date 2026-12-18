# dagbump

The library is here; the CLI is `cmd/dagbump`. User docs (plan file, config fields, release
steps, `notes`, `status`) are in `cmd/dagbump/README.md`. Update that README with any flag or
config change.

## Tests

- Tests build git repos in `t.TempDir()` with the helpers in `dagbump_test.go` (`repo`,
  `commitFile`, `manifestFor`) and `planfile_test.go` (`applyFixture`, `writePlan`).
- Call `manifestFor` before pointing a fixture's `origin` at a bare remote. Discovery keeps a
  repo only when its remote's owner is `acme`, so a later `manifestFor` finds nothing.
- `commitFile`'s message is also the file content and the commit subject.
- Untracked files don't make a clone dirty (`git status --untracked-files=no`). Modify a tracked
  file to get the "has uncommitted changes" warning.
- Release and apply tests run with `ProxyWait` 0 and never reach proxy.golang.org. A test of
  the proxy wait uses `fakeProxy` in `goproxy_test.go`, which sets `GOPROXY` and shortens
  `proxyPollInterval`. `proxyThenGh` there merges proxy hits and `gh` calls into one event
  list, for tests that check which came first.
- `vuln_test.go` replays captured govulncheck, npm, pnpm and yarn audit JSON. `DAGBUMP_GOVULNCHECK`
  and a fake `npm` or `yarn` on PATH stand in for the scanners.
- PR-mode tests use `newPRFixture` in `pr_test.go`: a bare remote and a fake `gh` whose
  `pr merge` does a real `--no-ff` merge into it. Set the fixture's `Remote` to github.com,
  since the bare path hides the owner.
  `newGitLabFixture` in `forge_gitlab_test.go` adds a fake `glab` the same way.
- The package takes about 25s, because every fixture runs real git and go commands.

## Behaviour worth knowing

- `apply` reloads the graph before each unit and refuses a unit whose repo moved since the plan.
  `plan --write --carry <old>` rewrites the plan and keeps notes and skips (issue 27).
- `apply` runs each unit in `applytree.go`'s worktree, detached at origin's default branch, by
  pointing the manifest spec at it with `DetachedAs` and `DetachedAhead`. Apply tests that move a
  repo have to push the commit, since an unpushed one never reaches that worktree (issue 143).
- With `strip_replaces`, release step 4 drops three sets of replaces: those read at load, those
  step 2 adds, and, in a real run, whatever a re-read of each tagged go.mod finds (issue 34). A
  new step that edits go.mod before tagging is covered by the re-read.
- The notes prompt is built once in `unitPrompt`. `notes --agent` and `notes --next/--prompt`
  both use it, so a rule added there reaches both modes (issue 30).
- The proxy wait asks for one module at a time, in `proxyOrder`, and `gh release create` runs
  after it on both release paths. Parallel first fetches of one repo got one refused and cached
  for hours (issue 47). Keep a new release step that hits the proxy behind the wait.
- `Update` runs the check step (`checkSteps`) after the Go edits and the npm adds, so `check:`
  sees both (issue 25). A new edit step goes before it. `vetBaseline` records vet findings
  before the first edit, so a new edit step that touches a Go folder must add it there too
  (issue 75).
- Release steps 8 to 10 live in `publishSteps`, which `release --resume` and `apply`'s resume
  of a failed unit share. A new step after the push goes there and must do nothing when its
  work is already done (issue 76).
- `checkNpmLogin` runs before any write in a release, and in `apply` before the first unit. The
  release tests run a fake `npm` from `npmFixture` in `resume_test.go` (issue 77).
- `plan --vuln` runs govulncheck through `go run` at `GovulncheckVersion`. An installed binary
  built with an older Go fails to load a newer standard library. A folder that fails to scan goes
  into the plan's `not_scanned` list, and the scan goes on (issue 53).
- pnpm security fixes are overrides dagbump writes (`writePnpmOverrides`), not `pnpm audit
  --fix`, which overrides every advisory, across majors. `Update` commits with `git add -u` plus
  the files that were untracked only after the check, such as a build's new bundle chunks
  (issue 55, chakra issue 511).
- A project whose `.dagbump.yaml` fails to load has no units. `Get` and `SeedsFor` return its
  `LoadErr`, so `release` and `plan` name the config error (issue 39).
- `extends` presets merge as YAML nodes in `loadConfigNode`, before `RepoConfig` is decoded, so
  a new config field gets the merge rules for free. `apply` compares preset hashes with the plan's
  (issue 38).
- Commits since a tag come from `logSince`, which appends `ignore_paths` as git exclude
  pathspecs. New code that counts unreleased commits should call it (issue 69).
- `plan` builds its graph with `BuildGraphFetched`, which fetches every clone's tags first.
  `apply` refuses a release unit whose version moved since the plan (issue 85).
- `NpmPackage.Deps` holds one entry per package name. A peer range on a package that another
  section also lists goes in `NpmDep.Peer`, and the edge and `Update` handle both (issue 87).
- Tag fetches go through `fetchTags`. It takes a moved non-version tag from origin, such as
  megh's rolling `latest`, and refuses a version tag that differs from origin's.
- `release --no-github-release` stops `publishSteps` before the forge release, and `publish`
  (`staged.go`) runs the steps again as a resume. Generated tag notes (`changeNotes`) read the
  first-parent line, so a merged branch's own commits stay out (issue 91).
- gh and glab calls go through `Forge` (`forge.go`, `forge_gitlab.go`). Run a new forge CLI call
  with `forgeStep` or `forgeRun`, so a host's `token_cmd` and `GLAB_NO_PROMPT` reach it (issues
  42, 43).
- Dev mode (`dev.go`) writes only untracked files and `<git-dir>/dagbump-dev.json`, so a new dev
  step must change no tracked file except through `DevPin`'s commit. A pseudo-version or `-dev`
  require sets `Edge.PinsUnreleased`, which `Plan` seeds and `Release` refuses (issue 128).
- `DevCheck` is `devPin` in dry-run, so a new dev push step shows up in the pre-push guard's
  message. A dev release (`ReleaseOptions.Dev`) runs on a detached HEAD and pushes only tags.
  `tagPins` resolves a dev tag to the commit it was cut from (issue 131).
- `npmLinks` also links entries inside the clones (`cloneLinks`), and checks peers through the
  planned links (`DevPlan.resolve`), so a new link kind must go in before the peer check (issue
  133).
- An entry another repo's dev on linked is `Shared` in this repo's state. `DevOffSharing` hands
  an owned entry to a repo still listing it (`devshare.go`, issue 135).

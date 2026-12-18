# devci

The daemon's package is here; the CLI is `cmd/devci`. User docs, and the contract with
panyam/ci-actions's hook, are in `cmd/devci/README.md`. Update that README with any flag,
endpoint or behaviour change. Issue numbers before the move (#39 to #56) are ci-actions issues.

- Standard library only, apart from `modernc.org/sqlite` for `runs.db` (#96). Add no other
  dependency unless a ticket decides it.
- GitHub sits behind the `GitHub` interface in `queue.go` (fake: `fakeGH` in `queue_test.go`).
  The App's REST calls go to `App.API`, which tests point at `httptest`.
- `overflow.go` sends a queued push run to GitHub Actions (`OnGitHub` state) and follows its
  workflow runs. `followSent` also follows runs sent before a restart, so `Start` leaves them
  alone (issue 138).
- Job kinds: push (the hook's runner, allowlisted), main (the watcher's, runs the commit's
  `scripts/local-ci`), batch (a merge-queue batch, run like main, `mergequeue.go`) and heavy
  (`make ci-heavy`, own lane, posts `ci/local-heavy`).
- Runs, the watcher, tag-next and releases use devci's own clone of each repo (`clones.go`,
  #114), never the pushing folder after `cloneWith`. A run fetches its commit from the pushing
  folder, but a tag made in `f.clone` reaches devci's clone only by a push and `q.refresh`.
- A test that calls `f.queue` defers its context's cancel, or registers it with `t.Cleanup`
  after `f.queue`. The fixture's cleanup runs the queue's `Wait`, which hangs until the cancel
  runs. A `cancel()` called by hand is skipped when the test fails first (#118).
- Tests build throwaway repos with a fake `local-ci.sh`. `TestHookToRun` pushes through the real
  hook in `testdata/hook`, copied from ci-actions. `make refresh-devci-hook` copies it again.
- `launchd.go` installs the login item. `Agent.Launchctl` is injectable, and `launchd_test.go`
  fakes launchd dropping an agent a moment after `bootout` returns.
- `devci/tree` is the only package that imports dagbump, and only `cmd/devci` imports it. It
  reads devci through the `Runs` interface (fake: `fakeRuns`). Its script, `tree.js`, runs
  before dagbump's page script, so it may register hooks but not call that script's helpers at
  load time. `TestTreeJSParses` runs `node --check` on it.
- The run page's script is `run.js`, inlined after `logview.js` and `timeline.js`. The page passes the run's ID and
  done state as `data-` attributes on `<body>`, so neither file holds template actions.
  `TestRunJSParses` runs `node --check`, and `TestLogViewJS` and `TestTimelineJS` run the two node test files.
- A template helper that gets the wrong type stops the page part way. The handlers log the error,
  so check `daemon.log` when a page ends early.
- The live daemon's state is `~/.cache/local-ci/serve`. Don't point a scratch daemon at it: copy
  `state.json`, `logs/` and `artifacts/` into a temp `-root`, rewrite each job's absolute `log`
  and `artifacts` paths to the copy, and give it a `GitHub` that doesn't write. Otherwise its
  `Keep` pruning deletes the live daemon's files.

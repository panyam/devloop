# forgemirror

The library is here; the CLI is `cmd/forgemirror`. User docs (config, sync steps, divergence
kinds, cache layout) are in `cmd/forgemirror/README.md`. Update that README with any flag,
config or behaviour change.

## Tests

- `newFixture` in `helpers_test.go` wires a Runner to a fake GitHub (`fakeSource`, bare repos
  under `<root>/github`) and two fake forges. `lab` takes every repo, and `berg` takes public
  ones only. The fake forges keep mirrors as bare repos, so pushes, ls-remote and the guard run
  real git.
- `upstream.commit` commits in the work clone without pushing. Call `upstream.push` to publish.
- A fake forge's bare repo has no `main` HEAD. Clone it with `-b main`.
- With `MaxNew` below the number of repos, which repo gets a slot depends on the workers. Set
  `Config.Jobs = 1` when a test needs listing order.
- `forge_test.go` checks the HTTP clients against `httptest` servers. `fakeAPI` matches on
  `METHOD RequestURI`, so escaped paths such as `panyam%2Fapp` appear as sent.

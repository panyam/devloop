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
- A fake forge acts like GitLab on default branches. Its HEAD points at no branch until the first
  push, a post-receive hook then points it at the first branch pushed, and a pre-receive hook
  refuses to delete the HEAD branch. Clone a mirror with `-b main`.
- `fakeForge.offline` makes Get fail with a `*net.DNSError`, as a lookup with no network does.
  `Runner.Resolve` stands in for DNS in `Due`.
- With `MaxNew` below the number of repos, which repo gets a slot depends on the workers. Set
  `Config.Jobs = 1` when a test needs listing order.
- `forge_test.go` checks the HTTP clients against `httptest` servers. `fakeAPI` matches on
  `METHOD RequestURI`, so escaped paths such as `panyam%2Fapp` appear as sent.

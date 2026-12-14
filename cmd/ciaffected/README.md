# ciaffected

`ciaffected` picks the CI groups and Go packages a change needs (panyam/agni#2544). A PR run uses it
to skip what the change can't break. A merge-queue batch and the default branch still run everything,
so a selection that misses something fails a batch and never reaches main.

## Usage

    go run github.com/panyam/devloop/cmd/ciaffected@<version> [flags]

    --config ci/affected.yaml   the repo's map (default)
    --base <ref>                diff base; the changed files are `git diff --name-only <base>...HEAD`
    --files -                   read the changed files from stdin instead, one per line
    --github-output <file>      also append `all=true|false`, `<group>=true|false`, `go_pkgs=<list>`
                                and `go_pkgs_<module>=<list>` lines, as GitHub Actions reads them
                                ($GITHUB_OUTPUT)
    --all                       select everything, as a batch or main run does
    replay --fixture <file>     check a fixture of past failures (below); exit 1 on a miss

It prints one line per group, then the Go packages, each with why:

    scan        true   always
    go          true   core/param/spec.go is in package ./core/param
    web-docs    false
    stores      true   ./cmd/agni imports ./core/param, and stores lists ./cmd/agni
    go_pkgs     ./core/param ./cmd/agni ./service

When it can't decide, because git or `go list` fails, it selects everything and prints the reason.
Fewer tests is never the fallback. A config that doesn't parse exits 2, since without it there are no
group names to select, and the repo's CI job fails where the PR shows it.

`go_pkgs` lists the root module's affected packages as `go test` takes them from the repo root. Each
other module in `go_modules` gets `go_pkgs_<folder>`, with its packages relative to its own folder,
as `go test` takes them from there. With everything selected, each is `./...`.

## ci/affected.yaml

```yaml
# Go modules whose packages it maps, relative to the repo root.
go_modules: [".", "datasheet"]

# A changed file matching any of these selects every group.
everything:
  - go.mod
  - go.sum
  - Makefile
  - scripts/**
  - .github/**

# Changed files no group needs. A change made only of these selects nothing but `always` groups.
ignore:
  - README.md
  - RELEASES/**

groups:
  scan:
    always: true            # selected on every run
  go:
    go: ["./..."]           # selected when an affected package matches; its tests run on the affected
                            # packages that match, which go_pkgs lists
  web-docs:
    paths: ["web/**", "web-shared/**", "docsite/**"]
    go: ["./internal/wasmengine/...", "./cmd/agni-wasm"]
  stores:
    go: ["./cmd/agni", "./internal/records/..."]
```

- `paths` are globs on repo-relative paths. `**` matches across folders.
- `go` lists package patterns, relative to the repo root (`./x/...` takes x and everything under it).
- A changed file in a Go package's own folder, or anywhere under its `testdata/`, affects that
  package. A file in another subfolder belongs to no package, even under a package's folder, so a
  group's `paths` claims it or it selects everything. Each package that imports an affected
  package, in its own files or its tests, is affected too.
- A changed file that `everything`, `ignore`, no group's `paths` and no Go package claim selects
  everything. So a new top-level folder runs the whole gate until the map names it.

## Replay fixture

A JSON list of past PR runs that failed, so a narrowing of the map is checked against real failures:

```json
[
  {"pr": 2527, "run": 49326339628, "files": ["cmd/agni/ingest.go", "..."], "failed": ["stores", "browser-test"]}
]
```

`replay` runs the selection on each entry's `files` and fails when a group in `failed` isn't
selected. Leave out a run whose failure the PR didn't cause: one that failed the same way on the
default branch at its base, or that passed when rerun on the same commit.

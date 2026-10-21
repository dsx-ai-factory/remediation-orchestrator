# Ruleguard — Pattern-Based Linting for nogo

A custom [go/analysis](https://pkg.go.dev/golang.org/x/tools/go/analysis)
analyzer that runs [ruleguard](https://github.com/quasilyte/go-ruleguard) rules
at build time through Bazel's nogo framework.

Ruleguard lets you write lint rules in a small Go DSL instead of writing
full `go/analysis` analyzers by hand (~3-5 lines vs ~80-100 lines of AST
traversal). DSL reference: https://go-ruleguard.github.io/by-example/

## How to add a new rule

1. Edit `gorules/rules.go` — add a new exported function that accepts
   `dsl.Matcher`. See the existing `directAuthTokenAccess` rule for an example.
2. Build any Go target to verify:
   ```
   bazel build //...
   ```
3. nogo runs the analyzer on every Go package at compile time, so the rule is
   enforced automatically with no CI config changes.

## Why third_party/dsl exists

Rule files in `gorules/` are **not compiled** — they are embedded as raw source
(`//go:embed`) and type-checked by the ruleguard engine at runtime. The engine
needs to resolve `import "github.com/quasilyte/go-ruleguard/dsl"`, but inside
Bazel's sandbox there is no GOPATH or module cache to find it.

`third_party/dsl/` contains a copy of the DSL package source, also embedded into
the binary. `analyzer.go` constructs a custom `build.Context` that intercepts
filesystem lookups for the DSL import path and serves them from the embedded
files, with everything else falling through to the real filesystem for standard
library resolution.

Both `gorules/` and `third_party/` are excluded from Gazelle (`# gazelle:exclude`)
because their `.go` files belong to different packages and would break the
`ruleguard` library's `srcs` if included. They are pulled in via `embedsrcs` instead.

### Updating the vendored DSL

If you bump the `go-ruleguard/dsl` version in `go.mod`:

```bash
DSL_VERSION=v0.3.22  # replace with the new version
go mod download github.com/quasilyte/go-ruleguard/dsl@$DSL_VERSION
DSL_SRC="$(go env GOMODCACHE)/github.com/quasilyte/go-ruleguard/dsl@$DSL_VERSION"

rm -rf tools/go/ruleguard/third_party/dsl/*
cp "$DSL_SRC"/*.go tools/go/ruleguard/third_party/dsl/
mkdir -p tools/go/ruleguard/third_party/dsl/types
cp "$DSL_SRC"/types/*.go tools/go/ruleguard/third_party/dsl/types/
cp "$DSL_SRC"/LICENSE tools/go/ruleguard/third_party/dsl/
chmod -R u+w tools/go/ruleguard/third_party/dsl/
```

Then update each entry that `git grep -n third_party/dsl` finds outside this directory: its `sha256` (the source-header check prints the new digest) and its version strings.

### Why gorules/ and third_party/ are excluded from Gazelle

Both directories contain `.go` files that belong to different packages (`gorules`
and `dsl`). If Gazelle saw them, it would try to add them to the `srcs` of the
`ruleguard` library, which would fail because they have different `package`
declarations. The `# gazelle:exclude` directives tell Gazelle to ignore them.
They are included via `embedsrcs` instead, which embeds them as raw files
without compiling them.


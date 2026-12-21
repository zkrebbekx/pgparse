# Contributing to pgparse

Thanks for your interest. pgparse is a pure-Go PostgreSQL parser with no runtime
dependencies; contributions that keep it small, fast, and dependency-free are
very welcome.

## Getting started

```bash
git clone https://github.com/zkrebbekx/pgparse
cd pgparse
go test ./...        # unit, round-trip, and corpus tests
make check           # every CI check: lint, test, tidy, fmt, vet, fix
```

`make check` needs [golangci-lint](https://golangci-lint.run) v2.16.0 and
[ast-grep](https://ast-grep.github.io) 0.51.4.

The root module has no third-party runtime dependencies (`goconvey` is a
test-only dependency). The `comparison/` and `playground/` directories are
separate modules and are not part of the library's dependency graph.

## Conventions

- **Tests are BDD** with [goconvey](https://github.com/smartystreets/goconvey):
  write `Given / When / Then` `Convey` blocks, not bare table tests.
- **Format with `gofmt`**; CI rejects unformatted code.
- **Every change to the grammar gets a test** — a parse assertion and, where it
  produces structured output, a round-trip case in `roundtrip_test.go`.
- **The parser must never panic.** `Parse` recovers internally, and `FuzzParse`
  drives the unguarded path; run `go test -fuzz=FuzzParse -fuzztime=30s` after
  parser changes.
- **Keep it concurrency-safe.** No package-level mutable state on the parse path
  (the keyword tables are `switch` functions). `concurrent_test.go` runs under
  `-race`.

## Lint and checks

CI fails on any finding. Fix the code. Add a `//nolint` or a configuration
exception only with a written reason next to it.

| Check | What it enforces |
| --- | --- |
| `golangci-lint` (`.golangci.yml`, pinned v2.16.0) | Correctness, security, style, modern Go, and complexity limits: gocognit 20, nestif 4, funlen 80 lines or 50 statements. No package-level variables except sentinel errors. |
| `ast-grep` (`.ast-grep/rules`) | Tests use Given/When/Then `Convey` blocks, with no `t.Run` and no `time.Sleep`. Library code has no `panic`, `context.Background`, `log`, `os.Getenv`, or matching on error text. |
| `go mod tidy -diff`, `gofmt -s -l`, `go vet`, `go fix -diff` | Each module is tidy, the code is formatted, and the modernizers have nothing to change. |

The exceptions that stay, each with its reason in the configuration:

- exhaustive skips `reflect.Kind`, `TokenType` and `keyword`. A switch over
  them handles the few values that apply and sends the rest to `default`.
- `lookupKeyword` and `deparser.expr` may exceed funlen. Each is a flat table
  with one case for each keyword or expression type.
- `MaxInputBytes`, `MaxNodes` and the token-buffer pool stay package-level.
  The first two are public settings; a pool must be shared to reuse buffers.
- The `comparison/` tests print report tables for `make compare`. They may use
  `fmt.Printf` and need no `Convey` blocks.
- `cmd/`, `example/` and `examples/` are programs: they may print and exit.

## Benchmarks and comparisons

```bash
make bench         # parser microbenchmarks
make compare       # vs pg_query_go (cgo) and GoSQLX — needs a C toolchain
make memcompare    # CPU/RAM vs cgo and the wasm go-pgquery build
```

## Scope

pgparse targets the SQL that real applications write, not the entire PostgreSQL
grammar. New DML/query/DDL coverage is welcome; full PL/pgSQL, `MERGE`, and exact
`pg_query` node-tree parity are out of scope (use `pg_query_go` for those).

## Reporting issues

Security issues: see [SECURITY.md](SECURITY.md) (report privately). For bugs,
include the SQL, what you expected, and what pgparse produced.

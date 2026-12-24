# comparison

Benchmarks and a completeness matrix comparing [`pgparse`](..) against
[`pg_query_go`](https://github.com/pganalyze/pg_query_go) (the cgo binding around
the real PostgreSQL parser) and [GoSQLX](https://github.com/ajitpratap0/GoSQLX)
(another pure-Go parser), over the **TPC-H** query corpus in
[`../testdata/tpch`](../testdata/tpch) plus a curated feature set.

Versions under test (pinned in `go.mod`): `pg_query_go` **v18.1.0**, GoSQLX
**v1.19.0**, and (for `make memcompare`) the wasm
[`go-pgquery`](https://github.com/wasilibs/go-pgquery) of **2026-12-22** on
wazero v1.12.0. GoSQLX v1.19 needs Go 1.27, so this module does too. The root
module needs only Go 1.26.

- `BenchmarkCorpus_*` / `TestReport` — latency, bytes, allocs: pgparse vs pg_query_go.
- `TestCompleteness` — a 23-feature acceptance matrix across all three engines.
- `TestRegressCompleteness` — breadth over a subset of the **PostgreSQL
  regression suite** ([`testdata/regress`](testdata/regress)): the share of the
  `pg_query_go`-valid statements that pgparse and GoSQLX also accept. Of 8,420
  valid statements, pgparse accepts 100%, all with
  a full tree, and GoSQLX 94.2%.
- `TestTreeEquality` — fidelity over the same files. PostgreSQL must build the
  same parse tree from `Deparse(Parse(sql))` as from `sql`. CI runs this test.
- `TestUtilityGrammar` — the same check for
  [`../testdata/utility.sql`](../testdata/utility.sql), which has one statement for
  each form of DDL and utility statement. No statement may become a `RawStmt`.
- `make fullcorpus` (from the root) runs both tests over all `.sql` files in the
  PostgreSQL 18 source: 69,231 valid statements. `PG_CORPUS` selects another
  directory.
- `cmd/memprobe` + `cmd/memprobe-cgo` — CPU/RAM probes used by `make memcompare`,
  comparing pgparse, GoSQLX, the cgo `pg_query_go`, and the wasm
  [`go-pgquery`](https://github.com/wasilibs/go-pgquery) on latency and peak RSS,
  single-threaded and concurrent. (cgo and wasm bundle conflicting libpg_query
  symbols, so each is a separate binary.)

This is a **separate Go module** on purpose: `pg_query_go` requires cgo and a C
toolchain, and the root `pgparse` module must stay cgo-free. Nothing here is
imported by the library itself.

## Run

```bash
# from this directory
go test -bench=Corpus -benchmem
go test -run=TestReport -v
```

Do not set `CGO_CFLAGS`. It replaces Go's default `-O2 -g`, so the C code of
`pg_query_go` is compiled without optimization and runs 4 to 5 times slower. If
your SDK needs an extra flag, keep the defaults:
`CGO_CFLAGS="-O2 -g <flag>"`.

## What is measured

`loadCorpus` keeps only the queries that **both** engines accept, so each parser
sees identical input. `BenchmarkCorpus_pgparse` and `BenchmarkCorpus_pg_query_go`
then parse that same set; `TestReport` prints a per-query latency, bytes, and
allocation summary plus the speedup.

## Fairness note

`pg_query_go` produces the full PostgreSQL node tree for every statement kind;
its cost includes the cgo crossing and protobuf (de)serialization of that tree.
pgparse parses the same statements into a lean Go AST. The benchmark reflects the
real cost of obtaining a usable parse tree in Go from each — not a claim
that the two produce equivalent output.

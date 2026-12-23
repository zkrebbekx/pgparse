<p align="center">
  <img src="playground/logo.png" alt="pgparse" width="200" />
</p>

# pgparse

[![ci](https://github.com/zkrebbekx/pgparse/actions/workflows/ci.yml/badge.svg)](https://github.com/zkrebbekx/pgparse/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/zkrebbekx/pgparse/graph/badge.svg)](https://codecov.io/gh/zkrebbekx/pgparse)
[![Go Reference](https://pkg.go.dev/badge/github.com/zkrebbekx/pgparse.svg)](https://pkg.go.dev/github.com/zkrebbekx/pgparse)

A **pure-Go PostgreSQL SQL parser**. No cgo. No WebAssembly runtime. No native
library to link. It compiles into any Go program as ordinary source and imposes
**zero per-process memory overhead at startup**.

### ▶ [Try it live in your browser → zkrebbekx.github.io/pgparse](https://zkrebbekx.github.io/pgparse/)

Type any PostgreSQL and watch it parse instantly — AST tree, read/write
classification, and real µs/parse timing, running 100% client-side (no server,
your SQL never leaves the tab).

> The **library** (`github.com/zkrebbekx/pgparse`) is **pure Go with no
> WebAssembly** — nothing you import pulls in a wasm runtime. WebAssembly is used
> *only* by the separate [`playground/`](playground) module, which compiles the
> pure-Go library to a `GOOS=js` build so it can run in the browser. Importing
> pgparse into your Go program involves no wasm and no cgo.

It exists to fill the gap between the two common options:

| Approach | Cost |
|---|---|
| [`pg_query_go`](https://github.com/pganalyze/pg_query_go) | Wraps the real Postgres parser via **cgo** — needs a C toolchain, cross-compilation pain, and a non-trivial binary. |
| WebAssembly builds of `libpg_query` | Pure Go to *call*, but the wasm runtime allocates a large linear memory region **on startup** for every instance. |
| **pgparse** | Hand-written scanner + recursive-descent parser. Pure Go, zero deps, no startup allocation, low per-parse allocation. |

`pgparse` targets a **pragmatic, high-coverage subset** of PostgreSQL DML rather
than the entire grammar — see [Coverage](#coverage). If you need every Postgres
node exactly, use `pg_query_go`. If you need to parse the SQL that real apps
actually write, fast, with no cgo, this is for you.

Requires **Go 1.26+**. Zero runtime dependencies (`goconvey` is a test-only dep).

## Install

```bash
go get github.com/zkrebbekx/pgparse
```

## Usage

```go
package main

import (
	"fmt"
	"log"

	"github.com/zkrebbekx/pgparse"
)

func main() {
	res, err := pgparse.Parse(`
		SELECT u.id, u.name, count(o.id) AS orders
		FROM users u
		LEFT JOIN orders o ON o.user_id = u.id
		WHERE u.active = true
		GROUP BY u.id, u.name
		HAVING count(o.id) > 0
		ORDER BY orders DESC
		LIMIT 10
	`)
	if err != nil {
		log.Fatal(err)
	}

	sel := res.Stmts[0].(*pgparse.SelectStmt)
	fmt.Println("columns:", len(sel.Columns))
	fmt.Println("from:", sel.From[0].(*pgparse.JoinExpr).Kind)
}
```

Single-statement helper:

```go
stmt, err := pgparse.ParseOne("DELETE FROM logs WHERE created_at < $1")
del := stmt.(*pgparse.DeleteStmt)
```

Token stream only (e.g. for highlighting):

```go
toks, _ := pgparse.Tokenize("SELECT 1 + 2")
```

## Coverage

**Statements**

- `SELECT` — projection with aliases, `DISTINCT` / `DISTINCT ON`, `FROM` with
  comma and explicit joins (`INNER`, `LEFT`, `RIGHT`, `FULL`, `CROSS`, `OUTER`,
  `ON` / `USING`, `LATERAL` subqueries), `ONLY`, `TABLESAMPLE`,
  `ROWS FROM (…)`, `WHERE`, `GROUP BY`, `HAVING`,
  `ORDER BY` (`ASC`/`DESC`, `NULLS FIRST`/`LAST`), `LIMIT`, `OFFSET`
- `WITH` CTEs (incl. `RECURSIVE`) and subqueries in `FROM` / expressions
- Set operations: `UNION` / `INTERSECT` / `EXCEPT` (`ALL`), with correct
  precedence (`INTERSECT` binds tighter) and a tail that binds to the whole
  expression
- Window functions: `OVER (PARTITION BY ... ORDER BY ...)`, frame clauses
  (`ROWS`/`RANGE`/`GROUPS ... BETWEEN ... AND ...`, `EXCLUDE`), named windows
  (`OVER w`), `FILTER (WHERE ...)`, `WITHIN GROUP (ORDER BY ...)`, and aggregate
  `ORDER BY` (`array_agg(x ORDER BY y)`)
- `INSERT` — column lists, multi-row `VALUES`, `INSERT ... SELECT`,
  `ON CONFLICT (...) DO NOTHING | DO UPDATE SET ...`, `RETURNING`
- `UPDATE` — single and multi-column `SET (a, b) = (v1, v2)` / `= (SELECT ...)`,
  `FROM`, `WHERE`, `RETURNING`
- `DELETE` — `USING`, `WHERE`, `RETURNING`
- **DDL** — `CREATE TABLE` (column + table constraints: `PRIMARY KEY`,
  `NOT NULL`, `UNIQUE`, `DEFAULT`, `CHECK`, `REFERENCES`/`FOREIGN KEY`,
  `IF NOT EXISTS`, `TEMP`), `CREATE [OR REPLACE] VIEW`, `CREATE [UNIQUE] INDEX`
  (`USING`, partial `WHERE`, `DESC`), `DROP TABLE/VIEW/INDEX` (`IF EXISTS`,
  `CASCADE`), `ALTER TABLE` (`ADD`/`DROP COLUMN`, `ADD`/`DROP CONSTRAINT`,
  `ALTER COLUMN … TYPE`/`SET`/`DROP DEFAULT`/`NOT NULL`, `RENAME`)
- Query features — `VALUES` lists (standalone, in `FROM`, as set-op operands),
  set-returning functions in `FROM` (`WITH ORDINALITY`), `LATERAL` and `NATURAL`
  joins, `GROUP BY` `ROLLUP`/`CUBE`/`GROUPING SETS`, `ORDER BY … USING`,
  `FETCH FIRST … ROWS ONLY`/`WITH TIES`, `FOR UPDATE`/`SHARE` locking
- Expression extras — quantified `op ANY`/`ALL (array | subquery)`, `ARRAY[…]`
  and `ARRAY(subquery)`, `IS [NOT] DISTINCT FROM`, row/tuple constructors, the
  full open operator class (geometric, range, text-search operators)
- **Utility & admin statements** (`SET`, `SHOW`, `COPY`, `GRANT`/`REVOKE`,
  `ANALYZE`, `VACUUM`, `EXPLAIN`, transaction control, `TRUNCATE`, `COMMENT`,
  `CREATE TYPE`/`SEQUENCE`/`FUNCTION`/…, and DDL options pgparse does not model)
  are recognised and validated as `RawStmt` — leading keyword plus verbatim text

**Expressions**

- Logical (`AND` / `OR` / `NOT`), comparison, arithmetic, `||` concatenation
  — all with correct precedence and associativity
- JSON/array operators (`->` `->>` `#>` `#>>` `@>` `<@` `?` `?|` `?&`), bitwise
  (`&` `|` `#` `<<` `>>` `~`), and regex match (`~` `~*` `!~` `!~*`); array
  subscript and slice (`a[1]`, `a[1:3]`, `a[:2]`)
- `CASE` (simple + searched), `CAST(x AS t)` and `x::t`, typed literals
  (`date '...'`), `INTERVAL '90' day`
- `IN (list | subquery)`, `BETWEEN [SYMMETRIC]`, `LIKE` / `ILIKE` / `SIMILAR TO`
  with `ESCAPE`, `IS [NOT] NULL/TRUE/FALSE/UNKNOWN`, `AT TIME ZONE`, `OVERLAPS`
- `EXISTS (...)`, scalar subqueries, function calls (`DISTINCT`, `count(*)`),
  SQL special functions (`extract`, `substring`, `position`, `trim`, `overlay`)
- Literals (string with `''` escapes, `E''`, `B''`, `X''`, `U&''`, dollar-quoted,
  int/float, `0x1F`, `1_000`, bool, NULL),
  positional parameters `$n`, qualified names `schema.table.column`, `table.*`

- Every PostgreSQL type name: `timestamp(3) with time zone`, `double precision`,
  `interval day to second`, arrays, and qualified names
- SQL/JSON (`JSON_OBJECT`, `JSON_VALUE`, `JSON_TABLE`, `IS JSON`, …) and SQL/XML
  (`XMLELEMENT`, `XMLTABLE`, …). The special keywords are text in
  `FuncCall.Keywords`, and the arguments are normal expressions

**Not modelled (use `pg_query_go`):**

- `MERGE`, `GRANT`, `COPY`, PL/pgSQL bodies, many `ALTER` forms, and other
  utility statements. They parse as a `RawStmt`: the leading keyword and the
  text.
- A function name with a catalog, such as `db.schema.f()`.
- The exact `pg_query` node tree.

pgparse is more lenient than PostgreSQL. It accepts some statements that
PostgreSQL rejects, so do not use it to check that SQL is valid.

The AST is idiomatic typed Go (see [`ast.go`](ast.go)) — ergonomic to walk and
pattern-match, not a protobuf mirror. `Walk` traverses it in pre-order:

```go
stmt, _ := pgparse.ParseOne("SELECT * FROM a JOIN b ON a.id = b.a")
var tables []string
pgparse.Walk(stmt, func(n pgparse.Node) bool {
        if t, ok := n.(*pgparse.TableName); ok {
                tables = append(tables, t.Name)
        }
        return true // return false to skip a node's children
})
// tables == ["a", "b"]
```

## Read vs. write classification

`Mutates` answers a common question in one call: does this SQL change data or
schema? Useful as a routing or observability **hint**.

```go
res, _ := pgparse.Parse("UPDATE accounts SET balance = balance - 10 WHERE id = $1")
res.Mutates()   // true

r2, _ := pgparse.Parse("SELECT * FROM accounts WHERE id = $1")
r2.Mutates()    // false  (r2.ReadOnly() == true)
```

> **Not a security boundary.** Classification is purely syntactic, so it cannot
> see side effects inside functions — `SELECT nextval('s')` and
> `SELECT writes_rows()` are reported read-only because they *look* like reads.
> pgparse also parses a subset of PostgreSQL and is not the authoritative parser.
> Use `Mutates` as a hint; gate real writes with server-side controls (read-only
> roles, `default_transaction_read_only`, a read-replica connection).

`Classify(stmt)` gives the finer category — `ClassReadOnly`, `ClassWrite`
(INSERT/UPDATE/DELETE, TRUNCATE, MERGE, data-modifying CTEs, `SELECT … INTO`),
`ClassDDL` (CREATE/ALTER/DROP, GRANT, …), `ClassTransaction`
(BEGIN/COMMIT/ROLLBACK/SAVEPOINT — non-mutating), or `ClassUtility` (recognised
admin statements whose effect is not modelled, treated as possibly-writing).
Data-modifying CTEs (`WITH x AS (UPDATE …) SELECT …`) are detected as writes,
and `EXPLAIN` is treated as possibly-mutating because `EXPLAIN ANALYZE` executes
its argument. `SELECT … FOR UPDATE` is classified read-only — it locks rows but
does not change data (note it still requires a primary, not a read replica).

## Deparse (AST → SQL)

`Deparse` renders any AST node back to SQL. It is deterministic and idempotent
(`deparse∘parse∘deparse == deparse∘parse`), which makes it both a formatting
utility and a round-trip test oracle — every query in the test corpus is
verified to survive parse → print → re-parse unchanged.

```go
stmt, _ := pgparse.ParseOne("select a,b from t where a>1")
fmt.Println(pgparse.Deparse(stmt))
// SELECT a, b FROM t WHERE a > 1
```

## Robustness

`Parse` never panics: any internal panic is recovered and returned as an error,
and a Go [fuzz target](fuzz_test.go) (`FuzzParse`) drives the unguarded parser
to prove it. Millions of executions over arbitrary and malformed input produce
errors, never crashes or hangs.

```bash
go test -fuzz=FuzzParse -fuzztime=30s
```

The suite is BDD (goconvey), race-tested for concurrency, round-trips every
parse through the deparser, and drives the full PostgreSQL regression corpus
through parse → classify → deparse → re-parse — **~93% statement coverage**
(`go test -cover`).

## Completeness vs other Go parsers

A feature-by-feature acceptance matrix (in [`comparison/`](comparison)) over 23
representative constructs, parsed by each engine. `pg_query_go` (the real
PostgreSQL parser) is the fidelity baseline; pgparse and
[GoSQLX](https://github.com/ajitpratap0/GoSQLX) are the pure-Go contenders.

> **Versions benchmarked** (the latest releases on 2026-12-24):
> `pg_query_go` **v18.1.0** · GoSQLX **v1.19.0** ·
> [`go-pgquery`](https://github.com/wasilibs/go-pgquery) (wasm)
> **2026-12-22**, on wazero v1.12.0 · pgparse — this repo. Reproduce with
> `make compare` / `make memcompare`.

| | pgparse | pg_query_go v18 | GoSQLX v1.19 |
|---|:--:|:--:|:--:|
| **features accepted** | **23 / 23** | 23 / 23 | 23 / 23 |

All three engines accept all 23 constructs. The matrix covers joins, CTEs, set
operations, windows, JSON and array operators, upserts, multi-column `UPDATE`,
`extract`/`substring` keyword syntax, typed literals, `LATERAL` and
`CREATE TABLE`.

### Breadth: the PostgreSQL regression suite

A 23-feature matrix only proves the happy path. For a breadth measure, pgparse
runs against every `.sql` file in the PostgreSQL 18 source: the
[regression tests](https://github.com/postgres/postgres/tree/REL_18_STABLE/src/test/regress/sql),
the extensions in `contrib/`, and the other test modules. Each file is split into
statements. A statement counts only when `pg_query_go` (the real parser) accepts
it, which removes psql meta-commands and the statements that must fail.

| | statements | accepted |
|---|--:|--:|
| **pgparse** | 69,231 | **69,229 (99.997%)** |
| GoSQLX v1.19 | 69,231 | 64,068 (92.5%) |

The two others repeat a name in `RETURNING WITH (OLD AS o, …, OLD AS o)`.
PostgreSQL rejects them too, but after its parser.

**"Accepted" does not always mean a full tree.** pgparse builds a typed AST for
40,423 of these statements (58%): the queries, the DML and the core DDL. It
recognises the other 28,806 (`SET`, `COPY`, `GRANT`, `MERGE`,
`CREATE FUNCTION`, partitioning, …) as a [`RawStmt`](ddl_ast.go): the leading
keyword and the verbatim text. For a node tree of every statement, use
`pg_query_go`.

**The full trees lose nothing.** For each of the 40,423 statements, PostgreSQL
builds the same parse tree from the output of `Deparse` as from the original
text. Three rewrites change the tree but not the meaning: `COLLATION FOR (x)`
becomes a function call, a unary `+` disappears, and table constraints go after
the columns.

Reproduce with `make fullcorpus`. It downloads the PostgreSQL source. A
[24-file subset](comparison/testdata/regress) is in this repository: pgparse
accepts all of its 8,420 statements, and GoSQLX accepts 94.2%.

> Versions of this page before v1.6.0 gave 99.4% for pgparse. That figure was for
> the subset only, without one file that the test could not split. On the full
> set, v1.5.0 accepts 97.8%. The v1.6.0 page gave 61,270 statements. That count
> left out 363 files, most of them extension install scripts.

### vs `pg_query_go`, in one place

`pg_query_go` *is* the PostgreSQL parser (via cgo), so on coverage it is the
100% baseline. The trade is everything else. Measured over the 5,933 regression
statements that both engines accept and pgparse parses into a full AST:

| | pgparse | pg_query_go v18.1.0 |
|---|--:|--:|
| statements accepted (valid PG) | 99.997% | 100% |
| statements with a full tree | 58% | 100% |
| latency / statement | **~1.04 µs** | ~9.0 µs |
| speedup | **~8.6×** | 1× |
| Go memory / statement | **~1.0 KB** | ~2.9 KB |
| Go allocations / statement | **~9** | ~58 |
| cgo / C toolchain | none | required |

`RawStmt` statements are excluded, so both sides do real parsing work. Memory
and allocations count the Go heap only, not the C heap of `pg_query_go`. In
short: `pg_query_go` for exhaustive fidelity; pgparse when you want most of the
SQL real apps write, ~8.6× faster, with no cgo. On the TPC-H queries, pgparse is
~12× faster.

> **Correction.** Versions of this page before v1.5.0 said that pgparse was ~18×
> faster here and ~38× faster on TPC-H. Those figures were wrong. The benchmark
> set `CGO_CFLAGS`, which replaces Go's default `-O2 -g`, so the C code of
> `pg_query_go` was compiled without optimization. The figures on this page use
> the default flags.

Reproduce all of the above with `make compare`.

### Memory, CPU & concurrency vs cgo / wasm

The original motivation for pgparse was a WebAssembly build of `pg_query`
([`wasilibs/go-pgquery`](https://github.com/wasilibs/go-pgquery), which runs
libpg_query as a wasm module via wazero) using too much memory. That is real and
measurable. Each engine here parsed the regression corpus repeatedly; RSS is the
process peak (cgo and wasm memory does not appear in Go's `MemStats`). Apple
M1 Pro, one process per engine, the median of five runs of `make memcompare`:

**Single-threaded**

| engine | ns / statement | startup RSS | peak RSS |
|---|--:|--:|--:|
| **pgparse** | **~860** | **3 MB** | **17 MB** |
| GoSQLX v1.19 | ~2,140 | 5 MB | 19 MB |
| pg_query_go v18 (cgo) | ~8,560 | 10 MB | 22 MB |
| go-pgquery (wasm) | ~74,000 | 289 MB | 302 MB |

**8 concurrent workers**

| engine | ns / statement | peak RSS |
|---|--:|--:|
| **pgparse** | **~386** | **24 MB** |
| GoSQLX v1.19 | ~906 | 27 MB |
| pg_query_go v18 (cgo) | ~2,100 | 27 MB |
| go-pgquery (wasm) | ~22,300 | 309 MB |

This corpus includes the statements that an engine rejects, so its figures
differ from the table above.

**The wasm memory cost, and why pgparse avoids it.** WebAssembly linear memory
can only *grow*: `memory.grow` never shrinks, and freed blocks are not returned
to the OS. The wasm build also pays about **289 MB** at startup. Its memory under
concurrency is much better than it was: the June 2026 build peaks at about
2.2 GB with 8 workers on this machine, and the December 2026 build at about
309 MB.

pgparse is pure Go with no linear memory. Each parse allocates only its AST
(tokens alias the input string — zero copy), and the garbage collector reclaims
it. Peak memory with 8 workers is about 13× below the wasm build and slightly
below the cgo binding.

**Concurrency safety.** pgparse shares no mutable state between calls: the
keyword and character tables are constants, and each `Parse` takes its own
parser from a `sync.Pool`. It is safe to call from any number of goroutines. A
`-race` test ([`concurrent_test.go`](concurrent_test.go)) runs tens of thousands
of overlapping parses to enforce this.

## Performance

A hand-written byte scanner (no regex) produces tokens whose values alias the
source string. One precedence-climbing loop parses all infix operators. The
token buffer and the list stacks are recycled across parses from a `sync.Pool`.
Small AST nodes come from per-parse chunks of at most 32 nodes. The scanner counts
the tokens, and the counts set the size of the chunks, so a typical query makes 9
to 25 allocations.

Because of the chunks, a caller that keeps one small node of a tree keeps up to
31 of its neighbours in memory.

Measured on Go 1.26.4 / arm64 (Apple M1 Pro, `go test -bench=. -benchmem`). Each
TPC-H iteration handles all 22 queries:

```
BenchmarkParse/simple-10       2010572      578 ns/op   69.16 MB/s     776 B/op     9 allocs/op
BenchmarkParse/join-10          648663     1793 ns/op  138.29 MB/s    2304 B/op    12 allocs/op
BenchmarkParse/cte_window-10    590155     1932 ns/op  158.91 MB/s    2457 B/op    18 allocs/op
BenchmarkParse/expr_heavy-10    459724     2577 ns/op  100.87 MB/s    3057 B/op    22 allocs/op
BenchmarkParse/insert-10        581167     1985 ns/op   97.22 MB/s    1793 B/op    25 allocs/op
BenchmarkTokenize-10           1000000     1039 ns/op  238.76 MB/s    2304 B/op     1 allocs/op
BenchmarkTPCHParse-10            14181    84684 ns/op                99944 B/op   478 allocs/op
BenchmarkTPCHDeparse-10          58639    20251 ns/op                10940 B/op    24 allocs/op
BenchmarkTPCHWalk-10            104962    11329 ns/op                    0 B/op     0 allocs/op
```

The depth and node-count guards that make `Parse` safe on untrusted input (see
[Stability](#stability)) add no allocations.

Against v1.6.0 on the same machine, `Parse` takes 16–21% less time on most queries
and 8% less on an `INSERT`. `Deparse` takes 12% less.

Unlike cgo/wasm approaches, there is **no fixed startup memory cost** — a process
that never parses pays nothing, and each parse allocates only its own AST. Low
per-parse allocation also keeps GC pressure — and therefore tail latency — down
under sustained concurrent load.

Reproduce:

```bash
make bench
```

### Head-to-head vs `pg_query_go`

Benchmarked over the **TPC-H** query corpus (all 22 queries parse). Both engines
parse the **identical** queries, and each figure is the median of eight runs;
`pg_query_go` **v18.1.0** is the cgo binding
around the real PostgreSQL parser. Apple M1 Pro (`make compare`):

| Engine | ns / query | B / query | allocs / query |
|---|--:|--:|--:|
| **pgparse** | **~4,390** | **~4,540** | **~22** |
| `pg_query_go` v18 | ~53,300 | ~17,900 | ~393 |
| **pgparse advantage** | **~12× faster** | **~3.9× less** | **~18× fewer** |

`pg_query_go` does strictly *more* — it produces the full-fidelity PostgreSQL
node tree for **every** statement kind. Its per-call cost includes the cgo
boundary and protobuf (de)serialization of that tree, which is the real price a
Go program pays to use it. pgparse trades exhaustive fidelity for a lean Go AST,
no cgo, and the throughput above. Pick accordingly.

The comparison lives in a **separate module** (`comparison/`) so the root module
never pulls in cgo. Reproduce:

```bash
make compare        # do not set CGO_CFLAGS: that drops -O2 from the C build
```

Coverage of the corpus is asserted by `TestTPCHCoverage` (22/22).

## Stability

pgparse follows [Semantic Versioning](https://semver.org/). The public API —
the top-level functions (`Parse`, `ParseOne`, `Tokenize`, `Deparse`, `Classify`,
`Mutates`) and the exported AST types in [`ast.go`](ast.go) / DDL nodes — is the
compatibility surface.

As of `v1.0.0` the public API is covered by SemVer:

- No breaking changes to the public API within a major version. New AST fields
  and new statement/expression kinds may be **added** (so always include a
  default case when type-switching over `Stmt`/`Expr`); fields and types are not
  removed or renamed except in a new major version.
- `Parse` never panics and bounds AST depth, input size (`MaxInputBytes`), and
  node count (`MaxNodes`).

Check the [CHANGELOG](CHANGELOG.md) before upgrading.

Safety on untrusted input and the limits of `Mutates`/`Classify` are described in
[SECURITY.md](SECURITY.md).

## Security

Run on untrusted input safely: `Parse` never panics, the AST depth it builds is
bounded (so nested *and* chained input cannot overflow the stack of `Parse`,
`Deparse`, `Walk`, or a caller's own tree walk), and `MaxInputBytes` / `MaxNodes`
cap input size and node count. See [SECURITY.md](SECURITY.md) for the threat
model and how to report a vulnerability. Note that `Mutates`/`Classify` is a
syntactic hint, **not** a security control.

## License

MIT — see [LICENSE](LICENSE).

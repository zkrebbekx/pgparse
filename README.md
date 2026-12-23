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

`pgparse` builds a typed tree for the whole PostgreSQL 18 grammar: the queries,
the DML, the DDL and the utility statements — see [Coverage](#coverage). If you
need the exact `pg_query` node tree, use `pg_query_go`. If you want to parse
PostgreSQL fast, with no cgo, this is for you.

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
- `MERGE` — all `WHEN` clauses, `RETURNING`, and `MERGE` in a CTE
- **Tables, views and indexes** — `CREATE`/`ALTER`/`DROP TABLE` with every
  constraint, partitions, `INHERITS`, `LIKE`, generated and identity columns,
  storage options; `CREATE TABLE AS`; views, materialized views and foreign
  tables; indexes with operator classes, `INCLUDE` and `WITH`
- **Functions and code** — `CREATE FUNCTION`/`PROCEDURE` (a body in `BEGIN ATOMIC`
  is a list of parsed statements), aggregates, triggers, event triggers, rules
  (with parsed actions), `DO`, `CALL`, languages, casts and transforms
- **Other objects** — types, domains, sequences, schemas, extensions, operators
  and operator classes, collations, text search, statistics, policies, foreign
  data, publications, subscriptions, databases and tablespaces
- **Access** — roles, `GRANT`/`REVOKE`, default privileges, `COMMENT`,
  `SECURITY LABEL`
- **Session and maintenance** — transactions, `SET`/`SHOW`/`RESET`, `PREPARE`,
  `EXECUTE`, cursors, `COPY`, `EXPLAIN`, `VACUUM`, `ANALYZE`, `CLUSTER`,
  `REINDEX`, `TRUNCATE`, `LOCK`, `LISTEN`/`NOTIFY`
- Query features — `VALUES` lists (standalone, in `FROM`, as set-op operands),
  set-returning functions in `FROM` (`WITH ORDINALITY`), `LATERAL` and `NATURAL`
  joins, `GROUP BY` `ROLLUP`/`CUBE`/`GROUPING SETS`, `ORDER BY … USING`,
  `FETCH FIRST … ROWS ONLY`/`WITH TIES`, `FOR UPDATE`/`SHARE` locking
- Expression extras — quantified `op ANY`/`ALL (array | subquery)`, `ARRAY[…]`
  and `ARRAY(subquery)`, `IS [NOT] DISTINCT FROM`, row/tuple constructors, the
  full open operator class (geometric, range, text-search operators)

A statement that starts with a known word but does not match the grammar becomes
a `RawStmt`: the leading keyword and the text. A new PostgreSQL version can add
such a statement, so handle `RawStmt` in a type switch.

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

**Not modelled:**

- The code in a string, such as a PL/pgSQL body. The tree has its text.
- A function name with a catalog in an expression, such as `db.schema.f()`.
- The exact `pg_query` node tree (use `pg_query_go`).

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
> pgparse is not the authoritative parser either.
> Use `Mutates` as a hint; gate real writes with server-side controls (read-only
> roles, `default_transaction_read_only`, a read-replica connection).

`Classify(stmt)` gives the finer category — `ClassReadOnly`, `ClassWrite`
(INSERT/UPDATE/DELETE, TRUNCATE, MERGE, data-modifying CTEs, `SELECT … INTO`),
`ClassDDL` (CREATE/ALTER/DROP, GRANT, …), `ClassTransaction`
(BEGIN/COMMIT/ROLLBACK/SAVEPOINT — non-mutating), or `ClassUtility`
(statements that can write, such as COPY, CALL and DO).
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
through parse → classify → deparse → re-parse — **~96% statement coverage**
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

**Every accepted statement has a full tree.** None of the 69,229 statements is a
[`RawStmt`](ddl_ast.go). In v1.6.1, 28,806 of them (42%) were.

**The trees lose nothing.** For each of the 69,229 statements, PostgreSQL builds
the same parse tree from the output of `Deparse` as from the original text. The
test ignores these differences, which do not change the meaning:

- `COLLATION FOR (x)` becomes a function call, and a unary `+` disappears.
- Table constraints go after the columns.
- The language of `DO` goes before the code.
- An option value `true` can become a word instead of a Boolean value.

Reproduce with `make fullcorpus`. It downloads the PostgreSQL source. A
[24-file subset](comparison/testdata/regress) is in this repository: pgparse
accepts all of its 8,420 statements, and GoSQLX accepts 94.2%.

> Versions of this page before v1.6.0 gave 99.4% for pgparse. That figure was for
> the subset only, without one file that the test could not split. On the full
> set, v1.5.0 accepts 97.8%. The v1.6.0 page gave 61,270 statements. That count
> left out 363 files, most of them extension install scripts.

### vs `pg_query_go`, in one place

`pg_query_go` *is* the PostgreSQL parser (via cgo), so on coverage it is the
100% baseline. The trade is everything else. Measured over the 8,420 statements
of the 24-file subset, with the DDL and the utility statements:

| | pgparse | pg_query_go v18.1.0 |
|---|--:|--:|
| statements accepted (valid PG) | 99.997% | 100% |
| statements with a full tree | 99.997% | 100% |
| latency / statement | **~1.19 µs** | ~8.8 µs |
| speedup | **~7.4×** | 1× |
| Go memory / statement | **~1.0 KB** | ~2.7 KB |
| Go allocations / statement | **~9** | ~55 |
| cgo / C toolchain | none | required |

Memory and allocations count the Go heap only, not the C heap of `pg_query_go`.
In short: `pg_query_go` for the exact PostgreSQL node tree; pgparse for a typed Go
tree, ~7.4× faster, with no cgo. On the TPC-H queries, pgparse is ~12× faster.

> The page of v1.6.1 gave ~8.6×, for 5,933 statements. That set left out the
> statements that were a `RawStmt`. The queries in it are not slower now.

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
| **pgparse** | **~1,290** | **3 MB** | **18 MB** |
| GoSQLX v1.19 | ~2,140 | 5 MB | 19 MB |
| pg_query_go v18 (cgo) | ~8,510 | 10 MB | 22 MB |
| go-pgquery (wasm) | ~74,500 | 290 MB | 303 MB |

**8 concurrent workers**

| engine | ns / statement | peak RSS |
|---|--:|--:|
| **pgparse** | **~497** | **25 MB** |
| GoSQLX v1.19 | ~899 | 26 MB |
| pg_query_go v18 (cgo) | ~2,090 | 28 MB |
| go-pgquery (wasm) | ~22,000 | 302 MB |

This corpus includes the statements that an engine rejects, so its figures
differ from the table above.

**The wasm memory cost, and why pgparse avoids it.** WebAssembly linear memory
can only *grow*: `memory.grow` never shrinks, and freed blocks are not returned
to the OS. The wasm build also pays about **290 MB** at startup. Its memory under
concurrency is much better than it was: the June 2026 build peaks at about
2.2 GB with 8 workers on this machine, and the December 2026 build at about
302 MB.

pgparse is pure Go with no linear memory. Each parse allocates only its AST
(tokens alias the input string — zero copy), and the garbage collector reclaims
it. Peak memory with 8 workers is about 12× below the wasm build and slightly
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
BenchmarkParse/simple-10       2019957      582 ns/op   68.74 MB/s     776 B/op     9 allocs/op
BenchmarkParse/join-10          675326     1806 ns/op  137.30 MB/s    2304 B/op    12 allocs/op
BenchmarkParse/cte_window-10    613118     1938 ns/op  158.44 MB/s    2457 B/op    18 allocs/op
BenchmarkParse/expr_heavy-10    469213     2591 ns/op  100.36 MB/s    3057 B/op    22 allocs/op
BenchmarkParse/insert-10        603636     1992 ns/op   96.89 MB/s    1825 B/op    25 allocs/op
BenchmarkTokenize-10           1000000     1045 ns/op  237.34 MB/s    2304 B/op     1 allocs/op
BenchmarkTPCHParse-10            13909    86532 ns/op               100071 B/op   480 allocs/op
BenchmarkTPCHDeparse-10          58310    20618 ns/op                10940 B/op    24 allocs/op
BenchmarkTPCHWalk-10            104691    11382 ns/op                    0 B/op     0 allocs/op
```

The depth and node-count guards that make `Parse` safe on untrusted input (see
[Stability](#stability)) add no allocations.

Against v1.6.1 on the same machine, the queries take the same time. A DDL script
takes about twice the time, 0.7 µs for each statement, because each statement now
has a full tree.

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
| **pgparse** | **~4,440** | **~4,550** | **~22** |
| `pg_query_go` v18 | ~53,900 | ~17,900 | ~393 |
| **pgparse advantage** | **~12× faster** | **~3.9× less** | **~18× fewer** |

`pg_query_go` produces the exact PostgreSQL node tree, with the position of each
node. Its per-call cost includes the cgo
boundary and protobuf (de)serialization of that tree, which is the real price a
Go program pays to use it. pgparse gives a lean Go AST instead, with
no cgo and the throughput above. Pick accordingly.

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

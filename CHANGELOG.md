# Changelog

All notable changes to this project are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and the project follows
[Semantic Versioning](https://semver.org/) — see [Stability](README.md#stability).

## [Unreleased]

## [1.7.0] — 2026-12-24

Every statement of the PostgreSQL 18 grammar now has a full tree. Of the 69,231
valid statements in the PostgreSQL 18 source, pgparse accepts 69,229, and none of
them is a `RawStmt`. In v1.6.1, 28,806 were. The new API is additive.

### Changed
- **Statements that were a `RawStmt` now have their own types.** Code that finds
  `SET`, `COPY`, `GRANT`, `MERGE` or `CREATE FUNCTION` through a `RawStmt` must
  use the new type, such as `SetStmt` or `CopyStmt`. A statement that does not
  match the grammar is still a `RawStmt`.
- `DropStmt.Object` has more values, and `CreateTableStmt`, `CreateViewStmt`,
  `CreateIndexStmt`, `AlterTableStmt` and `DropStmt` have more fields. The old
  fields keep their values. `DropStmt.Names` has the tables, views, indexes and
  sequences, and `DropStmt.Objects` has the other objects.
- `Walk` visits the statements inside `EXPLAIN`, `PREPARE`, `DECLARE`, `COPY`,
  `CREATE RULE`, `CREATE SCHEMA` and a `BEGIN ATOMIC` body, with their tables.
- `Classify` returns `ClassTransaction` for `PREPARE TRANSACTION`, not
  `ClassReadOnly`. `Mutates` is false for both.
- `Parse` takes the same time for a query. A DDL script takes about twice the time,
  0.7 µs for each statement, because it has full trees.

### Added
- 88 statement types for DDL, access, session and maintenance statements,
  `MERGE`, and the types that they use, such as `ObjectRef`, `Signature`, `Role`
  and `Option`.
- `Assignment.Targets`, for a multi-column `SET` with a subscript or a field:
  `SET (a[1], b.c) = (1, 2)`.
- `testdata/utility.sql` has at least one statement for each form of the grammar.
  CI checks that PostgreSQL builds the same tree from the output of `Deparse`.

### Fixed
- A function body in `BEGIN ATOMIC ... END` stays in one statement. A semicolon in
  the body divided it before.
- `Deparse` keeps the space in `0 .a`, so the number does not take the dot.

## [1.6.1] — 2026-12-24

The AST, the `Deparse` output and the error messages do not change.

### Changed
- **`Parse` takes 16–21% less time than v1.6.0 on most queries, and 8% less on an
  `INSERT`.** It makes 14–40% fewer allocations. The parser reads a plain column
  or number directly, and its tokens hold no pointers. The lexer counts the
  tokens, and the counts set the size of the node chunks.
- `Parse` uses 0–9% more memory for a query, because a count can be a little too
  high.
- **`Deparse` takes 12% less time.** `Tokenize` takes 4% less.
- pgparse is ~12× faster than `pg_query_go` on TPC-H and ~8.6× faster on the
  regression suite.

### Fixed
- **A long script of DDL took quadratic time.** Each statement that pgparse keeps
  as a `RawStmt` after a failed structured parse, such as
  `ALTER TABLE t OWNER TO x`, scanned the script from its start. A script with
  10,000 of these statements now takes 3.4 ms, not 27.8 ms.
- **The statement counts in the v1.6.0 notes were too low.** They left out 363 of
  the 814 `.sql` files in the PostgreSQL 18 source. The full set has 69,231 valid
  statements. v1.6.0 and v1.6.1 accept 69,229 of them (99.997%), and 28,806 of
  those are a `RawStmt`. v1.5.0 accepts 67,711 (97.8%). The parser did not change.
- The TPC-H table in the README now has the figures of this version. All speed and
  memory tables come from new runs.

## [1.6.0] — 2026-12-24

pgparse accepts 61,268 of the 61,270 valid statements in the PostgreSQL 18 source
tree. v1.5.0 accepts 59,768. PostgreSQL also rejects the last two, after its
parser. Of the accepted statements, 23,444 are a `RawStmt`, not a full tree.

This release corrects some trees that were wrong. Read "Fixed" before you
upgrade if your code reads those nodes.

### Added
- **Table expressions:** `ONLY`, `TABLESAMPLE`, `ROWS FROM (…)`, three-part
  names, column aliases on a join in parentheses, a join `USING` alias, and
  joins that nest without parentheses.
- **SQL/JSON and SQL/XML:** the constructors, the query functions,
  `JSON_TABLE`, `XMLTABLE`, `IS JSON` and `IS DOCUMENT`.
- **Expressions:** `BETWEEN SYMMETRIC`, `SIMILAR TO`, `LIKE … ESCAPE`,
  `LIKE ANY (…)`, `AT LOCAL`, `OPERATOR(schema.op)`, `IS UNKNOWN`,
  `IS NORMALIZED`, `VARIADIC`, `name := value`, and any prefix operator.
- **Types:** all multi-word types, interval fields, `SETOF`, `%TYPE`, and a typed
  literal with any type name.
- **Literals:** `U&'…'` with `UESCAPE`, a string that continues on the next line,
  `0x1F`, `0o17`, `0b101` and `1_000`.
- **Statements:** `WITH TIES`, `GROUP BY DISTINCT`, `AS [NOT] MATERIALIZED`,
  `OVERRIDING`, `WHERE CURRENT OF`, `RETURNING WITH (OLD AS o)`,
  `SELECT INTO TEMP`, `MERGE` in a CTE, and `CREATE INDEX CONCURRENTLY`.
- **AST:** the nodes `PostfixExpr` and `CurrentOfExpr`, the types `TableSample`,
  `ReturningAliases`, `StringForm` and `IntoKind`, the literal kind
  `LitDefault`, and new fields on the existing nodes. Nothing is removed.
- `TestTreeEquality` compares PostgreSQL's parse tree of each statement with its
  tree of the `Deparse` output. `make fullcorpus` runs it on the PostgreSQL
  source.

### Fixed
- **Operator precedence now follows PostgreSQL.** `2 * a ^ 3` was `(2 * a) ^ 3`.
  `~ a + b` was `(~ a) + b`. The levels of `IS`, comparison, `IN`, `BETWEEN` and
  `LIKE` were also wrong in some combinations.
- **`ONLY` was read as a table name.** `UPDATE ONLY t SET a = 1` gave the table
  `only`, without an error.
- **Some parts of a statement were lost without an error,** so the `Deparse`
  output had a different meaning:
  - the `E`, `B` and `X` string prefixes, and the unit in `INTERVAL '90' day`
  - the alias of the target table in `INSERT` and `UPDATE`
  - the catalog in `a.b.c`
  - `WITH TIES`, `MATERIALIZED`, `VARIADIC`, `CONCURRENTLY`, and `TEMP` in
    `SELECT INTO`
- `0x1F` was `0` with the alias `x1f`, and `1_0` was `1` with the alias `_0`.
- **`a=-1` was one operator `=-`.** Operators now split as in PostgreSQL.
- **`x::double precision` read `precision` as the column alias.**
- **`DEFAULT` was a string literal with the text `DEFAULT`.** It now has the kind
  `LitDefault`, so it differs from `'DEFAULT'`.
- `IN ((SELECT …))` sets `InExpr.Subquery`.
- `Deparse` quotes every reserved word that is an identifier. The column `"user"`
  was printed as `user`, which is a function.

### Changed
- **`Parse` takes 2–9% more time than v1.5.0, and `Deparse` about 11% more.** The
  larger grammar needs larger nodes and more checks. pgparse is ~10× faster than
  `pg_query_go` on TPC-H and ~8× faster on the regression suite.

## [1.5.0] — 2026-12-23

### Changed
- **`Parse` takes 33–46% less time and makes 39–67% fewer allocations.** One
  precedence-climbing loop replaces a chain of one function for each operator
  level. Small AST nodes come from per-parse chunks of at most 32 nodes, and
  lists have their exact size. A caller that keeps one small node keeps its
  chunk in memory. The AST and the error messages do not change.
- **`Tokenize` takes 34% less time** and makes one allocation. Upper-case
  keywords do not allocate.
- **`Walk` takes 93% less time.** It visits the same nodes in the same order, but
  uses a type switch instead of reflection.
- **`Deparse` takes 21% less time** and allocates only its result.
- The comparison uses `pg_query_go` v18.1.0, GoSQLX v1.19.0 and the
  `go-pgquery` build of 2026-12-22.

### Fixed
- **A long DDL script failed with "maximum nesting depth exceeded".** Each DDL
  statement that fell back to a `RawStmt` could keep some of the depth budget, so
  a script with about 1,000 of them failed on a flat statement. The fallback now
  restores the depth.
- **The published speed against `pg_query_go` was wrong.** The benchmark set
  `CGO_CFLAGS`, which removed `-O2` from the C build of `pg_query_go`. The README
  said ~38× (TPC-H) and ~18× (regression suite). With `-O2` and the latest
  versions, the figures are ~10.7× and ~8.5×.

## [1.4.0] — 2026-12-22

### Changed
- **pgparse requires Go 1.26 or later.** CI tests on Go 1.26 and 1.27.
- **Parsing is 6–10% faster, and tokenizing is 18% faster.** The keyword,
  type-word and utility-word lookups are `switch` functions instead of maps.
  Allocations do not change.

### Fixed
- **`Deparse` of a `*WindowDef` returned an empty string.** It now returns the
  window specification, for example `(PARTITION BY a ORDER BY b)`. `Walk`
  visits `*WindowDef` nodes, so a caller that deparses each node got `""`.

### Internal
- Strict golangci-lint v2.16.0, ast-grep rules, and a hygiene job (tidy, fmt,
  vet, fix) run in CI. See [CONTRIBUTING.md](CONTRIBUTING.md#lint-and-checks).
- The large parser and deparser functions are split into smaller ones. The
  parse tree, `Deparse`, `Classify`, `Walk` and `Tokenize` give byte-identical
  output on all 8,462 statements of the regression corpus.

## [1.3.1] — 2026-12-21

### Fixed
- **Unquoted identifiers now fold to lower case, as in PostgreSQL** ([#4]).
  The parser kept the source case of an unquoted identifier. `Deparse` then
  quoted it to keep that case, which changed its meaning:
  `FROM big_spenders B` became `FROM big_spenders AS "B"`, and `COUNT(*)`
  became `"COUNT"(*)`. Now `B` is stored and deparsed as `b`. A quoted
  identifier such as `"Users"` keeps its case. Only ASCII letters fold, as
  PostgreSQL does for UTF-8.

  **Note:** AST name fields (`Name`, `Alias`, `Schema`, column references)
  now hold the folded name for an unquoted identifier. Code that compared
  them with the source spelling, such as `Name == "Users"`, must compare
  with the lower-case name.

[#4]: https://github.com/zkrebbekx/pgparse/issues/4

## [1.3.0] — 2026-07-02

### Security
- **Fixed an unrecoverable stack-overflow DoS on long operator chains.** The
  depth guard previously counted only recursive-descent nesting, so input that
  built a very deep AST *iteratively* — long left-associative chains such as
  `a+a+…+a`, `a OR a OR …`, `x::int::int…`, `t JOIN t JOIN …`, or
  `SELECT…UNION…UNION…` — parsed without tripping the limit. A single valid input
  under `MaxInputBytes` (≈8 MB) then crashed the process with
  `fatal error: stack overflow` the moment the tree was passed to a recursive
  consumer (`Deparse`, `Walk`, or a caller's own walk) — a fatal error that
  `recover` cannot catch. The depth limit now bounds total AST depth, counting
  these iterative chains as well, so any tree `Parse` returns is safe to traverse
  recursively. Purely *wide* input (large `IN`/`VALUES`/projection lists) is
  unaffected. Reported values, not depth, drive the new rejection, so legitimate
  queries are unchanged.

### Added
- **`MaxNodes`** — a tunable ceiling (like `MaxInputBytes`) on the number of
  expression atoms `Parse` will build from one input, a backstop against
  memory-amplifying input that packs many nodes into few bytes.
- The fuzz target now drives `Walk`, `Deparse`, and a re-parse of the deparsed
  output on every successfully parsed input, so the stack-overflow class is
  fuzz-visible (parsing alone never exercised the recursive consumers).

### Fixed
- **Deparse round-trip fidelity.** Nested symbolic prefix operators now keep a
  separating space (`~ ~ ~ 1`, `- - 1`) so they no longer deparse into a single
  merged operator token or a `--` comment, and function names that require
  quoting (e.g. `"Weird Name"()`) are now quoted on output. Both previously
  produced text that did not re-parse.

## [1.2.0] — 2026-06-29

### Added
- **Reserved keywords are accepted as attribute names after `.`** — e.g.
  `t.order`, `t.group`, `t.limit`, `(x).order`. PostgreSQL allows any keyword
  (reserved included) in the `ColLabel` position following a `.`; pgparse
  previously rejected these with `expected name after '.'`. A bare unqualified
  reserved keyword (`SELECT order`) is still rejected, matching PostgreSQL.

### Changed
- **Performance: ~60% less memory allocated per parse, ~5–14% faster.** Two
  allocation cuts, no API or AST change:
  - The lexer's token slice is now drawn from a `sync.Pool` on the internal
    parse path, eliminating a per-parse backing-array allocation (it was ~59% of
    all bytes allocated). The token slice is pure scratch — the AST copies out
    every string it keeps — so reuse is safe, and `Parse` remains safe for
    concurrent use. The exported `Tokenize` is unchanged.
  - Dotted name parts are gathered in a stack buffer and the AST slice is sized
    once, removing the append-grow reallocation on qualified references like
    `t.col`.
  - Measured deltas (`go test -bench`): bytes/op −49% to −76% (geomean −61%),
    time −5% to −14% (geomean −7%), allocs/op down across the board.

## [1.1.1] — 2026-06-22

### Fixed
- **Stack overflow on adversarial input (security).** Prefix operators (`NOT`,
  unary `-`/`+`/`~`) and multidimensional `ARRAY[` literals recurse outside
  `parseExpr`, so they bypassed the recursion-depth guard: a single ≤16 MiB
  `Parse` call of e.g. `NOT NOT NOT …` or `- - - …` or `ARRAY[[[ …` could
  overflow the goroutine stack — a fatal runtime error that `recover()` cannot
  catch, crashing the process. These paths now enforce `maxNestingDepth` like
  every other recursion, closing a hole in the "safe on untrusted input"
  guarantee. Added regression tests for each vector and fuzz seeds. Thanks to an
  external security review for the report.

## [1.1.0] — 2026-06-22

Grammar coverage of the PostgreSQL regression suite rises from 97.8% to **99.4%**.
All additions are backward-compatible (new node/field, no removals).

### Added
- `FieldExpr` node: field selection on a composite expression — `(x).a`,
  `arr[1].field`, `func(...).f`, and `(x).*`.
- INSERT column targets may now carry subscript/field indirection:
  `INSERT INTO t (f2[1], f4[1].g) VALUES (...)`.
- `ON CONFLICT` targets may be expressions, e.g. `ON CONFLICT (lower(name))`.
- `JoinExpr.Alias`: join aliases — `a JOIN b USING (i) AS x` and
  `(a JOIN b) AS x`.
- Set-returning-function column-definition lists: `f(...) AS x(a int, b text)`
  and `f(...) AS (a int)`. `FuncTable.ColumnsText` keeps the verbatim list so the
  column types survive a deparse.
- Non-reserved keywords are accepted as column aliases after `AS` (e.g.
  `count(*) AS desc`).
- More built-in type names take a typed string literal (geometric types
  `point`/`box`/`circle`/…, `bit`, `int4`, `oid`, `xml`, …).

## [1.0.0] — 2026-06-21

First stable release. The public API is now covered by Semantic Versioning.

### Added
- `Walk(Node, func(Node) bool)` — depth-first pre-order AST traversal (returning
  false skips a node's children).
- Runnable godoc examples for `Parse`, `Deparse`, `Mutates`, and `Walk`.
- `CONTRIBUTING.md`.

### Fixed
- `position(substr IN string)` parsed the substring at full expression
  precedence and swallowed the `IN`; it now stops below comparison level.

### Changed
- **API freeze for 1.0.** Unexported internal types that had no usable public
  surface: `Parser`, `Keyword`, and the `Token.Kw` field. The public API is
  `Parse` / `ParseOne` / `Tokenize` / `Deparse` / `Walk` / `Classify` /
  `Mutates`, the AST node types, `Lexer` / `Token`, `SyntaxError`, and
  `MaxInputBytes`.
- Documented that `Parse` is safe for concurrent use and that `Deparse` assumes
  an acyclic tree.

## [0.3.2] — 2026-06-21

### Fixed
- **Stack overflow on deeply nested input.** Recursive descent now enforces a
  nesting-depth limit (`maxNestingDepth`); pathological input returns a
  `SyntaxError` instead of a fatal, unrecoverable stack overflow. Reachable on
  untrusted input (the browser playground, servers parsing user SQL).
- **Deparse fidelity.** Recursive-CTE `SEARCH`/`CYCLE` clauses and window-frame
  `EXCLUDE` clauses, previously consumed but dropped, are now preserved verbatim
  (`CTE.Aux`, `WindowFrame.Exclude`). Deparse is faithful, not just idempotent.

### Added
- `MaxInputBytes` — caps input size to prevent unbounded allocation on untrusted
  input (default 16 MiB).
- `SyntaxError` now reports `Line` and `Col` (1-based) in addition to `Pos`, and
  `Error()` renders the line/column.
- `SECURITY.md`, `CHANGELOG.md`, and a documented stability policy.

### Changed
- Documented that `Mutates`/`Classify` is a syntactic hint, **not** a security
  boundary (cannot detect side effects inside functions).

## [0.3.1] — 2026-06-21
- Docs/tooling refresh so pkg.go.dev reflects the current README (no library
  code change). Browser playground redesign, logos, social card; CI coverage
  (Codecov), `govulncheck`, Dependabot; corpus coverage test (~89%); benchmark
  targets bumped to latest (`pg_query_go` v6.2.2, GoSQLX v1.14.0).

## [0.3.0] — 2026-06-20
### Added
- Browser WebAssembly playground.
- `ClassTransaction` for transaction-control statements (non-mutating).

## [0.2.0] — 2026-06-20
### Added
- DDL: `CREATE TABLE`/`VIEW`/`INDEX`, `ALTER TABLE`, `DROP`.
- Grammar to ~97.8% of the PostgreSQL regression suite: JSON/array/bitwise/regex
  operators, `ANY`/`ALL`, `ARRAY`, `IS DISTINCT FROM`, `VALUES`, set-returning
  functions in `FROM`, `LATERAL`/`NATURAL` joins, `GROUP BY` grouping sets,
  `FETCH`/`FOR UPDATE`, window frames/`FILTER`/`WITHIN GROUP`, `WITH` everywhere,
  `SELECT … INTO`, and utility/admin statements as `RawStmt`.
- `Mutates`/`Classify` read/write classifier.
- AST→SQL deparser with idempotent round-trip testing.

## [0.1.0] — 2026-06-20
### Added
- Initial pure-Go PostgreSQL parser: SELECT/INSERT/UPDATE/DELETE, joins, CTEs,
  subqueries, set operations, window functions, the scalar expression grammar,
  and an idiomatic typed AST. No cgo, no WebAssembly runtime.

[Unreleased]: https://github.com/zkrebbekx/pgparse/compare/v1.7.0...HEAD
[1.7.0]: https://github.com/zkrebbekx/pgparse/compare/v1.6.1...v1.7.0
[1.6.1]: https://github.com/zkrebbekx/pgparse/compare/v1.6.0...v1.6.1
[1.6.0]: https://github.com/zkrebbekx/pgparse/compare/v1.5.0...v1.6.0
[1.5.0]: https://github.com/zkrebbekx/pgparse/compare/v1.4.0...v1.5.0
[1.4.0]: https://github.com/zkrebbekx/pgparse/compare/v1.3.1...v1.4.0
[1.3.1]: https://github.com/zkrebbekx/pgparse/compare/v1.3.0...v1.3.1
[1.3.0]: https://github.com/zkrebbekx/pgparse/compare/v1.2.0...v1.3.0
[1.2.0]: https://github.com/zkrebbekx/pgparse/compare/v1.1.1...v1.2.0
[1.1.1]: https://github.com/zkrebbekx/pgparse/compare/v1.1.0...v1.1.1
[1.1.0]: https://github.com/zkrebbekx/pgparse/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/zkrebbekx/pgparse/compare/v0.3.2...v1.0.0
[0.3.2]: https://github.com/zkrebbekx/pgparse/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/zkrebbekx/pgparse/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/zkrebbekx/pgparse/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/zkrebbekx/pgparse/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/zkrebbekx/pgparse/releases/tag/v0.1.0

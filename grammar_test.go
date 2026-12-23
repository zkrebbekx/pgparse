package pgparse

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// deparseCase is one statement and the text that Deparse gives for it. An empty
// want means the statement itself. PostgreSQL builds the same parse tree for
// both: TestTreeEquality in the comparison module checks that on its corpus.
type deparseCase struct{ sql, want string }

func checkDeparse(cases []deparseCase) {
	for _, c := range cases {
		want := c.want
		if want == "" {
			want = c.sql
		}
		Convey("When "+c.sql+" is parsed and deparsed", func() {
			stmt, err := ParseOne(c.sql)
			So(err, ShouldBeNil)
			again, err := ParseOne(want)
			So(err, ShouldBeNil)

			Convey("Then no part of the statement is lost", func() {
				So(Deparse(stmt), ShouldEqual, want)
				So(Deparse(again), ShouldEqual, want)
			})
		})
	}
}

func TestGrammarFrom(t *testing.T) {
	Convey("Given statements with FROM items and joins", t, func() {
		checkDeparse([]deparseCase{
			{sql: `SELECT * FROM ONLY t`},
			{sql: `SELECT * FROM ONLY (t) AS x`, want: `SELECT * FROM ONLY t AS x`},
			{sql: `SELECT * FROM t *`, want: `SELECT * FROM t`},
			{sql: `SELECT * FROM db.s.t`},
			{sql: `SELECT * FROM t AS x (a, b)`},
			{sql: `SELECT * FROM t TABLESAMPLE bernoulli (10) REPEATABLE (5)`},
			{sql: `SELECT * FROM t AS x TABLESAMPLE s.system (1.5, 2)`},
			{sql: `SELECT * FROM ROWS FROM (f(1), g(2) AS (a int, b text)) WITH ORDINALITY AS r (a, b, n)`, want: `SELECT * FROM ROWS FROM (f(1), g(2) AS (a int, b text)) WITH ORDINALITY AS r(a, b, n)`},
			{sql: `SELECT * FROM LATERAL ROWS FROM (f(1)) AS r`},
			{sql: `SELECT * FROM (a JOIN b ON true) AS j (x, y)`},
			{sql: `SELECT * FROM (a JOIN b USING (id) AS k)`},
			{sql: `SELECT * FROM a JOIN b USING (id) AS k`},
			{sql: `SELECT * FROM (a CROSS JOIN b) JOIN c ON true`},
			{sql: `SELECT * FROM a JOIN (b JOIN c ON b.x = c.x) ON a.x = b.x`},
			{sql: `SELECT * FROM a JOIN b JOIN c ON b.x = c.x ON a.x = b.x`},
			{sql: `SELECT * FROM ((SELECT 1) UNION SELECT 2) AS x`, want: `SELECT * FROM (SELECT 1 UNION SELECT 2) AS x`},
			{sql: `SELECT * FROM ((SELECT 1)) AS x`, want: `SELECT * FROM (SELECT 1) AS x`},
			{sql: `SELECT * FROM CAST(1 AS int) AS x`},
			{sql: `SELECT * FROM left('abc', 1) AS x`, want: `SELECT * FROM "left"('abc', 1) AS x`},
			{sql: `SELECT * FROM current_date AS d`},
			{sql: `SELECT * FROM (SELECT 1)`},
			{sql: `SELECT * FROM a NATURAL LEFT JOIN b`},
			{sql: `SELECT * FROM f(1) AS (a int COLLATE "C", b text)`},
		})
	})
}

func TestGrammarSelect(t *testing.T) {
	Convey("Given statements with SELECT clauses", t, func() {
		checkDeparse([]deparseCase{
			{sql: `SELECT`},
			{sql: `SELECT FROM t`},
			{sql: `SELECT 1 a INTO TEMP TABLE x FROM t`, want: `SELECT 1 AS a INTO TEMPORARY x FROM t`},
			{sql: `SELECT 1 INTO UNLOGGED x`},
			{sql: `SELECT 1 INTO LOCAL TEMPORARY s.x`, want: `SELECT 1 INTO TEMPORARY s.x`},
			{sql: `SELECT a FROM t GROUP BY DISTINCT ROLLUP (a), CUBE (b)`},
			{sql: `SELECT a FROM t GROUP BY ALL a`, want: `SELECT a FROM t GROUP BY a`},
			{sql: `SELECT a FROM t ORDER BY a FETCH FIRST 5 ROWS WITH TIES`},
			{sql: `SELECT a FROM t FETCH FIRST ROW ONLY`, want: `SELECT a FROM t LIMIT 1`},
			{sql: `SELECT a FROM t FETCH NEXT (1 + 2) ROWS ONLY`, want: `SELECT a FROM t LIMIT (1 + 2)`},
			{sql: `SELECT a FROM t OFFSET 5 ROWS LIMIT 2`, want: `SELECT a FROM t LIMIT 2 OFFSET 5`},
			{sql: `SELECT a FROM t FOR UPDATE OF t NOWAIT FOR SHARE OF u SKIP LOCKED`},
			{sql: `SELECT a FROM t FOR READ ONLY`, want: `SELECT a FROM t`},
			{sql: `SELECT a AS select, b value FROM t`, want: `SELECT a AS "select", b AS value FROM t`},
			{sql: `SELECT a user FROM t`, want: `SELECT a AS "user" FROM t`},
			{sql: `SELECT a "user" FROM t`, want: `SELECT a AS "user" FROM t`},
			{sql: `SELECT * FROM t ORDER BY a USING OPERATOR(pg_catalog.<) NULLS LAST`},
			{sql: `SELECT * FROM t ORDER BY a USING >`},
			{sql: `TABLE t`, want: `SELECT * FROM t`},
			{sql: `TABLE ONLY s.t`, want: `SELECT * FROM ONLY s.t`},
			{sql: `VALUES (1, DEFAULT), (2, 3) ORDER BY 1`},
			{sql: `SELECT (VALUES (1))`},
			{sql: `(SELECT 1 LIMIT 1) UNION ALL (SELECT 2 ORDER BY 1) LIMIT 3`},
			{sql: `WITH a AS MATERIALIZED (SELECT 1), b AS NOT MATERIALIZED (SELECT 2) SELECT * FROM a, b`},
			{sql: `WITH m AS (MERGE INTO t USING s ON t.a = s.a WHEN MATCHED THEN DELETE RETURNING t.a) SELECT * FROM m`},
			{sql: `SELECT sum(a) OVER (w ROWS 1 PRECEDING) FROM t WINDOW w AS (PARTITION BY b)`},
		})
	})
}

func TestGrammarDML(t *testing.T) {
	Convey("Given statements with DML", t, func() {
		checkDeparse([]deparseCase{
			{sql: `INSERT INTO t AS x (a) VALUES (DEFAULT)`},
			{sql: `INSERT INTO db.s.t VALUES (1)`},
			{sql: `INSERT INTO t OVERRIDING SYSTEM VALUE VALUES (1)`},
			{sql: `INSERT INTO t (a) OVERRIDING USER VALUE SELECT 1`},
			{sql: `INSERT INTO t VALUES (1) UNION SELECT 2`},
			{sql: `INSERT INTO t VALUES (1) ORDER BY 1`},
			{sql: `INSERT INTO t (SELECT 1)`, want: `INSERT INTO t SELECT 1`},
			{sql: `INSERT INTO t WITH x AS (SELECT 1) SELECT * FROM x`},
			{sql: `INSERT INTO t VALUES (1) ON CONFLICT (a COLLATE "C" text_ops, lower(b)) WHERE a > 0 DO UPDATE SET a = excluded.a WHERE t.a < 5`},
			{sql: `INSERT INTO t VALUES (1) ON CONFLICT ON CONSTRAINT c DO NOTHING`},
			{sql: `INSERT INTO t DEFAULT VALUES RETURNING WITH (OLD AS o, NEW AS n) o.a, n.a`},
			{sql: `UPDATE ONLY t AS x SET a = DEFAULT WHERE CURRENT OF c`},
			{sql: `UPDATE ONLY (t) SET a = 1`, want: `UPDATE ONLY t SET a = 1`},
			{sql: `UPDATE t SET (a, b) = ROW(1, DEFAULT), c.d[1] = 2 FROM u RETURNING WITH (NEW AS n) n.a`, want: `UPDATE t SET (a, b) = row(1, DEFAULT), c.d[1] = 2 FROM u RETURNING WITH (NEW AS n) n.a`},
			{sql: `UPDATE t SET (a, b) = (SELECT 1, 2)`},
			{sql: `DELETE FROM ONLY t AS x USING u WHERE x.a = u.a RETURNING WITH (OLD AS o) o.*`},
			{sql: `DELETE FROM t WHERE CURRENT OF c`},
			{sql: `CREATE INDEX CONCURRENTLY i ON t (a)`},
			{sql: `CREATE UNIQUE INDEX i ON ONLY t (a)`},
		})
	})
}

func TestGrammarOperators(t *testing.T) {
	Convey("Given statements with Operators", t, func() {
		checkDeparse([]deparseCase{
			{sql: `SELECT a = -1, a=-1, a+-1, a@-1`, want: `SELECT a = -1, a = -1, a + -1, a @- 1`},
			{sql: `SELECT ~ a + b, (~ a) + b, @ a * b, !! a & b`, want: `SELECT ~a + b, (~a) + b, @a * b, !!a & b`},
			{sql: `SELECT -a ^ 2, 2 * a ^ 3, a ^ b ^ c`},
			{sql: `SELECT a OPERATOR(pg_catalog.+) b, OPERATOR(pg_catalog.-) a`, want: `SELECT a OPERATOR(pg_catalog.+) b, OPERATOR(pg_catalog.-)a`},
			{sql: `SELECT a AND b OR NOT c = d`},
			{sql: `SELECT NOT a IS NULL, a = b IS TRUE, (a IS NULL) = b`},
			{sql: `SELECT a IS UNKNOWN, a IS NOT UNKNOWN, a IS DOCUMENT, a IS NOT DOCUMENT`},
			{sql: `SELECT a IS NORMALIZED, a IS NOT NFKC NORMALIZED, a ISNULL, a NOTNULL`, want: `SELECT a IS NORMALIZED, a IS NOT NFKC NORMALIZED, a IS NULL, a IS NOT NULL`},
			{sql: `SELECT a IS JSON, a IS NOT JSON OBJECT, a IS JSON ARRAY WITH UNIQUE KEYS, a IS JSON SCALAR WITHOUT UNIQUE`},
			{sql: `SELECT a BETWEEN SYMMETRIC 1 AND 2, a NOT BETWEEN 1 AND b + 2, a BETWEEN ASYMMETRIC 1 AND 2`, want: `SELECT a BETWEEN SYMMETRIC 1 AND 2, a NOT BETWEEN 1 AND b + 2, a BETWEEN 1 AND 2`},
			{sql: `SELECT a LIKE 'x' ESCAPE '!', a NOT ILIKE 'x' ESCAPE '', a SIMILAR TO 'x', a NOT SIMILAR TO 'x' ESCAPE '#'`},
			{sql: `SELECT a LIKE ANY (ARRAY['x', 'y']), a NOT ILIKE ALL (b), a = ANY (SELECT 1), a OPERATOR(pg_catalog.=) ANY (b)`},
			{sql: `SELECT a IN (1, 2), a NOT IN ((SELECT 1)), a IN (VALUES (1), (2))`, want: `SELECT a IN (1, 2), a NOT IN (SELECT 1), a IN (VALUES (1), (2))`},
			{sql: `SELECT (a, b) OVERLAPS (c, d), ROW(a, b) = ROW(1, 2), ROW()`, want: `SELECT (a, b) OVERLAPS (c, d), row(a, b) = row(1, 2), row()`},
			{sql: `SELECT (a, b) IN (SELECT 1, 2), a IS NOT DISTINCT FROM b`},
			{sql: `SELECT a AT TIME ZONE 'UTC' AT TIME ZONE b, a AT LOCAL, a + b AT TIME ZONE 'x'`},
			{sql: `SELECT a COLLATE "C" || b COLLATE s."D", -a::int, (-a)::int, a::int[1]`, want: `SELECT a COLLATE "C" || b COLLATE s."D", -CAST(a AS int), CAST((-a) AS int), CAST(a AS int[1])`},
			{sql: `SELECT a[1:], a[:], a[1][2:3], (a).b[1].c, (f(x)).*, $1.a, ($1).b[2]`},
			{sql: `SELECT EXISTS (SELECT 1), ARRAY[[1, 2], [3, 4]], ARRAY[]::int[], ARRAY(SELECT 1)`, want: `SELECT EXISTS (SELECT 1), ARRAY[ARRAY[1, 2], ARRAY[3, 4]], CAST(ARRAY[] AS int[]), ARRAY(SELECT 1)`},
			{sql: `SELECT CASE a WHEN 1 THEN 2 ELSE 3 END, CASE WHEN a THEN b END`},
		})
	})
}

func TestGrammarTypes(t *testing.T) {
	Convey("Given statements with Literals and types", t, func() {
		checkDeparse([]deparseCase{
			{sql: `SELECT '&', '&a\0061', "&a" FROM t`},
			{sql: `SELECT E'a\nb\'c', B'101', X'1F', N'x', 'it''s', $$a'b$$, $q$x$$y$q$`, want: `SELECT E'a\nb\'c', B'101', X'1F', nchar 'x', 'it''s', 'a''b', 'x$$y'`},
			{sql: `SELECT U&'d\0061t\+000061', U&'d!0061' UESCAPE '!', U&"d\0061t"`, want: `SELECT 'data', 'da', dat`},
			{sql: `SELECT 'a'
'b', E'a'
'b\n'`, want: `SELECT 'ab', E'ab\n'`},
			{sql: `SELECT 1_000, 0x1F, 0o17, 0b101, 1.5e10, .5, 5., 1_0.0_1`},
			{sql: `SELECT INTERVAL '1' YEAR, INTERVAL '1-2' YEAR TO MONTH, INTERVAL '1' DAY TO SECOND (3), INTERVAL (2) '1 s', INTERVAL '1' SECOND (2)`, want: `SELECT CAST('1' AS interval year), CAST('1-2' AS interval year to month), CAST('1' AS interval day to second(3)), CAST('1 s' AS interval(2)), CAST('1' AS interval second(2))`},
			{sql: `SELECT INTERVAL '1' week, date '2020-01-01', timestamp with time zone 'now', time (3) without time zone '1:00', s.t 'x', double precision '1', numeric(3, 1) '2.5'`, want: `SELECT CAST('1' AS interval) AS week, CAST('2020-01-01' AS date), CAST('now' AS timestamp with time zone), CAST('1:00' AS time(3) without time zone), CAST('x' AS s.t), CAST('1' AS double precision), CAST('2.5' AS numeric(3,1))`},
			{sql: `SELECT a::double precision, a::character varying(5)[], a::timestamp(3) with time zone, a::bit varying(3), a::national character varying(3), a::nchar(2), a::int ARRAY[3], a::interval hour to minute, a::s."T"(1, -2), a::"char", a::char, a::bit, a::float(3), a::dec(3, 2)`, want: `SELECT CAST(a AS double precision), CAST(a AS character varying(5)[]), CAST(a AS timestamp(3) with time zone), CAST(a AS bit varying(3)), CAST(a AS national character varying(3)), CAST(a AS nchar(2)), CAST(a AS int[3]), CAST(a AS interval hour to minute), CAST(a AS s."T"(1,-2)), CAST(a AS "char"), CAST(a AS char), CAST(a AS bit), CAST(a AS float(3)), CAST(a AS dec(3,2))`},
			{sql: `SELECT a::time with time zone, int4 '1', bool 't', f(1) 'x'`, want: `SELECT CAST(a AS time with time zone), CAST('1' AS int4), CAST('t' AS bool), CAST('x' AS f(1))`},
			{sql: `SELECT true, false, NULL, user, current_user, current_date, current_time(2), localtimestamp, current_catalog, session_user, "user"`},
		})
	})
}

func TestGrammarSQLFunctions(t *testing.T) {
	Convey("Given statements with SQL functions", t, func() {
		checkDeparse([]deparseCase{
			{sql: `SELECT collation for (a)`, want: `SELECT pg_catalog.pg_collation_for(a)`},
			{sql: `SELECT extract(year FROM a), extract('epoch' FROM a), position('a' IN b)`, want: `SELECT extract(year FROM a), extract(epoch FROM a), position('a' IN b)`},
			{sql: `SELECT substring(a FROM 1 FOR 2), substring(a FOR 2), substring(a SIMILAR 'x' ESCAPE '#'), substring(a, 1, 2), "substring"(a, 1), substring(a FROM 'x')`},
			{sql: `SELECT trim(a), trim(BOTH 'x' FROM a), trim(LEADING FROM a), trim(TRAILING 'x' FROM a), trim(FROM a), trim('x', a)`},
			{sql: `SELECT overlay(a PLACING b FROM 1), overlay(a PLACING b FROM 1 FOR 2), overlay(a, b, 1), normalize(a), normalize(a, NFC), treat(a AS int)`, want: `SELECT overlay(a PLACING b FROM 1), overlay(a PLACING b FROM 1 FOR 2), overlay(a, b, 1), normalize(a), normalize(a, nfc), treat(a AS int)`},
			{sql: `SELECT coalesce(a, 1), greatest(a, b), least(a), nullif(a, b), grouping(a, b)`},
			{sql: `SELECT f(VARIADIC a), f(1, VARIADIC b => 2), f(a => 1, b := 2), f(ALL a), f(DISTINCT a, b ORDER BY a DESC), s.f(*)`, want: `SELECT f(VARIADIC a), f(1, VARIADIC b => 2), f(a => 1, b := 2), f(a), f(DISTINCT a, b ORDER BY a DESC), s.f(*)`},
			{sql: `SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY a) FILTER (WHERE b) OVER w FROM t WINDOW w AS ()`},
			{sql: `SELECT rank() OVER (ORDER BY a RANGE BETWEEN '1 day' PRECEDING AND UNBOUNDED FOLLOWING EXCLUDE CURRENT ROW)`},
		})
	})
}

func TestGrammarJSONFunctions(t *testing.T) {
	Convey("Given statements with SQL/JSON", t, func() {
		checkDeparse([]deparseCase{
			{sql: `SELECT JSON_OBJECT(KEY 'a' VALUE 1), JSON_OBJECT(key VALUE 1)`, want: `SELECT json_object(KEY 'a' VALUE 1), json_object(key VALUE 1)`},
			{sql: `SELECT JSON('{}'), JSON('{}' FORMAT JSON ENCODING UTF8 WITH UNIQUE KEYS), JSON_SCALAR(1), JSON_SERIALIZE('{}' RETURNING bytea FORMAT JSON)`, want: `SELECT json('{}'), json('{}' FORMAT JSON ENCODING utf8 WITH UNIQUE KEYS), json_scalar(1), json_serialize('{}' RETURNING bytea FORMAT JSON)`},
			{sql: `SELECT JSON_OBJECT('a': 1, 'b' VALUE 2 NULL ON NULL WITH UNIQUE KEYS RETURNING jsonb), JSON_OBJECT(), JSON_OBJECT('{a,1}'), JSON_OBJECT('a' VALUE b FORMAT JSON ABSENT ON NULL)`, want: `SELECT json_object('a' : 1, 'b' VALUE 2 NULL ON NULL WITH UNIQUE KEYS RETURNING jsonb), json_object(), json_object('{a,1}'), json_object('a' VALUE b FORMAT JSON ABSENT ON NULL)`},
			{sql: `SELECT JSON_ARRAY(1, 2 FORMAT JSON NULL ON NULL RETURNING text), JSON_ARRAY(), JSON_ARRAY(SELECT 1 RETURNING jsonb), JSON_ARRAY(RETURNING text)`, want: `SELECT json_array(1, 2 FORMAT JSON NULL ON NULL RETURNING text), json_array(), json_array(SELECT 1 RETURNING jsonb), json_array(RETURNING text)`},
			{sql: `SELECT JSON_OBJECTAGG(a: b ABSENT ON NULL WITHOUT UNIQUE KEYS) FILTER (WHERE a), JSON_ARRAYAGG(a ORDER BY b NULL ON NULL RETURNING text) OVER ()`, want: `SELECT json_objectagg(a : b ABSENT ON NULL WITHOUT UNIQUE KEYS) FILTER (WHERE a), json_arrayagg(a ORDER BY b NULL ON NULL RETURNING text) OVER ()`},
			{sql: `SELECT JSON_EXISTS(a, '$.x' PASSING 1 AS x, b AS "Y" TRUE ON ERROR), JSON_EXISTS(a FORMAT JSON, '$')`, want: `SELECT json_exists(a, '$.x' PASSING 1 AS x, b AS "Y" TRUE ON ERROR), json_exists(a FORMAT JSON, '$')`},
			{sql: `SELECT JSON_VALUE(a, '$' RETURNING int DEFAULT 1 + 2 ON EMPTY ERROR ON ERROR), JSON_VALUE(a, '$' NULL ON EMPTY)`, want: `SELECT json_value(a, '$' RETURNING int DEFAULT 1 + 2 ON EMPTY ERROR ON ERROR), json_value(a, '$' NULL ON EMPTY)`},
			{sql: `SELECT JSON_QUERY(a, '$' WITH CONDITIONAL ARRAY WRAPPER KEEP QUOTES ON SCALAR STRING EMPTY ARRAY ON EMPTY EMPTY OBJECT ON ERROR), JSON_QUERY(a, '$' WITHOUT WRAPPER OMIT QUOTES), JSON_QUERY(a, '$' WITH UNCONDITIONAL WRAPPER), JSON_QUERY(a, '$' WITH WRAPPER)`, want: `SELECT json_query(a, '$' WITH CONDITIONAL ARRAY WRAPPER KEEP QUOTES ON SCALAR STRING EMPTY ARRAY ON EMPTY EMPTY OBJECT ON ERROR), json_query(a, '$' WITHOUT WRAPPER OMIT QUOTES), json_query(a, '$' WITH UNCONDITIONAL WRAPPER), json_query(a, '$' WITH WRAPPER)`},
			{sql: `SELECT * FROM JSON_TABLE(a, '$[*]' AS p PASSING 1 AS x COLUMNS (n FOR ORDINALITY, b int PATH '$.b' DEFAULT 0 ON EMPTY, c text EXISTS PATH '$.c' FALSE ON ERROR, d jsonb FORMAT JSON PATH '$.d' WITH WRAPPER KEEP QUOTES, e int, NESTED PATH '$.z[*]' AS q COLUMNS (f int, NESTED '$.y' COLUMNS (g int))) ERROR ON ERROR) AS j`, want: `SELECT * FROM json_table(a, '$[*]' AS p PASSING 1 AS x COLUMNS ( n FOR ORDINALITY, b int PATH '$.b' DEFAULT 0 ON EMPTY, c text EXISTS PATH '$.c' FALSE ON ERROR, d jsonb FORMAT JSON PATH '$.d' WITH WRAPPER KEEP QUOTES, e int, NESTED PATH '$.z[*]' AS q COLUMNS ( f int, NESTED '$.y' COLUMNS ( g int ) ) ) ERROR ON ERROR) AS j`},
			{sql: `SELECT * FROM t, LATERAL JSON_TABLE(t.a, '$' COLUMNS (b int)) AS j (x)`, want: `SELECT * FROM t, LATERAL json_table(t.a, '$' COLUMNS ( b int )) AS j(x)`},
		})
	})
}

func TestGrammarXMLFunctions(t *testing.T) {
	Convey("Given statements with XML", t, func() {
		checkDeparse([]deparseCase{
			{sql: `SELECT xmlelement(NAME foo, xmlattributes(a AS b, c), 'x', d), xmlelement(NAME "Foo"), xmlforest(a, b AS c), xmlconcat(a, b)`},
			{sql: `SELECT xmlparse(DOCUMENT a), xmlparse(CONTENT a PRESERVE WHITESPACE), xmlparse(CONTENT a STRIP WHITESPACE), xmlpi(NAME foo), xmlpi(NAME foo, 'x')`},
			{sql: `SELECT xmlroot(a, VERSION '1.0'), xmlroot(a, VERSION NO VALUE, STANDALONE YES), xmlroot(a, VERSION '1', STANDALONE NO VALUE), xmlroot(a, VERSION '1', STANDALONE NO)`, want: `SELECT xmlroot(a, VERSION '1.0'), xmlroot(a , VERSION NO VALUE, STANDALONE YES), xmlroot(a, VERSION '1' , STANDALONE NO VALUE), xmlroot(a, VERSION '1' , STANDALONE NO)`},
			{sql: `SELECT xmlserialize(CONTENT a AS text), xmlserialize(DOCUMENT a AS varchar(5) INDENT), xmlserialize(CONTENT a AS text NO INDENT), xmlexists('//a' PASSING BY VALUE b), xmlexists('//a' PASSING b BY REF)`},
			{sql: `SELECT * FROM XMLTABLE('/a' PASSING b COLUMNS c int PATH 'c' DEFAULT 1 NOT NULL, n FOR ORDINALITY, d text NULL) AS x`, want: `SELECT * FROM xmltable('/a' PASSING b COLUMNS c int PATH 'c' DEFAULT 1 NOT NULL, n FOR ORDINALITY, d text NULL) AS x`},
			{sql: `SELECT * FROM t, LATERAL XMLTABLE(XMLNAMESPACES('u' AS n, DEFAULT 'v'), '/a' PASSING BY REF t.b COLUMNS c int)`, want: `SELECT * FROM t, LATERAL xmltable(xmlnamespaces('u' AS n, DEFAULT 'v'), '/a' PASSING BY REF t.b COLUMNS c int)`},
		})
	})
}

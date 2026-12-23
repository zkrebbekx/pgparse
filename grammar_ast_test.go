package pgparse

import (
	"reflect"
	"strings"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// selectExpr parses sql as one SELECT and returns its first target.
func selectExpr(sql string) Expr {
	stmt, err := ParseOne(sql)
	So(err, ShouldBeNil)
	return as[*SelectStmt](stmt).Columns[0].Expr
}

// group renders e with parentheses around each unary and binary operation.
func group(e Expr) string {
	switch x := e.(type) {
	case *BinaryExpr:
		return "(" + group(x.Left) + " " + x.Op + " " + group(x.Right) + ")"
	case *UnaryExpr:
		return "(" + x.Op + " " + group(x.Operand) + ")"
	case *IsExpr:
		return "(" + group(x.Expr) + " IS)"
	case *InExpr:
		return "(" + group(x.Expr) + " IN)"
	default:
		return Deparse(e)
	}
}

func TestPrecedence(t *testing.T) {
	Convey("Given expressions without parentheses", t, func() {
		cases := []struct{ expr, want string }{
			{"a + b * c ^ d", "(a + (b * (c ^ d)))"},
			{"a ^ b ^ c", "((a ^ b) ^ c)"},
			{"- a ^ b", "((- a) ^ b)"},
			{"~ a + b", "(~ (a + b))"},
			{"~ a || b", "((~ a) || b)"},
			{"|| a + b", "(|| (a + b))"},
			{"a || b + c", "(a || (b + c))"},
			{"a = b IS NULL", "((a = b) IS)"},
			{"NOT a = b", "(NOT (a = b))"},
			{"a = b IN (1)", "(a = (b IN))"},
			{"a || b IN (1)", "((a || b) IN)"},
			{"a OR b AND NOT c", "(a OR (b AND (NOT c)))"},
			{"a=-1", "(a = (- 1))"},
			{"a*-b", "(a * (- b))"},
			{"a <-> b < c", "((a <-> b) < c)"},
		}
		for _, c := range cases {
			Convey("When "+c.expr+" is parsed", func() {
				e := selectExpr("SELECT " + c.expr)

				Convey("Then the operators group as in PostgreSQL", func() {
					So(group(e), ShouldEqual, c.want)
				})
			})
		}
	})
}

func TestGrammarAST(t *testing.T) {
	Convey("Given an INSERT with DEFAULT and the text 'DEFAULT'", t, func() {
		stmt, err := ParseOne("INSERT INTO t VALUES (DEFAULT, 'DEFAULT')")
		So(err, ShouldBeNil)

		Convey("When the row is read", func() {
			row := as[*InsertStmt](stmt).Rows[0]

			Convey("Then the two values have different kinds", func() {
				So(as[*Literal](row[0]).Kind, ShouldEqual, LitDefault)
				So(as[*Literal](row[1]).Kind, ShouldEqual, LitString)
			})
		})
	})

	Convey("Given string constants of each form", t, func() {
		cases := []struct {
			sql  string
			form StringForm
			val  string
		}{
			{`SELECT 'a''b'`, StringPlain, "a'b"},
			{`SELECT $x$a'b$x$`, StringPlain, "a'b"},
			{`SELECT U&'\0061\+01F600\D83D\DE00'`, StringPlain, "a😀😀"},
			{`SELECT B'101'`, StringBit, "101"},
			{`SELECT x'1F'`, StringHex, "1F"},
		}
		for _, c := range cases {
			Convey("When "+c.sql+" is parsed", func() {
				lit := as[*Literal](selectExpr(c.sql))

				Convey("Then the literal has the form and the value", func() {
					So(lit.Form, ShouldEqual, c.form)
					So(lit.Val, ShouldEqual, c.val)
				})
			})
		}
	})

	Convey("Given a typed interval with a unit", t, func() {
		Convey("When INTERVAL '90' day is parsed", func() {
			cast := as[*CastExpr](selectExpr("SELECT INTERVAL '90' day"))

			Convey("Then the type keeps the unit", func() {
				So(cast.Type, ShouldEqual, "interval day")
			})
		})
	})

	Convey("Given a table expression with every new part", t, func() {
		stmt, err := ParseOne("SELECT 1 FROM ONLY c.s.t AS x TABLESAMPLE system (1) JOIN b ON true")
		So(err, ShouldBeNil)

		Convey("When the tree is read", func() {
			join := as[*JoinExpr](as[*SelectStmt](stmt).From[0])
			table := as[*TableName](join.Left)

			Convey("Then each part has its own field", func() {
				So(join.On, ShouldNotBeNil)
				So(table.Only, ShouldBeTrue)
				So(table.Catalog, ShouldEqual, "c")
				So(table.Schema, ShouldEqual, "s")
				So(table.Sample.Method, ShouldEqual, "system")
			})
		})
	})

	Convey("Given a join with a USING alias and an alias of its own", t, func() {
		stmt, err := ParseOne("SELECT 1 FROM (a JOIN b USING (id) AS k) AS j (x)")
		So(err, ShouldBeNil)

		Convey("When the join is read", func() {
			join := as[*JoinExpr](as[*SelectStmt](stmt).From[0])

			Convey("Then the two aliases are separate", func() {
				So(join.UsingAlias, ShouldEqual, "k")
				So(join.Alias, ShouldEqual, "j")
				So(join.Columns, ShouldResemble, []string{"x"})
			})
		})
	})

	Convey("Given a data-modifying CTE that is a MERGE", t, func() {
		res, err := Parse("WITH m AS (MERGE INTO t USING s ON true WHEN MATCHED THEN DELETE RETURNING 1) SELECT * FROM m")
		So(err, ShouldBeNil)

		Convey("When the result is classified", func() {
			Convey("Then it is a write", func() {
				So(res.Mutates(), ShouldBeTrue)
			})
		})
	})
}

func TestWalkGrammar(t *testing.T) {
	Convey("Given statements with a column z inside each new construct", t, func() {
		for _, sql := range []string{
			"SELECT 1 FROM t TABLESAMPLE system (z)",
			"SELECT 1 FROM t TABLESAMPLE system (1) REPEATABLE (z)",
			"SELECT 1 FROM ROWS FROM (f(z))",
			"SELECT json_array(SELECT z)",
			"SELECT a LIKE b ESCAPE z",
			"SELECT z IS DOCUMENT",
			"SELECT z AT LOCAL",
			"SELECT 1 FROM json_table(z, '$' COLUMNS (a int))",
			"SELECT 1 FROM json_table(a, '$' COLUMNS (b int DEFAULT z ON EMPTY))",
			"SELECT xmlforest(z AS a)",
			"UPDATE t SET (a) = ROW(z)",
		} {
			Convey("When "+sql+" is walked", func() {
				stmt, err := ParseOne(sql)
				So(err, ShouldBeNil)
				found := false
				Walk(stmt, func(n Node) bool {
					ref, ok := n.(*ColumnRef)
					found = found || ok && ref.Parts[0] == "z"
					return true
				})

				Convey("Then the walk visits z", func() {
					So(found, ShouldBeTrue)
				})
			})
		}
	})
}

func TestGrammarErrors(t *testing.T) {
	Convey("Given statements that PostgreSQL rejects", t, func() {
		for _, sql := range []string{
			"SELECT * FROM a.b.c.d",
			"SELECT * FROM ONLY (t",
			"SELECT * FROM (a JOIN b ON true",
			"SELECT * FROM a JOIN b",
			"SELECT * FROM ROWS FROM ()",
			"SELECT * FROM ROWS FROM (f(1)",
			"SELECT * FROM t TABLESAMPLE system",
			"SELECT * FROM t TABLESAMPLE system (1",
			"SELECT * FROM t TABLESAMPLE system (1) REPEATABLE 1",
			"SELECT * FROM t AS x (a",
			"SELECT 1 ORDER BY 1 ORDER BY 2",
			"SELECT 1 LIMIT 1 LIMIT 2",
			"SELECT 1 OFFSET 1 OFFSET 2",
			"SELECT 1 FETCH FIRST 1 ROWS WITH",
			"SELECT f(VARIADIC a, b)",
			"SELECT f(a ORDER b)",
			"SELECT f(a) WITHIN GROUP (a)",
			"SELECT f(a) WITHIN GROUP ORDER BY a",
			"SELECT f(a) FILTER (a)",
			"SELECT a IS NOT",
			"SELECT a IS JSON WITH",
			"SELECT a OPERATOR(+",
			"SELECT a OPERATOR(b) c",
			"SELECT OPERATOR(pg_catalog.) c",
			"SELECT a BETWEEN 1",
			"SELECT a BETWEEN 1 OR 2",
			"SELECT a = ANY",
			"SELECT a = ANY (1",
			"SELECT a AT 1",
			"SELECT a COLLATE 1",
			"SELECT CASE WHEN a THEN b",
			"SELECT CASE WHEN a b END",
			"SELECT CAST(a int)",
			"SELECT CAST(a AS)",
			"SELECT CAST(a AS int",
			"SELECT a::",
			"SELECT a::numeric(1",
			"SELECT a::int[",
			"SELECT a::int[1",
			"SELECT a::int ARRAY[",
			"SELECT a::interval hour to",
			"SELECT a::timestamp with time",
			"SELECT a::s.",
			"SELECT numeric(1 '2'",
			"SELECT extract(year a)",
			"SELECT extract(year FROM)",
			"SELECT extract(year FROM a",
			"SELECT position(a)",
			"SELECT position(a IN",
			"SELECT substring(a FROM)",
			"SELECT trim(BOTH)",
			"SELECT treat(a int)",
			"SELECT treat(a AS)",
			"SELECT collation for a",
			"SELECT json_object('a': )",
			"SELECT json_object('a' VALUE)",
			"SELECT json_object('a': 1 NULL ON)",
			"SELECT json_object('a': 1 WITH UNIQUE",
			"SELECT json_array(1 FORMAT)",
			"SELECT json_array(1 RETURNING)",
			"SELECT json_exists(a)",
			"SELECT json_exists(a, )",
			"SELECT json_exists(a, '$' PASSING 1)",
			"SELECT json_exists(a, '$' PASSING 1 AS)",
			"SELECT json_value(a, '$' DEFAULT ON EMPTY)",
			"SELECT json_value(a, '$' DEFAULT 1 ON)",
			"SELECT json_query(a, '$' WITH CONDITIONAL)",
			"SELECT * FROM json_table(a, '$' COLUMNS)",
			"SELECT * FROM json_table(a, '$' COLUMNS (b))",
			"SELECT * FROM json_table(a, '$' COLUMNS (b int PATH))",
			"SELECT * FROM json_table(a, '$' COLUMNS (NESTED '$'))",
			"SELECT * FROM json_table(a, '$' COLUMNS (b int)",
			"SELECT xmlelement(foo)",
			"SELECT xmlelement(NAME)",
			"SELECT xmlelement(NAME a, xmlattributes(1 AS))",
			"SELECT xmlforest(a AS)",
			"SELECT xmlparse(a)",
			"SELECT xmlparse(DOCUMENT)",
			"SELECT xmlpi(foo)",
			"SELECT xmlroot(a)",
			"SELECT xmlroot(a, VERSION)",
			"SELECT xmlroot(a, VERSION '1', STANDALONE)",
			"SELECT xmlserialize(a AS text)",
			"SELECT xmlserialize(CONTENT a)",
			"SELECT xmlserialize(CONTENT a AS)",
			"SELECT xmlexists('a')",
			"SELECT xmlexists('a' PASSING)",
			"SELECT * FROM xmltable('a')",
			"SELECT * FROM xmltable('a' PASSING b)",
			"SELECT * FROM xmltable('a' PASSING b COLUMNS)",
			"SELECT * FROM xmltable('a' PASSING b COLUMNS c)",
			"SELECT * FROM xmltable('a' PASSING b COLUMNS c int PATH)",
			"INSERT INTO t OVERRIDING VALUES (1)",
			"INSERT INTO t VALUES 1",
			"INSERT INTO t VALUES (1",
			"INSERT INTO t",
			"INSERT INTO t VALUES (1) RETURNING WITH (OLD o) 1",
			"INSERT INTO t VALUES (1) RETURNING WITH (OLD AS o 1",
			"INSERT INTO t VALUES (1) RETURNING",
			"INSERT INTO t VALUES (1) ON CONFLICT DO",
			"INSERT INTO t VALUES (1) ON CONFLICT (a DO NOTHING",
			"UPDATE t SET (a, b) (1, 2)",
			"UPDATE t SET (a, b) = (1, 2",
			"UPDATE t SET a",
			"UPDATE t SET a = 1 WHERE CURRENT OF",
			"UPDATE ONLY (t SET a = 1",
			"DELETE t",
			"DELETE FROM t WHERE",
			"WITH a AS NOT (SELECT 1) SELECT 1",
			"WITH a AS (SELECT 1 SELECT 1",
			`SELECT U&'\00'`,
			`SELECT U&'\D83D'`,
			`SELECT U&'\D83Dx'`,
			`SELECT U&'\0000'`,
			`SELECT U&'a`,
			"SELECT E'a",
			"SELECT 'a' 'b'",
		} {
			Convey("When "+sql+" is parsed", func() {
				_, err := Parse(sql)

				Convey("Then the result is an error", func() {
					So(err, ShouldNotBeNil)
				})
			})
		}
	})
}

func TestGrammarDepth(t *testing.T) {
	Convey("Given constructs that nest 100,000 levels deep", t, func() {
		cases := []struct{ name, open, core, end string }{
			{"joins in parentheses", "(", "a", " JOIN b ON true)"},
			{"prefix operators", "@ ", "1", ""},
			{"qualified prefix operators", "OPERATOR(s.@) ", "1", ""},
			{"nested JSON columns", "NESTED '$' COLUMNS (", "a int", ")"},
			{"ROWS FROM", "f((SELECT 1 FROM ROWS FROM (", "f(1)", ")))"},
			{"json_array queries", "json_array(SELECT ", "1", ")"},
			{"xmlelement", "xmlelement(NAME a, ", "1", ")"},
			{"trim", "trim(BOTH FROM ", "a", ")"},
		}
		prefix := map[string]string{
			"joins in parentheses": "SELECT 1 FROM ",
			"nested JSON columns":  "SELECT 1 FROM json_table(a, '$' COLUMNS (",
		}
		const levels = 100_000
		for _, c := range cases {
			Convey("When "+c.name+" are parsed", func() {
				start := prefix[c.name]
				if start == "" {
					start = "SELECT "
				}
				_, err := Parse(start + strings.Repeat(c.open, levels) + c.core + strings.Repeat(c.end, levels))

				Convey("Then the depth limit gives an error", func() {
					So(err, ShouldNotBeNil)
					So(err.Error(), ShouldContainSubstring, "nesting depth")
				})
			})
		}
	})
}

func TestTokenizeOperators(t *testing.T) {
	Convey("Given operator characters without spaces", t, func() {
		cases := []struct {
			sql  string
			want []string
		}{
			{"a=-1", []string{"a", "=", "-", "1"}},
			{"a@-1", []string{"a", "@-", "1"}},
			{"a<--b", []string{"a", "<"}},
			{"a*/*c*/b", []string{"a", "*", "b"}},
			{"a:=b", []string{"a", ":=", "b"}},
			{"a::b", []string{"a", "::", "b"}},
		}
		for _, c := range cases {
			Convey("When "+c.sql+" is tokenized", func() {
				toks, err := Tokenize(c.sql)
				So(err, ShouldBeNil)
				var got []string
				for _, tok := range toks {
					if tok.Type != TokenEOF {
						got = append(got, tok.Val)
					}
				}

				Convey("Then the operators split as in PostgreSQL", func() {
					So(reflect.DeepEqual(got, c.want), ShouldBeTrue)
				})
			})
		}
	})
}

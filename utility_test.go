package pgparse

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// utilityCorpus returns the statements of testdata/utility.sql, which has one
// statement on each line for every form of DDL and utility statement. The tests
// in comparison/ check that PostgreSQL accepts each of them.
func utilityCorpus() []string {
	raw, err := os.ReadFile("testdata/utility.sql")
	So(err, ShouldBeNil)
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func TestUtilityCorpus(t *testing.T) {
	Convey("Given one statement for each form of DDL and utility statement", t, func() {
		corpus := utilityCorpus()
		var stmts []Stmt
		for _, sql := range corpus {
			s, err := ParseOne(sql)
			So(err, ShouldBeNil)
			stmts = append(stmts, s)
		}

		Convey("When each one is parsed", func() {
			var raw []string
			for i, s := range stmts {
				if isStmt[*RawStmt](s) {
					raw = append(raw, corpus[i])
				}
			}
			Convey("Then none is a RawStmt", func() {
				So(raw, ShouldBeEmpty)
			})
		})

		Convey("When each one is deparsed and parsed again", func() {
			var changed []string
			for _, s := range stmts {
				text := Deparse(s)
				again, err := ParseOne(text)
				if err != nil || isStmt[*RawStmt](again) || Deparse(again) != text {
					changed = append(changed, text)
				}
			}
			Convey("Then the text does not change", func() {
				So(changed, ShouldBeEmpty)
			})
		})

		Convey("When each one is classified", func() {
			var wrong []string
			for i, s := range stmts {
				word := strings.ToLower(strings.Fields(corpus[i])[0])
				if _, ok := utilityClass(word); !ok && rawClass(word) != ClassDDL {
					continue // A query, or MERGE after WITH.
				}
				if tx, ok := s.(*TransactionStmt); ok && tx.Kind == "PREPARE TRANSACTION" {
					continue // A RawStmt with PREPARE is read-only.
				}
				if Classify(s) != rawClass(word) {
					wrong = append(wrong, corpus[i])
				}
			}
			Convey("Then it has the class of a RawStmt with the same first word", func() {
				So(wrong, ShouldBeEmpty)
			})
		})

		Convey("When the types of the statements are collected", func() {
			seen := map[string]bool{}
			for _, s := range stmts {
				Walk(s, func(n Node) bool {
					n.node()
					if st, ok := n.(Stmt); ok {
						st.stmt()
						_ = Classify(st)
					}
					seen[reflect.TypeOf(n).Elem().Name()] = true
					return true
				})
			}
			src, err := os.ReadFile("utility.go")
			So(err, ShouldBeNil)
			var missing []string
			for _, m := range regexp.MustCompile(`func \(\*(\w+)\) stmt\(\)`).FindAllSubmatch(src, -1) {
				if !seen[string(m[1])] {
					missing = append(missing, string(m[1]))
				}
			}
			Convey("Then every statement type is among them", func() {
				So(missing, ShouldBeEmpty)
			})
		})
	})
}

func TestUtilityFields(t *testing.T) {
	Convey("Given utility statements", t, func() {
		cases := []struct {
			sql  string
			want Stmt
		}{
			{"BEGIN READ ONLY", &TransactionStmt{Kind: "BEGIN", Modes: []string{"READ ONLY"}}},
			{"END", &TransactionStmt{Kind: "COMMIT"}},
			{"ABORT", &TransactionStmt{Kind: "ROLLBACK"}},
			{"SET LOCAL a.b = 'x', 1", &SetStmt{
				Scope: "LOCAL", Name: "a.b",
				Values: []Expr{&Literal{Kind: LitString, Val: "x"}, &Literal{Kind: LitInt, Val: "1"}},
			}},
			{`NOTIFY c, E'a\nb\\\x41\u00e9'`, &NotifyStmt{Channel: "c", Payload: "a\nb\\Aé"}},
			{"TRUNCATE ONLY a, s.b CASCADE", &TruncateStmt{
				Tables: []*TableName{{Name: "a", Only: true}, {Schema: "s", Name: "b"}}, Cascade: true,
			}},
			{`GRANT SELECT (a), "update" ON t TO PUBLIC, CURRENT_USER`, &GrantStmt{
				Privileges: []Privilege{{Name: "SELECT", Columns: []string{"a"}}, {Name: "UPDATE"}},
				Kind:       "TABLE", Tables: []*TableName{{Name: "t"}},
				Grantees: []Role{{Name: "public"}, {Name: "CURRENT_USER", Keyword: true}},
			}},
			{"COMMENT ON COLUMN s.t.c IS NULL", &CommentStmt{
				Object: &ObjectRef{Kind: "COLUMN", Name: []string{"c"}, Table: &TableName{Schema: "s", Name: "t"}},
				Null:   true,
			}},
			{"DROP FUNCTION f(int), g CASCADE", &DropStmt{
				Object: "FUNCTION", Cascade: true, Objects: []*ObjectRef{
					{Kind: "FUNCTION", Name: []string{"f"}, Signature: &Signature{Args: []FuncArg{{Type: "int"}}}},
					{Kind: "FUNCTION", Name: []string{"g"}},
				},
			}},
			{"ALTER SCHEMA a OWNER TO b", &AlterObjectStmt{
				Object: &ObjectRef{Kind: "SCHEMA", Name: []string{"a"}}, Action: "OWNER TO", Owner: &Role{Name: "b"},
			}},
			{"CREATE TYPE mood AS ENUM ('it''s', 'ok')", &CreateTypeStmt{
				Name: []string{"mood"}, Kind: "ENUM", Values: []string{"it's", "ok"},
			}},
		}
		Convey("When each one is parsed", func() {
			Convey("Then the fields hold its parts", func() {
				for _, c := range cases {
					s, err := ParseOne(c.sql)
					So(err, ShouldBeNil)
					So(s, ShouldResemble, c.want)
				}
			})
		})
	})

	Convey("Given a CREATE FUNCTION with a dollar-quoted body", t, func() {
		s, err := ParseOne("CREATE FUNCTION f(a int DEFAULT 1) RETURNS int AS $x$\nit's; $1\n$x$ LANGUAGE plpgsql STABLE")
		So(err, ShouldBeNil)
		Convey("When the tree is inspected", func() {
			f := as[*CreateFunctionStmt](s)
			Convey("Then it has the arguments, the source text and the options", func() {
				So(f.Args[0].Name, ShouldEqual, "a")
				So(f.Args[0].Default, ShouldResemble, &Literal{Kind: LitInt, Val: "1"})
				So(f.Options[0].Text, ShouldResemble, []string{"\nit's; $1\n"})
				So(f.Options[1], ShouldResemble, FunctionOption{Kind: "LANGUAGE", Value: "plpgsql"})
				So(f.Options[2], ShouldResemble, FunctionOption{Kind: "STABLE"})
			})
		})
	})
}

func TestUtilityNested(t *testing.T) {
	Convey("Given statements that contain other statements", t, func() {
		cases := []struct{ sql, tables string }{
			{"EXPLAIN ANALYZE SELECT * FROM a JOIN b ON true", "a b"},
			{"PREPARE p AS UPDATE a SET x = (SELECT 1 FROM b)", "a b"},
			{"MERGE INTO a USING (SELECT * FROM b) s ON EXISTS (SELECT 1 FROM c) WHEN MATCHED THEN UPDATE SET x = (SELECT 1 FROM d)", "a b c d"},
			{"COPY (SELECT * FROM a) TO STDOUT", "a"},
			{"DECLARE c CURSOR FOR SELECT * FROM a", "a"},
			{"CREATE MATERIALIZED VIEW a AS SELECT * FROM b", "a b"},
			{"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC DELETE FROM a; SELECT 1 FROM b; END", "a b"},
			{"CREATE RULE r AS ON INSERT TO a DO ALSO (DELETE FROM b; INSERT INTO c VALUES (1))", "a b c"},
			{"CREATE SCHEMA s CREATE TABLE a (x int REFERENCES b) CREATE VIEW c AS SELECT * FROM d", "a b c d"},
			{"CREATE TABLE a (LIKE b, EXCLUDE (x WITH =) WHERE (y > 1)) INHERITS (c)", "a b c"},
			{"CREATE TABLE a PARTITION OF b FOR VALUES IN (1)", "a b"},
			{"ALTER TABLE a ATTACH PARTITION b FOR VALUES FROM (1) TO (2), INHERIT c", "a b c"},
			{"DROP TRIGGER t ON a", "a"},
		}
		Convey("When the tables are collected with Walk", func() {
			Convey("Then the tables of the inner statements are there too", func() {
				for _, c := range cases {
					s, err := ParseOne(c.sql)
					So(err, ShouldBeNil)
					var tables []string
					Walk(s, func(n Node) bool {
						if tn, ok := n.(*TableName); ok {
							tables = append(tables, tn.Name)
						}
						return true
					})
					So(strings.Join(tables, " "), ShouldEqual, c.tables)
				}
			})
		})
	})

	Convey("Given a script with a function body that has semicolons", t, func() {
		const body = "BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; SELECT 2; END"
		Convey("When the function is valid", func() {
			res, err := Parse("CREATE FUNCTION f() RETURNS int " + body + "; SELECT 3")
			Convey("Then the body is one part of the first statement", func() {
				So(err, ShouldBeNil)
				So(len(res.Stmts), ShouldEqual, 2)
				So(len(as[*CreateFunctionStmt](res.Stmts[0]).Body), ShouldEqual, 2)
			})
		})
		Convey("When the function has an option that pgparse does not know", func() {
			res, err := Parse("CREATE FUNCTION f() RETURNS int NEWOPTION " + body + "; SELECT 3")
			Convey("Then the RawStmt has the whole body", func() {
				So(err, ShouldBeNil)
				So(len(res.Stmts), ShouldEqual, 2)
				So(as[*RawStmt](res.Stmts[0]).SQL, ShouldEndWith, "END")
			})
		})
	})
}

func TestUtilityFallback(t *testing.T) {
	Convey("Given statements that do not match the grammar", t, func() {
		cases := []string{
			"CREATE ASSERTION a CHECK (true)",
			"CREATE WIDGET w",
			"CREATE OR REPLACE TABLE t (a int)",
			"CREATE TEMP SCHEMA s",
			"CREATE SCHEMA s CREATE SCHEMA u",
			"CREATE SCHEMA s CREATE ROLE r",
			"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1; NEWSTMT; END",
			"CREATE RULE r AS ON INSERT TO t DO (VACUUM)",
			"CREATE RULE r AS ON INSERT TO t DO (CREATE TABLE u (a int))",
			"CREATE TABLE t (a int, PERIOD FOR b (c, d))",
			"CREATE TABLE t (a int DEFERRABLE)",
			"CREATE TABLE t PARTITION OF p FOR VALUES WITH (MODULUS 4)",
			"CREATE TABLE t (a int GENERATED ALWAYS AS IDENTITY ())",
			"CREATE TABLE t (FOREIGN KEY (PERIOD a, b) REFERENCES u)",
			"ALTER TABLE t ALTER a FROB",
			"ALTER TABLE t ALTER a SET FROB",
			"ALTER TABLE t FROB",
			"ALTER WIDGET w RENAME TO x",
			"ALTER OPERATOR CLASS c USING btree ADD STORAGE int",
			"ALTER FUNCTION f(int)",
			"ALTER POLICY IF EXISTS p ON t TO a",
			"ALTER PUBLICATION p ADD (a = 1)",
			"ALTER TEXT SEARCH PARSER p (a = 1)",
			"CREATE PUBLICATION p FOR a",
			"DROP COLUMN t.c",
			"DROP WIDGET w",
			"EXPLAIN VACUUM",
			"EXPLAIN CREATE TABLE t (a int)",
			"PREPARE p AS CREATE TABLE t (a int)",
			"REVOKE ADMIN OPTION FOR SELECT ON t FROM a",
			"GRANT a (b) TO c",
			"GRANT 'x' ON t TO c",
			`GRANT "a b" ON t TO c`,
			"SET x",
			`SET x TO E'\u12'`,
			"SET x TO N'a'",
			"SET TRANSACTION",
			"FETCH ABSOLUTE FROM c",
			"DO LANGUAGE plpgsql",
			"DISCARD x",
			"LOAD x",
			"COPY t",
			"MERGE INTO t USING s ON true",
			"SHOW",
			"CLUSTER t USING",
			"REINDEX",
			"WITH x AS (SELECT 1) TRUNCATE t",
		}
		Convey("When each one is parsed in a script", func() {
			var got []string
			for _, sql := range cases {
				res, err := Parse(sql + "; SELECT 1")
				So(err, ShouldBeNil)
				So(len(res.Stmts), ShouldEqual, 2)
				So(isStmt[*SelectStmt](res.Stmts[1]), ShouldBeTrue)
				if raw, ok := res.Stmts[0].(*RawStmt); ok {
					got = append(got, raw.SQL)
				}
			}
			Convey("Then it is a RawStmt, and the rest of the script is parsed", func() {
				So(got, ShouldResemble, cases)
			})
		})
	})

	Convey("Given very deep nesting in utility statements", t, func() {
		prefixes := []string{
			"EXPLAIN ", "PREPARE x AS ", "CREATE FUNCTION f() BEGIN ATOMIC ", "CREATE SCHEMA a ",
			"CREATE RULE a AS ON SELECT TO b DO (", "EXPLAIN WITH x AS (", "ALTER TABLE a ADD CHECK (",
		}
		Convey("When each one is parsed", func() {
			Convey("Then the parser ends without a panic", func() {
				for _, s := range prefixes {
					So(func() { _, _ = parseInternal(strings.Repeat(s, 20_000)) }, ShouldNotPanic)
				}
			})
		})
	})

	Convey("Given a truncated copy of each utility statement", t, func() {
		corpus := utilityCorpus()
		Convey("When each prefix is parsed and deparsed", func() {
			unstable := []string{}
			for _, sql := range corpus {
				words := strings.Fields(sql)
				for n := 1; n < len(words); n++ {
					res, err := parseInternal(strings.Join(words[:n], " "))
					if err != nil || len(res.Stmts) != 1 {
						continue
					}
					text := Deparse(res.Stmts[0])
					again, err := parseInternal(text)
					if err != nil || len(again.Stmts) != 1 || Deparse(again.Stmts[0]) != text {
						unstable = append(unstable, text)
					}
				}
			}
			slices.Sort(unstable)
			Convey("Then a statement that parses has a stable text", func() {
				So(slices.Compact(unstable), ShouldBeEmpty)
			})
		})
	})
}

func TestDeparseBody(t *testing.T) {
	Convey("Given code with characters that end a string", t, func() {
		cases := []struct{ code, want string }{
			{"SELECT 1", "DO 'SELECT 1'"},
			{"it's", "DO $$it's$$"},
			{"a'$$'", "DO 'a''$$'''"},
			{"a'$", "DO 'a''$'"},
			{`a\b`, `DO 'a\b'`},
		}
		Convey("When DO is deparsed and parsed", func() {
			Convey("Then the code stays the same", func() {
				for _, c := range cases {
					text := Deparse(&DoStmt{Body: c.code})
					So(text, ShouldEqual, c.want)
					s, err := ParseOne(text)
					So(err, ShouldBeNil)
					So(as[*DoStmt](s).Body, ShouldEqual, c.code)
				}
			})
		})
	})
}

func TestDeparseFieldOfNumber(t *testing.T) {
	Convey("Given a field of a number without parentheses", t, func() {
		s, err := ParseOne("SELECT 0 .a")
		So(err, ShouldBeNil)
		Convey("When it is deparsed", func() {
			text := Deparse(s)
			Convey("Then the number does not take the dot", func() {
				So(text, ShouldEqual, "SELECT 0 .a")
			})
		})
	})
}

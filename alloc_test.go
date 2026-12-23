package pgparse

import (
	"errors"
	"strings"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

func TestCharClass(t *testing.T) {
	Convey("Given the character-class table", t, func() {
		Convey("When each byte is looked up", func() {
			var wrong []int
			for i := range 256 {
				c := byte(i)
				letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x80
				digit := c >= '0' && c <= '9'
				want := 0x40 // set in every entry
				for _, class := range []struct {
					bit int
					in  bool
				}{
					{classSpace, strings.IndexByte(" \t\n\r\f\v", c) >= 0},
					{classStart, letter},
					{classWord, letter || digit || c == '$'},
					{classUpper, c >= 'A' && c <= 'Z'},
					{classDigit, digit},
					{classOp, strings.IndexByte("+-*/<>=~!@#%^&|`?", c) >= 0},
				} {
					if class.in {
						want |= class.bit
					}
				}
				if int(charClass[c]) != want {
					wrong = append(wrong, i)
				}
			}
			Convey("Then it has exactly the classes of that byte", func() {
				So(len(charClass), ShouldEqual, 256)
				So(wrong, ShouldBeEmpty)
			})
		})
	})
}

func TestNodeIsolation(t *testing.T) {
	Convey("Given a parsed query with several lists and names", t, func() {
		const sql = "SELECT f(a, b), t.c, d IN (1, 2) FROM t JOIN u USING (x, y)"
		s, err := ParseOne(sql)
		So(err, ShouldBeNil)
		before := Deparse(s)

		Convey("When a caller appends to every list in the tree", func() {
			extra := &Literal{Kind: LitInt, Val: "9"}
			Walk(s, func(n Node) bool {
				switch x := n.(type) {
				case *ColumnRef:
					_ = append(x.Parts, "zzz")
				case *FuncCall:
					_ = append(x.Args, extra)
				case *InExpr:
					_ = append(x.List, extra)
				case *JoinExpr:
					_ = append(x.Using, "zzz")
				}
				return true
			})
			Convey("Then no other part of the tree changes", func() {
				So(Deparse(s), ShouldEqual, before)
			})
		})

		Convey("When more queries are parsed", func() {
			for range 50 {
				_, err = Parse("INSERT INTO other (p, q) VALUES (7, 'z'), (8, w.k + 1)")
				So(err, ShouldBeNil)
				_, err = Parse("SELECT broken, (1, 2, ")
				So(err, ShouldNotBeNil)
			}
			Convey("Then the first tree does not change", func() {
				So(Deparse(s), ShouldEqual, before)
			})
		})
	})
}

func TestRawFallbackDepth(t *testing.T) {
	Convey("Given a script with more fallback DDL statements than the depth limit", t, func() {
		// The CHECK expression uses syntax the parser does not model, so each
		// statement fails at some depth and falls back to a RawStmt.
		ddl := "CREATE TABLE t (a int CHECK ((a IS OF (int))));\n"
		s := strings.Repeat(ddl, maxNestingDepth+1) + "SELECT 1"
		Convey("When it is parsed", func() {
			res, err := Parse(s)
			Convey("Then the depth limit does not misfire", func() {
				So(err, ShouldBeNil)
				So(len(res.Stmts), ShouldEqual, maxNestingDepth+2)
				So(res.Stmts[0], ShouldHaveSameTypeAs, &RawStmt{})
			})
		})
	})
}

func TestUpperCaseKeywordsDoNotAllocate(t *testing.T) {
	Convey("Given a query with upper-case keywords", t, func() {
		const sql = "SELECT a FROM t WHERE a IS NOT NULL ORDER BY a LIMIT 1"
		Convey("When it is tokenized", func() {
			n := testing.AllocsPerRun(100, func() { _, _ = Tokenize(sql) })
			Convey("Then the token slice is the only allocation", func() {
				So(n, ShouldEqual, 1)
			})
		})
	})
}

func TestSimpleOperands(t *testing.T) {
	Convey("Given operands that the parser can read directly", t, func() {
		// A name in upper case takes the general path, and folds to the same tree.
		operands := []string{"a", "t.a", "t.group", "time", "timestamp", "collation", "operator", "current_user", "within"}
		contexts := []string{
			"%", "%, 1", "(%)", "% + 1", "% = ANY (b)", "% IS NULL", "% x", "% AS x", "%::int", "%[1]", "%.b", "%(1)",
			"% ORDER BY 1", "% COLLATE c", "% AT TIME ZONE 'utc'", "f(%)", "f(% => 1)", "ARRAY[%]", "b[%:%]", "% -> 'k'",
			"% 'text'", "% WITH TIME ZONE '10:00'", "% FOR (b)", "% || b", "- %", "NOT %",
		}
		Convey("When each one is parsed in lower and in upper case", func() {
			var wrong []string
			for _, operand := range operands {
				for _, context := range contexts {
					lower := "SELECT " + strings.ReplaceAll(context, "%", operand)
					upper := "SELECT " + strings.ReplaceAll(context, "%", strings.ToUpper(operand))
					a, errA := ParseOne(lower)
					b, errB := ParseOne(upper)
					if (errA == nil) != (errB == nil) || errA == nil && Deparse(a) != Deparse(b) {
						wrong = append(wrong, lower)
					}
				}
			}
			Convey("Then both give the same tree", func() {
				So(wrong, ShouldBeEmpty)
			})
		})
	})
}

func TestParseAllocations(t *testing.T) {
	Convey("Given the benchmark queries", t, func() {
		// The insert query is not here: a race build inlines less, and makes more
		// allocations for it.
		limits := map[string]float64{"simple": 9, "join": 12, "cte_window": 18, "expr_heavy": 22}
		Convey("When each one is parsed", func() {
			over := map[string]float64{}
			queries := benchQueries()
			for name, limit := range limits {
				sql := queries[name]
				// Parse takes its parser from a pool, which can be empty at any time.
				p := new(parser)
				n := testing.AllocsPerRun(100, func() {
					_, _ = p.parse(sql)
					p.reset()
				})
				if n > limit {
					over[name] = n
				}
			}
			Convey("Then it makes no more allocations than before", func() {
				So(over, ShouldBeEmpty)
			})
		})
	})
}

func TestErrorAfterRawFallback(t *testing.T) {
	Convey("Given a script with a syntax error after DDL that becomes a RawStmt", t, func() {
		const sql = "CREATE TABLE p (id int) PARTITION BY RANGE (id);\nALTER TABLE p OWNER TO x;\nSELECT (1"
		Convey("When it is parsed", func() {
			_, err := Parse(sql)
			Convey("Then the error is a SyntaxError with its position", func() {
				var syntax *SyntaxError
				So(errors.As(err, &syntax), ShouldBeTrue)
				So(syntax.Line, ShouldEqual, 3)
				So(syntax.Col, ShouldEqual, 10)
			})
		})
	})
}

func TestQuoteIdentWords(t *testing.T) {
	Convey("Given names with and without a special meaning", t, func() {
		Convey("When they are quoted", func() {
			var wrong []string
			for _, name := range []string{"a", "a_b", "a1", "_", "select_", "name", "current_users"} {
				if quoteIdent(name) != name {
					wrong = append(wrong, name)
				}
			}
			for _, name := range []string{"", "1a", "A", "a$", "a b", "é", "select", "table", "user", "current_user", "current_date", "localtime"} {
				if quoteIdent(name) != `"`+name+`"` {
					wrong = append(wrong, name)
				}
			}
			Convey("Then only the names that need quotes have them", func() {
				So(wrong, ShouldBeEmpty)
			})
		})
	})
}

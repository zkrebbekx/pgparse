package pgparse

import (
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

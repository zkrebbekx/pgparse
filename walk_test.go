package pgparse

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

func TestWalk(t *testing.T) {
	Convey("Given a query that references several tables and columns", t, func() {
		s, err := ParseOne(`
			SELECT u.id, o.total
			FROM users u
			JOIN orders o ON o.user_id = u.id
			WHERE u.id IN (SELECT id FROM banned)
		`)
		So(err, ShouldBeNil)

		Convey("When walked to collect table names", func() {
			var tables []string
			Walk(s, func(n Node) bool {
				if tn, ok := n.(*TableName); ok {
					tables = append(tables, tn.Name)
				}
				return true
			})
			slices.Sort(tables)
			Convey("Then every table — including in the subquery — is found", func() {
				So(tables, ShouldResemble, []string{"banned", "orders", "users"})
			})
		})

		Convey("When fn returns false at the IN predicate, descent stops there", func() {
			cols := 0
			Walk(s, func(n Node) bool {
				if _, ok := n.(*InExpr); ok {
					return false // skip the IN predicate and its subquery
				}
				if _, ok := n.(*ColumnRef); ok {
					cols++
				}
				return true
			})
			Convey("Then only columns outside the IN predicate are counted", func() {
				// SELECT u.id, o.total + ON o.user_id, u.id — not the WHERE/subquery
				So(cols, ShouldEqual, 4)
			})
		})
	})

	Convey("Given nil input", t, func() {
		Convey("When walked", func() {
			Convey("Then it does not panic", func() {
				So(func() { Walk(nil, func(Node) bool { return true }) }, ShouldNotPanic)
			})
		})
	})
}

func TestDeparseWindowDef(t *testing.T) {
	Convey("Given a query whose function call has a window specification", t, func() {
		s, err := ParseOne("SELECT sum(x) OVER (PARTITION BY a ORDER BY b ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) FROM t")
		So(err, ShouldBeNil)
		Convey("When the WindowDef that Walk finds is deparsed", func() {
			var got []string
			Walk(s, func(n Node) bool {
				if w, ok := n.(*WindowDef); ok {
					got = append(got, Deparse(w))
				}
				return true
			})
			Convey("Then it renders the window specification", func() {
				So(got, ShouldResemble, []string{"(PARTITION BY a ORDER BY b ROWS BETWEEN 1 PRECEDING AND CURRENT ROW)"})
			})
		})
	})
}

// scanNodes returns every node of the tree at n in pre-order. It finds child
// nodes by reflection only, so it sees a field that the typed walk misses.
func scanNodes(n Node) []Node {
	nodes := []Node{n}
	walkScan(reflect.ValueOf(n).Elem(), func(c Node) bool {
		nodes = append(nodes, scanNodes(c)...)
		return false // scanNodes already descended
	})
	return nodes
}

func TestWalkMatchesReflection(t *testing.T) {
	Convey("Given every statement of the bundled corpus", t, func() {
		files, err := filepath.Glob("comparison/testdata/regress/*.sql")
		So(err, ShouldBeNil)
		So(files, ShouldNotBeEmpty)
		var stmts []Stmt
		for _, f := range files {
			raw, err := os.ReadFile(filepath.Clean(f))
			So(err, ShouldBeNil)
			for _, sql := range splitSQL(string(raw)) {
				if res, err := Parse(sql); err == nil {
					stmts = append(stmts, res.Stmts...)
				}
			}
		}
		for _, sql := range utilityCorpus() {
			s, err := ParseOne(sql)
			So(err, ShouldBeNil)
			stmts = append(stmts, s)
		}
		Convey("When each one is walked", func() {
			different := 0
			kinds := map[reflect.Type]bool{}
			for _, s := range stmts {
				var got []Node
				Walk(s, func(n Node) bool {
					got = append(got, n)
					kinds[reflect.TypeOf(n)] = true
					return true
				})
				if !slices.Equal(got, scanNodes(s)) {
					different++
				}
			}
			Convey("Then it visits the nodes that a reflection scan finds, in the same order", func() {
				So(different, ShouldEqual, 0)
				So(len(kinds), ShouldBeGreaterThan, 25)
			})
		})
	})
}

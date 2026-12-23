package pgparse_test

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/zkrebbekx/pgparse"
)

// embeddedRef is a Node from outside the set of types that Walk knows.
type embeddedRef struct {
	pgparse.Node

	Extra pgparse.Expr
}

func TestWalkEmbeddedNode(t *testing.T) {
	Convey("Given a node of a type that embeds a pgparse node", t, func() {
		n := embeddedRef{Node: &pgparse.ColumnRef{Parts: []string{"a"}}, Extra: &pgparse.Star{}}
		Convey("When it is walked", func() {
			count := 0
			pgparse.Walk(n, func(pgparse.Node) bool { count++; return true })
			Convey("Then its fields are found by reflection", func() {
				So(count, ShouldEqual, 3)
			})
		})
	})
}

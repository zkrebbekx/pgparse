package pgparse

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// TestNodeMarkers exercises the no-op interface-marker methods (node/stmt/expr/
// tableExpr) on every AST type. They never run during normal parsing, so
// line-coverage tools would otherwise report them as dead; this keeps the
// coverage figure reflective of the executable code.
func TestNodeMarkers(t *testing.T) {
	Convey("Given one value of every AST type", t, func() {
		stmts := []Stmt{
			&SelectStmt{}, &InsertStmt{}, &UpdateStmt{}, &DeleteStmt{},
			&CreateTableStmt{}, &CreateViewStmt{}, &CreateIndexStmt{}, &DropStmt{},
			&AlterTableStmt{}, &RawStmt{},
		}
		exprs := []Expr{
			&ColumnRef{}, &Star{}, &Literal{}, &Param{}, &BinaryExpr{}, &UnaryExpr{},
			&FuncCall{}, &CaseExpr{}, &CastExpr{}, &InExpr{}, &BetweenExpr{}, &IsExpr{},
			&LikeExpr{}, &SubqueryExpr{}, &ExistsExpr{}, &ParenExpr{}, &SubscriptExpr{},
			&AnyAllExpr{}, &ArrayExpr{}, &IsDistinctExpr{}, &RowExpr{}, &GroupingExpr{},
			&CollateExpr{}, &FieldExpr{}, &PostfixExpr{}, &CurrentOfExpr{},
		}
		tabs := []TableExpr{&TableName{}, &SubqueryTable{}, &JoinExpr{}, &FuncTable{}}
		Convey("When their marker methods are called", func() {
			call := func() {
				for _, s := range stmts {
					s.node()
					s.stmt()
				}
				for _, e := range exprs {
					e.node()
					e.expr()
				}
				for _, te := range tabs {
					te.node()
					te.tableExpr()
				}
				(&WindowDef{}).node()
			}
			Convey("Then none of them panics", func() {
				So(call, ShouldNotPanic)
			})
		})
	})
}

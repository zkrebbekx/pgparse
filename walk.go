package pgparse

import "reflect"

// Walk traverses the AST rooted at n in depth-first, pre-order, calling fn for
// every Node it visits (starting with n itself). If fn returns false, Walk does
// not descend into that node's children; returning true continues into them.
//
// Walk is the idiomatic way to inspect or collect from a parse tree — for
// example, to gather every referenced table:
//
//	var tables []string
//	pgparse.Walk(stmt, func(n pgparse.Node) bool {
//	        if t, ok := n.(*pgparse.TableName); ok {
//	                tables = append(tables, t.Name)
//	        }
//	        return true
//	})
//
// Children are visited in the order of their struct fields.
func Walk(n Node, fn func(Node) bool) {
	if n == nil {
		return
	}
	rv := reflect.ValueOf(n)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return
	}
	if !fn(n) {
		return
	}
	w := walker(fn)
	if w.children(n) {
		return
	}
	// The typed walk covers every node in this package. A type from another
	// package can implement Node when it embeds one of them: scan its value for
	// descendant nodes by reflection, without revisiting n itself.
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	walkScan(rv, fn)
}

// walker visits the children of a node.
type walker func(Node) bool

// children visits the children of n, and reports whether n is a node type of
// this package. It has one case for each type, and exhaustive checks that none
// is missing.
func (w walker) children(n Node) bool { //nolint:funlen // See above.
	switch x := n.(type) {
	case *ColumnRef, *CurrentOfExpr, *Literal, *Param, *Star:
		// These have no children.
	case *BinaryExpr:
		w.exprs(x.Left, x.Right)
	case *UnaryExpr:
		w.exprs(x.Operand)
	case *PostfixExpr:
		w.exprs(x.Operand)
	case *ParenExpr:
		w.exprs(x.Expr)
	case *CastExpr:
		w.exprs(x.Expr)
	case *FuncCall:
		w.exprs(x.Args...)
		w.orders(x.OrderBy)
		w.exprs(x.Filter)
		w.orders(x.WithinGroup)
		w.window(x.Over)
		w.selects(x.Subquery)
	case *CaseExpr:
		w.exprs(x.Operand)
		for i := range x.Whens {
			w.exprs(x.Whens[i].Cond, x.Whens[i].Result)
		}
		w.exprs(x.Else)
	case *SubscriptExpr:
		w.exprs(x.Base, x.Lower, x.Upper)
	case *ArrayExpr:
		w.exprs(x.Elements...)
		w.selects(x.Subquery)
	case *RowExpr:
		w.exprs(x.Elements...)
	case *CollateExpr:
		w.exprs(x.Expr)
	case *FieldExpr:
		w.exprs(x.Expr)
	case *GroupingExpr:
		w.exprs(x.Args...)
	case *InExpr:
		w.exprs(x.Expr)
		w.exprs(x.List...)
		w.selects(x.Subquery)
	case *BetweenExpr:
		w.exprs(x.Expr, x.Low, x.High)
	case *IsExpr:
		w.exprs(x.Expr)
	case *IsDistinctExpr:
		w.exprs(x.Left, x.Right)
	case *LikeExpr:
		w.exprs(x.Expr, x.Pattern, x.Escape)
	case *AnyAllExpr:
		w.exprs(x.Left, x.Right)
	case *SubqueryExpr:
		w.selects(x.Select)
	case *ExistsExpr:
		w.selects(x.Select)
	case *TableName:
		if x.Sample != nil {
			w.exprs(x.Sample.Args...)
			w.exprs(x.Sample.Seed)
		}
	case *JoinExpr:
		w.tables(x.Left, x.Right)
		w.exprs(x.On)
	case *SubqueryTable:
		w.selects(x.Select)
	case *FuncTable:
		w.exprs(x.Func)
		for _, ft := range x.RowsFrom {
			w.tables(ft)
		}
	case *WindowDef:
		w.exprs(x.PartitionBy...)
		w.orders(x.OrderBy)
		w.frame(x.Frame)
	case *SelectStmt:
		w.selectStmt(x)
	case *InsertStmt:
		w.insertStmt(x)
	case *UpdateStmt:
		w.ctes(x.With)
		w.names(x.Table)
		w.assignments(x.Set)
		w.tables(x.From...)
		w.exprs(x.Where)
		w.items(x.Returning)
	case *DeleteStmt:
		w.ctes(x.With)
		w.names(x.Table)
		w.tables(x.Using...)
		w.exprs(x.Where)
		w.items(x.Returning)
	case *RawStmt:
		// A raw statement keeps its text only.
	case *CreateTableStmt:
		w.names(x.Table)
		for i := range x.Columns {
			w.column(&x.Columns[i])
		}
		for i := range x.Constraints {
			w.constraint(&x.Constraints[i])
		}
	case *CreateViewStmt:
		w.names(x.Name)
		w.selects(x.Select)
	case *CreateIndexStmt:
		w.names(x.Table)
		for i := range x.Columns {
			w.exprs(x.Columns[i].Expr)
		}
		w.exprs(x.Where)
	case *DropStmt:
		w.names(x.Names...)
	case *AlterTableStmt:
		w.names(x.Table)
		for i := range x.Actions {
			a := &x.Actions[i]
			w.column(&a.Column)
			w.constraint(a.Constraint)
			w.exprs(a.Default)
		}
	default:
		return false
	}
	return true
}

func (w walker) selectStmt(s *SelectStmt) {
	w.ctes(s.With)
	w.exprs(s.DistinctOn...)
	w.items(s.Columns)
	w.tables(s.From...)
	w.exprs(s.Where)
	w.exprs(s.GroupBy...)
	w.exprs(s.Having)
	for _, d := range s.Window {
		w.window(d)
	}
	w.orders(s.OrderBy)
	w.exprs(s.Limit, s.Offset)
	w.selects(s.Left, s.Right)
	w.rows(s.Values)
	w.names(s.Into)
}

func (w walker) insertStmt(s *InsertStmt) {
	w.ctes(s.With)
	w.names(s.Table)
	w.rows(s.Rows)
	w.selects(s.Select)
	if oc := s.OnConflict; oc != nil {
		w.exprs(oc.IndexWhere)
		w.assignments(oc.DoUpdate)
		w.exprs(oc.UpdateWhere)
	}
	w.items(s.Returning)
}

func (w walker) frame(f *WindowFrame) {
	if f == nil {
		return
	}
	w.exprs(f.Start.Offset)
	if f.End != nil {
		w.exprs(f.End.Offset)
	}
}

func (w walker) column(c *ColumnDef) {
	for i := range c.Constraints {
		cc := &c.Constraints[i]
		w.exprs(cc.Default, cc.Check)
		w.names(cc.RefTable)
	}
}

func (w walker) constraint(c *TableConstraint) {
	if c != nil {
		w.exprs(c.Check)
		w.names(c.RefTable)
	}
}

func (w walker) exprs(list ...Expr) {
	for _, e := range list {
		if e != nil {
			Walk(e, w)
		}
	}
}

func (w walker) tables(list ...TableExpr) {
	for _, t := range list {
		if t != nil {
			Walk(t, w)
		}
	}
}

func (w walker) names(list ...*TableName) {
	for _, t := range list {
		if t != nil {
			Walk(t, w)
		}
	}
}

func (w walker) selects(list ...*SelectStmt) {
	for _, s := range list {
		if s != nil {
			Walk(s, w)
		}
	}
}

func (w walker) window(d *WindowDef) {
	if d != nil {
		Walk(d, w)
	}
}

func (w walker) ctes(list []*CTE) {
	for _, c := range list {
		if c != nil && c.Stmt != nil {
			Walk(c.Stmt, w)
		}
	}
}

func (w walker) items(list []SelectItem) {
	for i := range list {
		w.exprs(list[i].Expr)
	}
}

func (w walker) orders(list []OrderItem) {
	for i := range list {
		w.exprs(list[i].Expr)
	}
}

func (w walker) rows(rows [][]Expr) {
	for _, row := range rows {
		w.exprs(row...)
	}
}

func (w walker) assignments(list []Assignment) {
	for i := range list {
		a := &list[i]
		w.exprs(a.Target, a.Value)
		w.exprs(a.Values...)
	}
}

// asNode returns v as a Node if it concretely implements Node and is non-nil.
func asNode(v reflect.Value) (Node, bool) {
	if !v.IsValid() || !v.CanInterface() || !v.Type().Implements(reflect.TypeFor[Node]()) {
		return nil, false
	}
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, false
	}
	nd, ok := reflect.TypeAssert[Node](v)
	return nd, ok && nd != nil
}

// walkScan descends through a value looking for child nodes, calling Walk on
// each one it finds (which invokes fn and recurses).
func walkScan(v reflect.Value, fn func(Node) bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		if nd, ok := asNode(v); ok {
			Walk(nd, fn)
			return
		}
		walkScan(v.Elem(), fn)
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		iv := v.Elem()
		if nd, ok := asNode(iv); ok {
			Walk(nd, fn)
			return
		}
		walkScan(iv, fn)
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			if t.Field(i).PkgPath != "" { // unexported
				continue
			}
			walkScan(v.Field(i), fn)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			walkScan(v.Index(i), fn)
		}
	}
}

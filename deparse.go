package pgparse

import (
	"strconv"
	"strings"
	"sync"
)

// Deparse renders an AST node back to SQL text. It is deterministic and its
// output re-parses to an equivalent tree, which makes it useful both as a
// formatting utility and as a round-trip test oracle.
//
// Explicit grouping is preserved through ParenExpr nodes, so binary and unary
// expressions are emitted without adding parentheses; this keeps Deparse
// idempotent (deparse∘parse∘deparse == deparse∘parse).
//
// Deparse assumes an acyclic tree, as produced by Parse; it does not guard
// against cycles in a hand-constructed AST.
func Deparse(n Node) string {
	d, ok := deparserPool.Get().(*deparser)
	if !ok {
		d = new(deparser)
	}
	d.node(n)
	out := string(d.b)
	if cap(d.b) <= maxPooledText {
		d.b = d.b[:0]
		deparserPool.Put(d)
	}
	return out
}

// deparserPool recycles output buffers, so that the only allocation of a
// Deparse call is its result.
//
// A pool is shared by design: one per call would never reuse a buffer.
var deparserPool = sync.Pool{New: func() any { //nolint:gochecknoglobals // See above.
	return new(deparser)
}}

// maxPooledText is the largest output buffer, in bytes, that goes back to the
// pool.
const maxPooledText = 1 << 16

type deparser struct{ b []byte }

func (d *deparser) ws(s string) { d.b = append(d.b, s...) }

func (d *deparser) char(c byte) { d.b = append(d.b, c) }

func (d *deparser) node(n Node) {
	switch x := n.(type) {
	case *SelectStmt:
		d.selectStmt(x)
	case *InsertStmt:
		d.insert(x)
	case *UpdateStmt:
		d.update(x)
	case *DeleteStmt:
		d.del(x)
	case utilityStmt:
		x.deparse(d)
	case *RawStmt:
		d.ws(x.SQL)
	case *WindowDef:
		d.windowSpec(x)
	case Expr:
		d.expr(x)
	case TableExpr:
		d.table(x)
	}
}

// ---------------------------------------------------------------------------
// Statements
// ---------------------------------------------------------------------------

func (d *deparser) with(ctes []*CTE) {
	if len(ctes) == 0 {
		return
	}
	d.ws("WITH ")
	if ctes[0].Recursive {
		d.ws("RECURSIVE ")
	}
	for i, c := range ctes {
		if i > 0 {
			d.ws(", ")
		}
		d.ws(quoteIdent(c.Name))
		if len(c.Columns) > 0 {
			d.ws(" (")
			d.identList(c.Columns)
			d.char(')')
		}
		d.ws(" AS ")
		if c.Materialized != "" {
			d.ws(c.Materialized)
			d.char(' ')
		}
		d.char('(')
		d.node(c.Stmt)
		d.char(')')
		if c.Aux != "" {
			d.char(' ')
			d.ws(c.Aux)
		}
	}
	d.char(' ')
}

func (d *deparser) selectStmt(s *SelectStmt) {
	d.with(s.With)
	switch {
	case s.Values != nil:
		d.values(s.Values)
	case s.SetOp != SetOpNone:
		d.setOp(s)
	default:
		d.selectCore(s)
	}
	d.tail(s)
}

// values renders VALUES (row), (row), ...
func (d *deparser) values(rows [][]Expr) {
	d.ws("VALUES ")
	for i, row := range rows {
		if i > 0 {
			d.ws(", ")
		}
		d.char('(')
		d.exprList(row)
		d.char(')')
	}
}

// setOp renders left UNION|INTERSECT|EXCEPT [ALL] right.
func (d *deparser) setOp(s *SelectStmt) {
	d.setOperand(s.Left)
	switch s.SetOp {
	case SetOpNone:
		// selectStmt sends a select without a set operation to selectCore.
	case SetOpUnion:
		d.ws(" UNION ")
	case SetOpIntersect:
		d.ws(" INTERSECT ")
	case SetOpExcept:
		d.ws(" EXCEPT ")
	}
	if s.SetAll {
		d.ws("ALL ")
	}
	d.setOperand(s.Right)
}

// selectCore renders SELECT ... up to and including the WINDOW clause.
func (d *deparser) selectCore(s *SelectStmt) {
	d.ws("SELECT")
	if s.Distinct {
		d.ws(" DISTINCT")
		if len(s.DistinctOn) > 0 {
			d.ws(" ON (")
			d.exprList(s.DistinctOn)
			d.char(')')
		}
	}
	if len(s.Columns) > 0 {
		d.char(' ')
	}
	d.selectItems(s.Columns)
	if s.Into != nil {
		d.ws(" INTO ")
		switch s.IntoKind {
		case IntoPermanent:
		case IntoTemporary:
			d.ws("TEMPORARY ")
		case IntoUnlogged:
			d.ws("UNLOGGED ")
		}
		d.tableName(s.Into)
	}
	d.tableList(sqlFromClause, s.From)
	d.clause(" WHERE ", s.Where)
	if len(s.GroupBy) > 0 {
		d.ws(" GROUP BY ")
		if s.GroupDistinct {
			d.ws("DISTINCT ")
		}
		d.exprList(s.GroupBy)
	}
	d.clause(" HAVING ", s.Having)
	if len(s.Window) > 0 {
		d.ws(" WINDOW ")
		for i, w := range s.Window {
			if i > 0 {
				d.ws(", ")
			}
			d.ws(quoteIdent(w.Name))
			d.ws(" AS ")
			d.windowSpec(w)
		}
	}
}

// tableList renders keyword and the tables, or nothing when there are none.
func (d *deparser) tableList(keyword string, tables []TableExpr) {
	for i, t := range tables {
		if i > 0 {
			keyword = ", "
		}
		d.ws(keyword)
		d.table(t)
	}
}

// clause renders keyword and e, or nothing when e is nil.
func (d *deparser) clause(keyword string, e Expr) {
	if e != nil {
		d.ws(keyword)
		d.expr(e)
	}
}

// setOperand renders one operand of a set operation, wrapping it in parentheses
// when it is itself a set operation, has a WITH clause or carries a trailing
// ORDER BY/LIMIT/OFFSET/FOR UPDATE.
// Without this, the flat output would re-parse to a differently-grouped tree
// (set-operator precedence and left-associativity would regroup the operands).
func (d *deparser) setOperand(s *SelectStmt) {
	if s.SetOp != SetOpNone || len(s.With) > 0 || len(s.OrderBy) > 0 || s.Limit != nil || s.Offset != nil || len(s.Locking) > 0 {
		d.char('(')
		d.selectStmt(s)
		d.char(')')
		return
	}
	d.selectStmt(s)
}

func (d *deparser) tail(s *SelectStmt) {
	if len(s.OrderBy) > 0 {
		d.ws(" ORDER BY ")
		d.orderList(s.OrderBy)
	}
	if !s.WithTies {
		d.clause(" LIMIT ", s.Limit)
	}
	d.clause(" OFFSET ", s.Offset)
	if s.WithTies && s.Limit != nil {
		d.ws(" FETCH FIRST ")
		// The count is a constant, or an expression in parentheses.
		if _, ok := s.Limit.(*Literal); ok {
			d.expr(s.Limit)
		} else {
			d.char('(')
			d.expr(unparen(s.Limit))
			d.char(')')
		}
		d.ws(" ROWS WITH TIES")
	}
	for _, lc := range s.Locking {
		d.ws(" FOR ")
		d.ws(lc.Strength)
		if len(lc.Of) > 0 {
			d.ws(" OF ")
			d.identList(lc.Of)
		}
		if lc.Wait != "" {
			d.char(' ')
			d.ws(lc.Wait)
		}
	}
}

// unparen returns e without its outer parentheses.
func unparen(e Expr) Expr {
	for {
		x, ok := e.(*ParenExpr)
		if !ok {
			return e
		}
		e = x.Expr
	}
}

// returning renders the RETURNING clause of a data-modifying statement.
func (d *deparser) returning(items []SelectItem, names ReturningAliases) {
	if len(items) == 0 {
		return
	}
	d.ws(" RETURNING ")
	switch {
	case names.Old != "" && names.New != "":
		d.ws("WITH (OLD AS " + quoteIdent(names.Old) + ", NEW AS " + quoteIdent(names.New) + ") ")
	case names.Old != "":
		d.ws("WITH (OLD AS " + quoteIdent(names.Old) + ") ")
	case names.New != "":
		d.ws("WITH (NEW AS " + quoteIdent(names.New) + ") ")
	}
	d.selectItems(items)
}

// target renders the target table of a data-modifying statement.
func (d *deparser) target(t *TableName) {
	if t.Only {
		d.ws("ONLY ")
	}
	d.tableName(t)
	d.alias(t.Alias, nil)
}

func (d *deparser) selectItems(items []SelectItem) {
	for i, it := range items {
		if i > 0 {
			d.ws(", ")
		}
		if it.Star && it.Expr == nil {
			d.char('*')
		} else {
			d.expr(it.Expr)
		}
		if it.Alias != "" {
			d.ws(" AS ")
			d.ws(quoteIdent(it.Alias))
		}
	}
}

func (d *deparser) insert(s *InsertStmt) {
	d.with(s.With)
	d.ws("INSERT INTO ")
	d.target(s.Table)
	if len(s.Columns) > 0 {
		d.ws(" (")
		d.targetList(s.Columns)
		d.char(')')
	}
	if s.Overriding != "" {
		d.ws(" OVERRIDING ")
		d.ws(s.Overriding)
		d.ws(" VALUE")
	}
	switch {
	case s.DefaultValues:
		d.ws(" DEFAULT VALUES")
	case s.Select != nil:
		d.char(' ')
		d.selectStmt(s.Select)
	case len(s.Rows) > 0:
		d.ws(" VALUES ")
		for i, row := range s.Rows {
			if i > 0 {
				d.ws(", ")
			}
			d.char('(')
			d.exprList(row)
			d.char(')')
		}
	}
	if s.OnConflict != nil {
		d.onConflict(s.OnConflict)
	}
	d.returning(s.Returning, s.ReturningAliases)
}

func (d *deparser) onConflict(oc *OnConflict) {
	d.ws(" ON CONFLICT")
	if oc.Constraint != "" {
		d.ws(" ON CONSTRAINT ")
		d.ws(quoteIdent(oc.Constraint))
	} else if len(oc.Targets) > 0 {
		d.ws(" (")
		d.targetList(oc.Targets)
		d.char(')')
		if oc.IndexWhere != nil {
			d.ws(" WHERE ")
			d.expr(oc.IndexWhere)
		}
	}
	if oc.DoNothing {
		d.ws(" DO NOTHING")
		return
	}
	d.ws(" DO UPDATE SET ")
	d.assignments(oc.DoUpdate)
	if oc.UpdateWhere != nil {
		d.ws(" WHERE ")
		d.expr(oc.UpdateWhere)
	}
}

func (d *deparser) update(s *UpdateStmt) {
	d.with(s.With)
	d.ws("UPDATE ")
	d.target(s.Table)
	d.ws(" SET ")
	d.assignments(s.Set)
	d.tableList(sqlFromClause, s.From)
	if s.Where != nil {
		d.ws(" WHERE ")
		d.expr(s.Where)
	}
	d.returning(s.Returning, s.ReturningAliases)
}

func (d *deparser) del(s *DeleteStmt) {
	d.with(s.With)
	d.ws("DELETE FROM ")
	d.target(s.Table)
	d.tableList(" USING ", s.Using)
	if s.Where != nil {
		d.ws(" WHERE ")
		d.expr(s.Where)
	}
	d.returning(s.Returning, s.ReturningAliases)
}

func (d *deparser) assignments(as []Assignment) {
	for i, a := range as {
		if i > 0 {
			d.ws(", ")
		}
		if len(a.Columns)+len(a.Targets) > 0 {
			d.char('(')
			d.identList(a.Columns)
			d.exprList(a.Targets)
			d.ws(") = ")
			if len(a.Values) > 0 {
				d.char('(')
				d.exprList(a.Values)
				d.char(')')
			} else if a.Value != nil {
				d.expr(a.Value)
			}
			continue
		}
		if a.Target != nil {
			d.expr(a.Target)
		} else {
			d.ws(quoteIdent(a.Column))
		}
		d.ws(" = ")
		d.expr(a.Value)
	}
}

// ---------------------------------------------------------------------------
// FROM
// ---------------------------------------------------------------------------

func (d *deparser) table(t TableExpr) {
	switch x := t.(type) {
	case *TableName:
		if x.Only {
			d.ws("ONLY ")
		}
		d.tableName(x)
		d.alias(x.Alias, x.ColumnAliases)
		if x.Sample != nil {
			d.sample(x.Sample)
		}
	case *SubqueryTable:
		if x.Lateral {
			d.ws("LATERAL ")
		}
		d.char('(')
		d.selectStmt(x.Select)
		d.char(')')
		d.alias(x.Alias, x.Columns)
	case *JoinExpr:
		d.join(x)
	case *FuncTable:
		d.funcTable(x)
	}
}

// sample renders a TABLESAMPLE clause.
func (d *deparser) sample(ts *TableSample) {
	d.ws(" TABLESAMPLE ")
	if ts.Schema != "" {
		d.ws(quoteIdent(ts.Schema))
		d.char('.')
	}
	d.ws(quoteIdent(ts.Method))
	d.ws(" (")
	d.exprList(ts.Args)
	d.char(')')
	if ts.Seed != nil {
		d.ws(" REPEATABLE (")
		d.expr(ts.Seed)
		d.char(')')
	}
}

// rowsFrom renders ROWS FROM (f() [AS (defs)], ...).
func (d *deparser) rowsFrom(list []*FuncTable) {
	d.ws("ROWS FROM (")
	for i, ft := range list {
		if i > 0 {
			d.ws(", ")
		}
		d.expr(ft.Func)
		if ft.ColumnsText != "" {
			d.ws(" AS ")
			d.ws(ft.ColumnsText)
		}
	}
	d.char(')')
}

// funcTable renders a set-returning function as a FROM item.
func (d *deparser) funcTable(x *FuncTable) {
	if x.Lateral {
		d.ws("LATERAL ")
	}
	if len(x.RowsFrom) > 0 {
		d.rowsFrom(x.RowsFrom)
	} else {
		d.expr(x.Func)
	}
	if x.Ordinality {
		d.ws(" WITH ORDINALITY")
	}
	if x.Alias == "" && x.ColumnsText == "" && len(x.Columns) == 0 {
		return
	}
	d.ws(" AS ")
	if x.Alias != "" {
		d.ws(quoteIdent(x.Alias))
	}
	switch {
	case x.ColumnsText != "":
		d.ws(x.ColumnsText) // verbatim, preserves column types
	case len(x.Columns) > 0:
		d.char('(')
		d.identList(x.Columns)
		d.char(')')
	}
}

// alias renders " AS alias [(cols)]", or nothing when alias is empty.
func (d *deparser) alias(alias string, cols []string) {
	if alias == "" {
		return
	}
	d.ws(" AS ")
	d.ws(quoteIdent(alias))
	if len(cols) > 0 {
		d.ws(" (")
		d.identList(cols)
		d.char(')')
	}
}

// join renders a join, in parentheses when it has Paren.
func (d *deparser) join(j *JoinExpr) {
	if !j.Paren {
		d.joinBody(j, j.Alias)
		return
	}
	d.char('(')
	d.joinBody(j, j.UsingAlias)
	d.char(')')
	d.alias(j.Alias, j.Columns)
}

// joinRight renders the right side of the join j. A join there needs
// parentheses when j has no condition to end it.
func (d *deparser) joinRight(j *JoinExpr) {
	r, ok := j.Right.(*JoinExpr)
	if ok && !r.Paren && (j.Kind == JoinCross || j.Natural) {
		d.char('(')
		d.join(r)
		d.char(')')
		return
	}
	d.table(j.Right)
}

// joinBody renders left JOIN right and the condition of the join, with the alias
// of its USING clause.
func (d *deparser) joinBody(j *JoinExpr, alias string) {
	d.table(j.Left)
	if j.Natural {
		d.ws(" NATURAL")
	}
	switch j.Kind {
	case JoinInner:
		d.ws(" JOIN ")
	case JoinLeft:
		d.ws(" LEFT JOIN ")
	case JoinRight:
		d.ws(" RIGHT JOIN ")
	case JoinFull:
		d.ws(" FULL JOIN ")
	case JoinCross:
		d.ws(" CROSS JOIN ")
	}
	d.joinRight(j)
	if j.On != nil {
		d.ws(" ON ")
		d.expr(j.On)
	}
	if len(j.Using) > 0 {
		d.ws(" USING (")
		d.identList(j.Using)
		d.char(')')
	}
	d.alias(alias, nil)
}

func (d *deparser) tableName(t *TableName) {
	if t.Catalog != "" {
		d.ws(quoteIdent(t.Catalog))
		d.char('.')
	}
	if t.Schema != "" {
		d.ws(quoteIdent(t.Schema))
		d.char('.')
	}
	d.ws(quoteIdent(t.Name))
}

// ---------------------------------------------------------------------------
// Expressions
// ---------------------------------------------------------------------------

// expr renders e. It has one case for each Expr type, and exhaustive checks
// that none is missing.
func (d *deparser) expr(e Expr) { //nolint:funlen // See above.
	switch x := e.(type) {
	case *ColumnRef:
		d.columnRef(x)
	case *Star:
		d.char('*')
	case *Literal:
		d.literal(x)
	case *Param:
		d.char('$')
		d.ws(strconv.Itoa(x.Num))
	case *BinaryExpr:
		d.expr(x.Left)
		d.char(' ')
		d.ws(x.Op)
		d.char(' ')
		d.expr(x.Right)
	case *UnaryExpr:
		d.unary(x)
	case *PostfixExpr:
		d.expr(x.Operand)
		d.char(' ')
		d.ws(x.Op)
	case *CurrentOfExpr:
		d.ws("CURRENT OF ")
		d.ws(quoteIdent(x.Cursor))
	case *FuncCall:
		d.funcCall(x)
	case *CaseExpr:
		d.caseExpr(x)
	case *CastExpr:
		d.cast(x)
	case *InExpr:
		d.in(x)
	case *BetweenExpr:
		d.expr(x.Expr)
		if x.Not {
			d.ws(" NOT")
		}
		d.ws(" BETWEEN ")
		if x.Symmetric {
			d.ws("SYMMETRIC ")
		}
		d.expr(x.Low)
		d.ws(" AND ")
		d.expr(x.High)
	case *IsExpr:
		d.is(x)
	case *LikeExpr:
		d.like(x)
	case *SubqueryExpr:
		d.subquery("(", x.Select)
	case *ExistsExpr:
		if x.Not {
			d.ws("NOT ")
		}
		d.subquery("EXISTS (", x.Select)
	case *ParenExpr:
		d.char('(')
		d.expr(x.Expr)
		d.char(')')
	case *SubscriptExpr:
		d.subscript(x)
	case *AnyAllExpr:
		d.anyAll(x)
	case *ArrayExpr:
		d.array(x)
	case *IsDistinctExpr:
		d.expr(x.Left)
		if x.Not {
			d.ws(" IS NOT DISTINCT FROM ")
		} else {
			d.ws(" IS DISTINCT FROM ")
		}
		d.expr(x.Right)
	case *RowExpr:
		if x.Explicit {
			d.ws("ROW")
		}
		d.char('(')
		d.exprList(x.Elements)
		d.char(')')
	case *GroupingExpr:
		d.ws(x.Kind)
		d.ws(" (")
		d.exprList(x.Args)
		d.char(')')
	case *CollateExpr:
		d.expr(x.Expr)
		d.ws(" COLLATE ")
		d.ws(x.Collation)
	case *FieldExpr:
		d.expr(x.Expr)
		if _, ok := x.Expr.(*Literal); ok {
			d.char(' ') // 0 .a, because 0.a is the number 0. and the alias a.
		}
		d.char('.')
		d.ident(x.Field)
	}
}

// cast renders CAST(expr AS type). A typed literal keeps its form when the cast
// would shorten the text: bit '101' is not CAST('101' AS bit).
func (d *deparser) cast(x *CastExpr) {
	if x.Prefix && fixedLength(x.Type) {
		d.ws(x.Type)
		d.char(' ')
		d.expr(x.Expr)
		return
	}
	d.ws("CAST(")
	d.expr(x.Expr)
	d.ws(" AS ")
	d.ws(x.Type)
	d.char(')')
}

// ident renders an identifier part, or a bare * for a whole-row reference.
func (d *deparser) ident(p string) {
	if p == "*" {
		d.char('*')
	} else {
		d.ws(quoteIdent(p))
	}
}

// subquery renders open, the select, and ")".
func (d *deparser) subquery(open string, s *SelectStmt) {
	d.ws(open)
	d.selectStmt(s)
	d.char(')')
}

func (d *deparser) columnRef(x *ColumnRef) {
	if len(x.Parts) == 1 {
		name := x.Parts[0]
		text := quoteIdent(name)
		if name == "*" || (len(text) != len(name) && !x.Quoted && valueFunc(name)) {
			text = name // The function user, not the column "user".
		}
		d.ws(text)
		return
	}
	for i, p := range x.Parts {
		if i > 0 {
			d.char('.')
		}
		d.ident(p)
	}
}

func (d *deparser) unary(x *UnaryExpr) {
	d.ws(x.Op)
	// A word operator (NOT) needs a space. So does a symbolic prefix operator
	// before an operand that itself begins with an operator character: ~ ~ x
	// would otherwise emit ~~x (one operator token), - -x would emit --x (a
	// line comment), and -* would emit -* (one operator). All three fail to
	// re-parse.
	if isWordOp(x.Op) || startsWithOpChar(x.Operand) {
		d.char(' ')
	}
	d.expr(x.Operand)
}

func (d *deparser) in(x *InExpr) {
	d.expr(x.Expr)
	if x.Not {
		d.ws(" NOT")
	}
	d.ws(" IN (")
	if x.Subquery != nil {
		d.selectStmt(x.Subquery)
	} else {
		d.exprList(x.List)
	}
	d.char(')')
}

func (d *deparser) is(x *IsExpr) {
	d.expr(x.Expr)
	d.ws(" IS ")
	if x.Not {
		d.ws("NOT ")
	}
	switch x.Kind {
	case LitNull:
		d.ws("NULL")
	case LitBool:
		if x.Bool {
			d.ws("TRUE")
		} else {
			d.ws("FALSE")
		}
	case LitInt, LitFloat, LitString, LitDefault:
		// The parser builds IS only with NULL, TRUE or FALSE.
	}
}

func (d *deparser) like(x *LikeExpr) {
	d.expr(x.Expr)
	if x.Not {
		d.ws(" NOT")
	}
	switch {
	case x.ILike:
		d.ws(" ILIKE ")
	case x.Similar:
		d.ws(" SIMILAR TO ")
	default:
		d.ws(" LIKE ")
	}
	d.expr(x.Pattern)
	d.clause(" ESCAPE ", x.Escape)
}

func (d *deparser) subscript(x *SubscriptExpr) {
	d.expr(x.Base)
	d.char('[')
	if x.Lower != nil {
		d.expr(x.Lower)
	}
	if x.Slice {
		d.char(':')
		if x.Upper != nil {
			d.expr(x.Upper)
		}
	}
	d.char(']')
}

func (d *deparser) anyAll(x *AnyAllExpr) {
	d.expr(x.Left)
	d.char(' ')
	d.ws(x.Op)
	if x.Any {
		d.ws(" ANY (")
	} else {
		d.ws(" ALL (")
	}
	if sq, ok := x.Right.(*SubqueryExpr); ok {
		d.selectStmt(sq.Select)
	} else {
		d.expr(x.Right)
	}
	d.char(')')
}

func (d *deparser) array(x *ArrayExpr) {
	if x.Subquery != nil {
		d.subquery("ARRAY(", x.Subquery)
		return
	}
	d.ws("ARRAY[")
	d.exprList(x.Elements)
	d.char(']')
}

func (d *deparser) literal(l *Literal) {
	switch l.Kind {
	case LitNull:
		d.ws("NULL")
	case LitBool, LitInt, LitFloat:
		d.ws(l.Val)
	case LitDefault:
		d.ws("DEFAULT")
	case LitString:
		d.writeString(l)
	}
}

func (d *deparser) funcCall(f *FuncCall) {
	if f.Schema != "" {
		d.ws(quoteIdent(f.Schema))
		d.char('.')
	}
	d.funcName(f)
	d.char('(')
	if f.Schema == "" && !f.Quoted && f.Keywords == nil && defaultKeywords(f) != nil {
		// A call that the parser did not build.
		c := *f
		c.Keywords = defaultKeywords(f)
		f = &c
	}
	switch {
	case f.Star:
		d.char('*')
	case f.Keywords != nil || f.Subquery != nil:
		d.keywordArgs(f)
	default:
		d.callArgs(f)
	}
	d.char(')')
	if len(f.WithinGroup) > 0 {
		d.ws(" WITHIN GROUP (ORDER BY ")
		d.orderList(f.WithinGroup)
		d.char(')')
	}
	if f.Filter != nil {
		d.ws(" FILTER (WHERE ")
		d.expr(f.Filter)
		d.char(')')
	}
	if f.Over != nil {
		d.over(f.Over)
	}
}

// funcName renders the name of f. The name of an SQL function with its own
// syntax has quotes only when the source had them.
func (d *deparser) funcName(f *FuncCall) {
	switch {
	case f.Quoted:
		d.ws(`"` + f.Name + `"`)
	case f.Schema == "" && (syntaxFunc(f.Name) || valueFunc(f.Name)):
		d.ws(f.Name)
	default:
		d.ws(quoteIdent(f.Name))
	}
}

// callArgs renders the arguments of an ordinary call.
func (d *deparser) callArgs(f *FuncCall) {
	if f.Distinct {
		d.ws("DISTINCT ")
	}
	for i, e := range f.Args {
		if i > 0 {
			d.ws(", ")
		}
		if f.Variadic && i == len(f.Args)-1 {
			d.ws("VARIADIC ")
		}
		d.expr(e)
	}
	d.callOrder(f)
}

// callOrder renders the ORDER BY in the arguments of an aggregate.
func (d *deparser) callOrder(f *FuncCall) {
	if len(f.OrderBy) > 0 {
		d.ws(" ORDER BY ")
		d.orderList(f.OrderBy)
	}
}

func (d *deparser) over(w *WindowDef) {
	d.ws(" OVER ")
	// A bare reference to a named window: OVER w (no partition/order/frame).
	if w.Ref != "" && len(w.PartitionBy) == 0 && len(w.OrderBy) == 0 && w.Frame == nil {
		d.ws(quoteIdent(w.Ref))
		return
	}
	d.windowSpec(w)
}

// windowSpec renders the "(...)" body of a window definition.
func (d *deparser) windowSpec(w *WindowDef) {
	d.char('(')
	sp := false
	if w.Ref != "" {
		d.ws(quoteIdent(w.Ref))
		sp = true
	}
	if len(w.PartitionBy) > 0 {
		if sp {
			d.char(' ')
		}
		d.ws("PARTITION BY ")
		d.exprList(w.PartitionBy)
		sp = true
	}
	if len(w.OrderBy) > 0 {
		if sp {
			d.char(' ')
		}
		d.ws("ORDER BY ")
		d.orderList(w.OrderBy)
		sp = true
	}
	if w.Frame != nil {
		if sp {
			d.char(' ')
		}
		d.frame(w.Frame)
	}
	d.char(')')
}

func (d *deparser) frame(f *WindowFrame) {
	d.ws(f.Mode)
	d.char(' ')
	if f.End != nil {
		d.ws("BETWEEN ")
		d.frameBound(f.Start)
		d.ws(" AND ")
		d.frameBound(*f.End)
	} else {
		d.frameBound(f.Start)
	}
	if f.Exclude != "" {
		d.char(' ')
		d.ws(f.Exclude)
	}
}

func (d *deparser) frameBound(b FrameBound) {
	switch b.Kind {
	case FrameUnboundedPreceding:
		d.ws("UNBOUNDED PRECEDING")
	case FramePreceding:
		d.expr(b.Offset)
		d.ws(" PRECEDING")
	case FrameCurrentRow:
		d.ws("CURRENT ROW")
	case FrameFollowing:
		d.expr(b.Offset)
		d.ws(" FOLLOWING")
	case FrameUnboundedFollowing:
		d.ws("UNBOUNDED FOLLOWING")
	}
}

func (d *deparser) caseExpr(c *CaseExpr) {
	d.ws("CASE")
	if c.Operand != nil {
		d.char(' ')
		d.expr(c.Operand)
	}
	for _, w := range c.Whens {
		d.ws(" WHEN ")
		d.expr(w.Cond)
		d.ws(" THEN ")
		d.expr(w.Result)
	}
	if c.Else != nil {
		d.ws(" ELSE ")
		d.expr(c.Else)
	}
	d.ws(" END")
}

func (d *deparser) exprList(es []Expr) {
	for i, e := range es {
		if i > 0 {
			d.ws(", ")
		}
		d.expr(e)
	}
}

func (d *deparser) orderList(os []OrderItem) {
	for i, o := range os {
		if i > 0 {
			d.ws(", ")
		}
		d.expr(o.Expr)
		if o.UsingOp != "" {
			d.ws(" USING ")
			d.ws(o.UsingOp)
		} else if o.Desc {
			d.ws(" DESC")
		}
		if o.NullsSet {
			if o.NullsFirst {
				d.ws(" NULLS FIRST")
			} else {
				d.ws(" NULLS LAST")
			}
		}
	}
}

func (d *deparser) identList(names []string) {
	for i, n := range names {
		if i > 0 {
			d.ws(", ")
		}
		d.ws(quoteIdent(n))
	}
}

// targetList renders INSERT/ON CONFLICT targets. The targets are stored as
// already-rendered SQL (the deparse of each parsed target expression), so they
// are emitted verbatim — re-quoting here would double-quote identifiers.
func (d *deparser) targetList(names []string) {
	for i, n := range names {
		if i > 0 {
			d.ws(", ")
		}
		d.ws(n)
	}
}

// startsWithOpChar reports whether e deparses to text that begins with an
// operator character, which would merge with a preceding symbolic prefix
// operator into a single token. Only a symbolic unary operand or a bare star can
// do so; every other expression begins with an identifier, literal, quote, or
// '('. It follows the leftmost-emitted child, which is rendered first.
func startsWithOpChar(e Expr) bool {
	for e != nil {
		if u, ok := e.(*UnaryExpr); ok {
			return !isWordOp(u.Op)
		}
		if _, ok := e.(*Star); ok {
			return true
		}
		e = leftmost(e)
	}
	return false
}

// leftmost returns the operand that starts the text of e, or nil when e starts
// with a token of its own.
func leftmost(e Expr) Expr {
	switch x := e.(type) {
	case *SubscriptExpr:
		return x.Base
	case *FieldExpr:
		return x.Expr
	case *CollateExpr:
		return x.Expr
	case *PostfixExpr:
		return x.Operand
	case *BinaryExpr:
		return x.Left
	case *AnyAllExpr:
		return x.Left
	case *IsDistinctExpr:
		return x.Left
	case *InExpr:
		return x.Expr
	case *BetweenExpr:
		return x.Expr
	case *IsExpr:
		return x.Expr
	case *LikeExpr:
		return x.Expr
	case *ColumnRef, *Literal, *Param, *FuncCall, *CaseExpr, *CastExpr,
		*SubqueryExpr, *ExistsExpr, *ParenExpr, *ArrayExpr, *RowExpr,
		*GroupingExpr, *CurrentOfExpr, *Star, *UnaryExpr:
	}
	return nil
}

// isWordOp reports whether a unary operator is an alphabetic word (needing a
// trailing space) rather than a symbol.
func isWordOp(op string) bool {
	for i := 0; i < len(op); i++ {
		c := op[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return op != ""
}

// quoteIdent double-quotes an identifier only when it is not a safe bare
// identifier (lowercase letters, digits, underscore, not starting with a digit).
func quoteIdent(s string) string {
	if bareIdent(s) {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// bareIdent reports whether s needs no quotes as an identifier.
func bareIdent(s string) bool {
	if s == "" || isDigit(s[0]) {
		return false
	}
	letters := true
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			continue
		}
		if c != '_' && !isDigit(c) {
			return false
		}
		letters = false
	}
	if !letters {
		// The only reserved words with another character are current_date and
		// the like.
		return !valueFunc(s)
	}
	return lookupKeyword(s) == kwNone && !reservedWord(s)
}

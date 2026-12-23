package pgparse

import (
	"fmt"
	"strconv"
	"strings"
)

// parser turns a token stream into an AST. One parser handles one input at a
// time; parserPool recycles it for the next input after reset.
type parser struct {
	src       string
	toks      []Token
	pos       int
	stmtStart int // token index where the current statement began
	depth     int // current AST depth (guards against stack overflow)
	nodes     int // running count of expression atoms built (guards memory)

	slabs   slabs   // node storage for this parse; dropped when it ends
	scratch scratch // list stacks; kept for the next parse
}

// maxNestingDepth bounds the depth of the AST that Parse will build, so that
// pathologically nested or chained input returns an error instead of producing a
// tree too deep to traverse. This protects two stacks: the parser's own during
// recursive descent (a million parentheses), and — just as important — any
// recursive consumer of the result (Deparse, Walk, a caller's visitor) on a tree
// that was built iteratively. Left-associative loops (a+a+…+a, t JOIN t JOIN …,
// SELECT…UNION…) do not recurse while parsing but still build depth, so they
// count against this limit too. A stack overflow is a fatal runtime error that
// recover() cannot catch, so this must be enforced before the tree is returned.
// Real SQL nests only a few levels deep, so the limit is generous.
const maxNestingDepth = 1000

// MaxNodes bounds the number of expression atoms (leaf nodes such as literals,
// column references, and parameters) Parse will build from one input. It is a
// backstop against memory-amplifying input that packs many nodes into few bytes
// (for example a huge VALUES or IN list), independent of the depth limit and of
// MaxInputBytes. Inputs that exceed it return a *SyntaxError. Raise or lower it
// at startup for legitimately larger statements; it is read without
// synchronisation, so set it before concurrent use.
var MaxNodes = 5_000_000 //nolint:gochecknoglobals // Public API: a limit the caller sets at startup.

// enter increases the AST depth, returning an error if the nesting limit is
// exceeded. Callers must pair it with a deferred leave (for recursive descent)
// or restore the depth with leaveTo (for the iterative operator loops).
func (p *parser) enter() error {
	p.depth++
	if p.depth > maxNestingDepth {
		return newSyntaxError(p.src, p.cur().Pos, "maximum nesting depth exceeded")
	}
	return nil
}

func (p *parser) leave() { p.depth-- }

// leaveTo restores the depth counter to a mark taken before a left-associative
// operator/join/set-op loop. Those loops bump the depth once per node they build
// (via enter) so the tree they produce is bounded like nested input; leaveTo
// unwinds the whole chain when the loop ends so sibling expressions do not
// inherit its depth.
func (p *parser) leaveTo(mark int) { p.depth = mark }

// countNode charges one expression atom against the node budget, returning an
// error once MaxNodes is exceeded.
func (p *parser) countNode() error {
	p.nodes++
	if p.nodes > MaxNodes {
		return newSyntaxError(p.src, p.cur().Pos, "input produces too many nodes (exceeds MaxNodes)")
	}
	return nil
}

// reset prepares the parser for the pool. It keeps the token and scratch
// buffers, and drops every reference to the input and the AST.
func (p *parser) reset() {
	clear(p.toks)
	p.scratch.reset()
	*p = parser{toks: p.toks[:0], scratch: p.scratch}
}

func (p *parser) cur() Token { return p.toks[p.pos] }

// tokType returns the type of the current token without a copy of the token.
func (p *parser) tokType() TokenType { return p.toks[p.pos].Type }

// peek returns the token after the current one, or EOF at the end, without a
// copy of the token.
func (p *parser) peek() *Token { return &p.toks[min(p.pos+1, len(p.toks)-1)] }

func (p *parser) advance() Token {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *parser) atEOF() bool { return p.tokType() == TokenEOF }

func (p *parser) isKw(kw keyword) bool {
	// Only a keyword token has a non-zero kw.
	return p.toks[p.pos].kw == kw
}

func (p *parser) acceptKw(kw keyword) bool {
	if p.isKw(kw) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) acceptType(tt TokenType) bool {
	if p.tokType() == tt {
		p.advance()
		return true
	}
	return false
}

func (p *parser) expectType(tt TokenType, what string) (Token, error) {
	t := p.cur()
	if t.Type != tt {
		return t, p.errf(t, "expected %s", what)
	}
	p.advance()
	return t, nil
}

func (p *parser) errf(t Token, format string, args ...any) error {
	return newSyntaxError(p.src, t.Pos, sprintf(format, args...)+" near "+describe(t))
}

// ---------------------------------------------------------------------------
// Statement dispatch
// ---------------------------------------------------------------------------

// parseStatements reads semicolon-separated statements until EOF.
func (p *parser) parseStatements() (*ParseResult, error) {
	// Most inputs hold one statement. This struct gives the result and its
	// one-element statement slice in a single allocation.
	out := &struct {
		res ParseResult
		one [1]Stmt
	}{}
	stmts := out.one[:0]
	for !p.atEOF() {
		if p.acceptType(TokenSemicolon) {
			continue
		}
		s, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, s)
		if !p.atEOF() {
			if _, err := p.expectType(TokenSemicolon, "';' between statements"); err != nil {
				return nil, err
			}
		}
	}
	if len(stmts) > 0 {
		out.res.Stmts = stmts
	}
	return &out.res, nil
}

func (p *parser) parseStatement() (Stmt, error) {
	p.stmtStart = p.pos
	var with []*CTE
	if p.isKw(kwWith) {
		var err error
		with, err = p.parseWith()
		if err != nil {
			return nil, err
		}
	}
	switch {
	case p.isKw(kwSelect), p.isKw(kwValues), p.isWord("table"), p.tokType() == TokenLParen:
		// A statement may be a SELECT, a bare VALUES list, the "TABLE name"
		// shorthand, or a parenthesised set-operation select.
		s, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		s.With = with
		return s, nil
	case p.isKw(kwInsert):
		return p.parseInsert(with)
	case p.isKw(kwUpdate):
		return p.parseUpdate(with)
	case p.isKw(kwDelete):
		return p.parseDelete(with)
	case p.isKw(kwCreate):
		return p.parseCreate()
	case p.isKw(kwAlter):
		return p.ddlOrRaw(p.parseAlter)
	case p.isKw(kwDrop):
		return p.ddlOrRaw(p.parseDrop)
	}
	if isUtilityStart(p.cur()) {
		return p.parseRawStmt()
	}
	return nil, p.errf(p.cur(), "expected a statement (SELECT/INSERT/UPDATE/DELETE/CREATE/ALTER/DROP)")
}

// parseRawStmt consumes a recognised but unmodelled statement up to (not
// including) the top-level statement terminator, validating that delimiters are
// balanced, and preserves the verbatim SQL.
func (p *parser) parseRawStmt() (Stmt, error) {
	startTok := p.toks[p.stmtStart]
	kw := strings.ToUpper(startTok.Val)
	depth := 0
	for !p.atEOF() {
		t := p.cur()
		if depth == 0 && t.Type == TokenSemicolon {
			break
		}
		switch t.Type {
		case TokenLParen, TokenLBracket:
			depth++
		case TokenRParen, TokenRBracket:
			if depth > 0 {
				depth--
			}
		}
		p.advance()
	}
	end := len(p.src)
	if !p.atEOF() {
		end = p.cur().Pos
	}
	sql := strings.TrimSpace(p.src[startTok.Pos:end])
	return &RawStmt{keyword: kw, SQL: sql}, nil
}

// parseWith parses a WITH [RECURSIVE] cte [, cte]* clause.
func (p *parser) parseWith() ([]*CTE, error) {
	p.advance() // WITH
	recursive := p.acceptKw(kwRecursive)
	var ctes []*CTE
	for {
		cte, err := p.parseCTE()
		if err != nil {
			return nil, err
		}
		cte.Recursive = recursive
		ctes = append(ctes, cte)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return ctes, nil
}

// parseCTE parses one common table expression: name [(cols)] AS
// [[NOT] MATERIALIZED] (stmt) [SEARCH ...] [CYCLE ...].
func (p *parser) parseCTE() (*CTE, error) {
	name, err := p.parseIdent("CTE name")
	if err != nil {
		return nil, err
	}
	cte := &CTE{Name: name}
	if p.tokType() == TokenLParen && p.isColumnListAhead() {
		cte.Columns, err = p.parseNameList()
		if err != nil {
			return nil, err
		}
	}
	if !p.acceptKw(kwAs) {
		return nil, p.errf(p.cur(), "expected AS in WITH")
	}
	// Optional [NOT] MATERIALIZED hint.
	if !p.acceptWord("materialized") && p.acceptKw(kwNot) {
		err = p.expectWord("materialized")
		if err != nil {
			return nil, err
		}
	}
	_, err = p.expectType(TokenLParen, "'(' before CTE body")
	if err != nil {
		return nil, err
	}
	cte.Stmt, err = p.parseStatement()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' after CTE body")
	if err != nil {
		return nil, err
	}
	// Optional SEARCH / CYCLE clauses on a recursive CTE — recognised and
	// preserved verbatim (not modelled), so deparse stays faithful.
	auxStart := p.cur().Pos
	err = p.parseSearchCycle()
	if err != nil {
		return nil, err
	}
	if end := p.cur().Pos; end > auxStart {
		cte.Aux = strings.TrimSpace(p.src[auxStart:end])
	}
	return cte, nil
}

// parseSearchCycle consumes the optional SEARCH and CYCLE clauses of a recursive
// CTE. They are recognised but not modelled.
func (p *parser) parseSearchCycle() error {
	if p.acceptWord("search") {
		if err := p.parseSearchClause(); err != nil {
			return err
		}
	}
	if p.acceptWord("cycle") {
		return p.parseCycleClause()
	}
	return nil
}

// parseIdentList consumes ident [, ident]*.
func (p *parser) parseIdentList() error {
	for {
		if _, err := p.parseIdent("column name"); err != nil {
			return err
		}
		if !p.acceptType(TokenComma) {
			return nil
		}
	}
}

// parseCycleMarkValues consumes the rest of TO value [DEFAULT value].
func (p *parser) parseCycleMarkValues() error {
	if _, err := p.parseExpr(); err != nil {
		return err
	}
	if p.acceptKw(kwDefault) {
		_, err := p.parseExpr()
		return err
	}
	return nil
}

// parseSearchClause consumes the rest of
// SEARCH {DEPTH|BREADTH} FIRST BY col [, col]* SET seq_col.
func (p *parser) parseSearchClause() error {
	if !p.acceptWord("depth") {
		p.acceptWord("breadth")
	}
	if err := p.expectWord("first"); err != nil {
		return err
	}
	if err := p.expectWord("by"); err != nil {
		return err
	}
	if err := p.parseIdentList(); err != nil {
		return err
	}
	if !p.acceptKw(kwSet) {
		return p.errf(p.cur(), "expected SET in SEARCH clause")
	}
	_, err := p.parseIdent("sequence column")
	return err
}

// parseCycleClause consumes the rest of CYCLE col [, col]* SET mark_col
// [TO value DEFAULT value] [USING path_col].
func (p *parser) parseCycleClause() error {
	if err := p.parseIdentList(); err != nil {
		return err
	}
	if !p.acceptKw(kwSet) {
		return p.errf(p.cur(), "expected SET in CYCLE clause")
	}
	if _, err := p.parseIdent("cycle mark column"); err != nil {
		return err
	}
	// Optional TO value DEFAULT value.
	if p.acceptWord("to") {
		if err := p.parseCycleMarkValues(); err != nil {
			return err
		}
	}
	if p.acceptWord("using") {
		if _, err := p.parseIdent("path column"); err != nil {
			return err
		}
	}
	return nil
}

// isColumnListAhead reports whether "( ident [, ident]* )" starts here, used to
// disambiguate an optional CTE/insert column list from a subquery.
func (p *parser) isColumnListAhead() bool {
	if p.tokType() != TokenLParen {
		return false
	}
	return p.peek().Type == TokenIdent
}

// ---------------------------------------------------------------------------
// SELECT
// ---------------------------------------------------------------------------

// parseSelect parses a full select expression: set operations with correct
// precedence (INTERSECT binds tighter than UNION/EXCEPT) followed by a single
// trailing ORDER BY / LIMIT / OFFSET that applies to the whole expression.
func (p *parser) parseSelect() (*SelectStmt, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	// A WITH clause may lead a select expression anywhere it appears (subqueries,
	// set-op operands, LATERAL items), not only at statement top level.
	var with []*CTE
	if p.isKw(kwWith) {
		var err error
		with, err = p.parseWith()
		if err != nil {
			return nil, err
		}
	}
	node, err := p.parseUnionExpr()
	if err != nil {
		return nil, err
	}
	if with != nil {
		node.With = with
	}
	// The tail binds to the entire (possibly set-op) expression, not to the
	// last operand, matching PostgreSQL.
	if err := p.parseTail(node); err != nil {
		return nil, err
	}
	return node, nil
}

// parseUnionExpr handles the lowest-precedence set operators, UNION and EXCEPT,
// left-associatively.
func (p *parser) parseUnionExpr() (*SelectStmt, error) {
	left, err := p.parseIntersectExpr()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	defer p.leaveTo(mark)
	for {
		var op SetOpKind
		switch {
		case p.isKw(kwUnion):
			op = SetOpUnion
		case p.isKw(kwExcept):
			op = SetOpExcept
		default:
			return left, nil
		}
		if err := p.enter(); err != nil {
			return nil, err
		}
		p.advance()
		all := p.acceptKw(kwAll)
		if !all {
			p.acceptKw(kwDistinct)
		}
		right, err := p.parseIntersectExpr()
		if err != nil {
			return nil, err
		}
		left = &SelectStmt{SetOp: op, SetAll: all, Left: left, Right: right}
	}
}

// parseIntersectExpr handles INTERSECT, which binds tighter than UNION/EXCEPT.
func (p *parser) parseIntersectExpr() (*SelectStmt, error) {
	left, err := p.parseSelectPrimary()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	defer p.leaveTo(mark)
	for p.isKw(kwIntersect) {
		if err := p.enter(); err != nil {
			return nil, err
		}
		p.advance()
		all := p.acceptKw(kwAll)
		if !all {
			p.acceptKw(kwDistinct)
		}
		right, err := p.parseSelectPrimary()
		if err != nil {
			return nil, err
		}
		left = &SelectStmt{SetOp: SetOpIntersect, SetAll: all, Left: left, Right: right}
	}
	return left, nil
}

// parseSelectPrimary parses one set-operation operand: either a parenthesised
// select expression (which may carry its own tail inside the parens) or a bare
// SELECT body.
func (p *parser) parseSelectPrimary() (*SelectStmt, error) {
	if p.tokType() == TokenLParen {
		p.advance()
		inner, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectType(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		return inner, nil
	}
	if p.isKw(kwValues) {
		p.advance()
		rows, err := p.parseValuesRows()
		if err != nil {
			return nil, err
		}
		return &SelectStmt{Values: rows}, nil
	}
	// "TABLE name" is shorthand for "SELECT * FROM name".
	if p.isWord("table") {
		p.advance()
		name, err := p.parseObjectName()
		if err != nil {
			return nil, err
		}
		return &SelectStmt{
			Columns: []SelectItem{{Star: true}},
			From:    []TableExpr{name},
		}, nil
	}
	return p.parseSelectBody()
}

// parseSelectBody parses a single SELECT ... block up to but excluding the
// trailing ORDER BY / LIMIT / OFFSET, which the caller attaches.
func (p *parser) parseSelectBody() (*SelectStmt, error) {
	if !p.acceptKw(kwSelect) {
		return nil, p.errf(p.cur(), "expected SELECT")
	}
	s := &SelectStmt{}
	err := p.parseDistinct(s)
	if err != nil {
		return nil, err
	}
	s.Columns, err = p.parseSelectList()
	if err != nil {
		return nil, err
	}
	// SELECT ... INTO [TEMP|UNLOGGED] [TABLE] name.
	if p.acceptKw(kwInto) {
		p.acceptWord("temporary")
		p.acceptWord("temp")
		p.acceptWord("unlogged")
		p.acceptWord("table")
		s.Into, err = p.parseObjectName()
		if err != nil {
			return nil, err
		}
	}
	if p.acceptKw(kwFrom) {
		s.From, err = p.parseFromList()
		if err != nil {
			return nil, err
		}
	}
	err = p.parseWhereGroupHaving(s)
	if err != nil {
		return nil, err
	}
	// WINDOW name AS (spec) [, ...].
	if p.isWord("window") {
		p.advance()
		s.Window, err = p.parseWindowClause()
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

// parseDistinct parses the optional DISTINCT [ON (exprs)] or ALL after SELECT.
func (p *parser) parseDistinct(s *SelectStmt) error {
	if !p.acceptKw(kwDistinct) {
		p.acceptKw(kwAll)
		return nil
	}
	s.Distinct = true
	if !p.acceptKw(kwOn) {
		return nil
	}
	if _, err := p.expectType(TokenLParen, "'(' after DISTINCT ON"); err != nil {
		return err
	}
	on, err := p.parseExprList()
	if err != nil {
		return err
	}
	s.DistinctOn = on
	_, err = p.expectType(TokenRParen, "')'")
	return err
}

// parseWhereGroupHaving parses the optional WHERE, GROUP BY and HAVING clauses.
func (p *parser) parseWhereGroupHaving(s *SelectStmt) error {
	var err error
	if p.acceptKw(kwWhere) {
		s.Where, err = p.parseExpr()
		if err != nil {
			return err
		}
	}
	if p.isKw(kwGroup) {
		p.advance()
		if !p.acceptKw(kwBy) {
			return p.errf(p.cur(), "expected BY after GROUP")
		}
		s.GroupBy, err = p.parseGroupList()
		if err != nil {
			return err
		}
	}
	if p.acceptKw(kwHaving) {
		s.Having, err = p.parseExpr()
	}
	return err
}

// parseWindowClause parses the definitions after WINDOW:
// name AS (spec) [, ...].
func (p *parser) parseWindowClause() ([]*WindowDef, error) {
	var defs []*WindowDef
	for {
		name, err := p.parseIdent("window name")
		if err != nil {
			return nil, err
		}
		if !p.acceptKw(kwAs) {
			return nil, p.errf(p.cur(), "expected AS in WINDOW clause")
		}
		wd, err := p.parseWindowSpec()
		if err != nil {
			return nil, err
		}
		wd.Name = name
		defs = append(defs, wd)
		if !p.acceptType(TokenComma) {
			return defs, nil
		}
	}
}

// parseTail parses the trailing ORDER BY / LIMIT / OFFSET shared by selects.
func (p *parser) parseTail(s *SelectStmt) error {
	var err error
	if p.isKw(kwOrder) {
		p.advance()
		if !p.acceptKw(kwBy) {
			return p.errf(p.cur(), "expected BY after ORDER")
		}
		s.OrderBy, err = p.parseOrderList()
		if err != nil {
			return err
		}
	}
	// LIMIT ALL is no limit.
	if p.acceptKw(kwLimit) && !p.acceptKw(kwAll) {
		s.Limit, err = p.parseExpr()
		if err != nil {
			return err
		}
	}
	if p.acceptKw(kwOffset) {
		s.Offset, err = p.parseExpr()
		if err != nil {
			return err
		}
		// Optional ROW / ROWS noise word.
		if !p.acceptWord("rows") {
			p.acceptWord("row")
		}
	}
	if identIs(p.cur(), wordFetch) {
		p.advance()
		err = p.parseFetch(s)
		if err != nil {
			return err
		}
	}
	// Row-level locking: FOR UPDATE|SHARE|... [OF t,...] [NOWAIT|SKIP LOCKED].
	for identIs(p.cur(), "for") {
		lc, err := p.parseLockClause()
		if err != nil {
			return err
		}
		s.Locking = append(s.Locking, lc)
	}
	return nil
}

// parseFetch parses the rest of FETCH FIRST|NEXT [count] ROW|ROWS ONLY|WITH TIES.
func (p *parser) parseFetch(s *SelectStmt) error {
	if !p.acceptWord("first") {
		p.acceptWord("next")
	}
	if !p.acceptWord("row") && !p.acceptWord("rows") {
		e, err := p.parseExpr()
		if err != nil {
			return err
		}
		s.Limit = e
		if !p.acceptWord("rows") {
			p.acceptWord("row")
		}
	}
	if !p.acceptWord("only") && p.acceptKw(kwWith) {
		return p.expectWord("ties")
	}
	return nil
}

func (p *parser) parseLockClause() (LockClause, error) {
	p.advance() // FOR
	var lc LockClause
	switch {
	case p.isKw(kwUpdate):
		p.advance()
		lc.Strength = "UPDATE"
	case identIs(p.cur(), "share"):
		p.advance()
		lc.Strength = "SHARE"
	case identIs(p.cur(), "key"):
		p.advance()
		p.acceptWord("share")
		lc.Strength = "KEY SHARE"
	case identIs(p.cur(), "no"):
		p.advance()
		p.acceptWord("key")
		p.acceptKw(kwUpdate)
		lc.Strength = "NO KEY UPDATE"
	default:
		return lc, p.errf(p.cur(), "expected UPDATE/SHARE after FOR")
	}
	if p.acceptWord("of") {
		for {
			n, err := p.parseIdent("table name")
			if err != nil {
				return lc, err
			}
			lc.Of = append(lc.Of, n)
			if !p.acceptType(TokenComma) {
				break
			}
		}
	}
	if p.acceptWord("nowait") {
		lc.Wait = "NOWAIT"
	} else if p.acceptWord("skip") {
		if err := p.expectWord("locked"); err != nil {
			return lc, err
		}
		lc.Wait = "SKIP LOCKED"
	}
	return lc, nil
}

// parseGroupList parses GROUP BY elements, including ROLLUP/CUBE/GROUPING SETS
// and the empty grouping "()".
func (p *parser) parseGroupList() ([]Expr, error) {
	base := len(p.scratch.exprs)
	for {
		e, err := p.parseGroupElem()
		if err != nil {
			return nil, err
		}
		p.scratch.exprs = append(p.scratch.exprs, e)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return p.popExprs(base), nil
}

func (p *parser) parseGroupElem() (Expr, error) {
	// Empty grouping set: ().
	if p.tokType() == TokenLParen && p.peek().Type == TokenRParen {
		p.advance()
		p.advance()
		return &RowExpr{}, nil
	}
	var kind string
	switch {
	case identIs(p.cur(), "rollup"):
		kind = "ROLLUP"
	case identIs(p.cur(), "cube"):
		kind = "CUBE"
	case identIs(p.cur(), "grouping") && identIs(*p.peek(), "sets"):
		kind = "GROUPING SETS"
	}
	if kind == "" {
		return p.parseExpr()
	}
	p.advance() // ROLLUP/CUBE/GROUPING
	if kind == "GROUPING SETS" {
		p.advance() // SETS
	}
	if _, err := p.expectType(TokenLParen, "'(' after grouping element"); err != nil {
		return nil, err
	}
	g := &GroupingExpr{Kind: kind}
	if p.tokType() != TokenRParen {
		args, err := p.parseGroupList()
		if err != nil {
			return nil, err
		}
		g.Args = args
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return g, nil
}

func (p *parser) parseSelectList() ([]SelectItem, error) {
	// PostgreSQL allows an empty target list: SELECT FROM t.
	if p.isKw(kwFrom) || p.atEOF() || p.tokType() == TokenSemicolon || p.tokType() == TokenRParen {
		return nil, nil
	}
	base := len(p.scratch.items)
	for {
		it, err := p.parseSelectItem()
		if err != nil {
			return nil, err
		}
		p.scratch.items = append(p.scratch.items, it)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return pop(&p.scratch.items, base), nil
}

// parseSelectItem parses one target: * or expr [[AS] alias]. table.* lands in
// the expression as a ColumnRef ending in "*".
func (p *parser) parseSelectItem() (SelectItem, error) {
	if p.tokType() == TokenStar {
		p.advance()
		return SelectItem{Star: true}, nil
	}
	e, err := p.parseExpr()
	if err != nil {
		return SelectItem{}, err
	}
	it := SelectItem{Expr: e}
	alias, ok, err := p.parseOptionalAlias()
	if err != nil {
		return SelectItem{}, err
	}
	if ok {
		it.Alias = alias
	}
	return it, nil
}

// parseOptionalAlias parses an optional output alias: [AS] name.
func (p *parser) parseOptionalAlias() (alias string, ok bool, err error) {
	if p.acceptKw(kwAs) {
		// After explicit AS the next token is the alias; PostgreSQL allows
		// non-reserved keywords (e.g. AS desc) as column labels.
		t := p.cur()
		if t.Type == TokenIdent || t.Type == TokenKeyword {
			p.advance()
			return identText(t), true, nil
		}
		return "", false, p.errf(t, "expected alias")
	}
	// bare identifier that is not a reserved clause keyword acts as an alias
	if p.tokType() == TokenIdent {
		return identText(p.advance()), true, nil
	}
	return "", false, nil
}

// ---------------------------------------------------------------------------
// FROM
// ---------------------------------------------------------------------------

func (p *parser) parseFromList() ([]TableExpr, error) {
	base := len(p.scratch.tables)
	for {
		te, err := p.parseTableExpr()
		if err != nil {
			return nil, err
		}
		p.scratch.tables = append(p.scratch.tables, te)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return pop(&p.scratch.tables, base), nil
}

// parseTableExpr parses a table primary followed by any join chain.
func (p *parser) parseTableExpr() (TableExpr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	left, err := p.parseTablePrimary()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	defer p.leaveTo(mark)
	for {
		natural := identIs(p.cur(), "natural")
		if natural {
			p.advance()
		}
		jk, ok := p.peekJoinKind()
		if !ok {
			if natural {
				return nil, p.errf(p.cur(), "expected JOIN after NATURAL")
			}
			return left, nil
		}
		if err := p.enter(); err != nil {
			return nil, err
		}
		je := &JoinExpr{Kind: jk, Natural: natural, Left: left}
		if err := p.parseJoinRHS(je); err != nil {
			return nil, err
		}
		// Optional join alias: ... USING (c) AS x.
		if p.acceptKw(kwAs) {
			al, err := p.parseIdent("join alias")
			if err != nil {
				return nil, err
			}
			je.Alias = al
		}
		left = je
	}
}

// peekJoinKind detects and consumes a join keyword prefix, returning its kind.
func (p *parser) peekJoinKind() (JoinKind, bool) {
	switch {
	case p.isKw(kwJoin):
		p.advance()
		return JoinInner, true
	case p.isKw(kwInner):
		p.advance()
		p.acceptKw(kwJoin)
		return JoinInner, true
	case p.isKw(kwCross):
		p.advance()
		p.acceptKw(kwJoin)
		return JoinCross, true
	case p.isKw(kwLeft):
		p.advance()
		p.acceptKw(kwOuter)
		p.acceptKw(kwJoin)
		return JoinLeft, true
	case p.isKw(kwRight):
		p.advance()
		p.acceptKw(kwOuter)
		p.acceptKw(kwJoin)
		return JoinRight, true
	case p.isKw(kwFull):
		p.advance()
		p.acceptKw(kwOuter)
		p.acceptKw(kwJoin)
		return JoinFull, true
	}
	return 0, false
}

// parseJoinRHS parses the right side of the join je and its ON or USING
// condition. A CROSS or NATURAL join has no condition.
func (p *parser) parseJoinRHS(je *JoinExpr) error {
	var err error
	je.Right, err = p.parseTablePrimary()
	if err != nil {
		return err
	}
	if je.Kind == JoinCross || je.Natural {
		return nil
	}
	if p.acceptKw(kwOn) {
		je.On, err = p.parseExpr()
		return err
	}
	if p.acceptKw(kwUsing) {
		je.Using, err = p.parseNameList()
		return err
	}
	return p.errf(p.cur(), "expected ON or USING in join")
}

// parseTablePrimary parses a single relation, subquery, or parenthesised join.
func (p *parser) parseTablePrimary() (TableExpr, error) {
	// Optional LATERAL prefix before a subquery (LATERAL is non-reserved).
	lateral := false
	if identIs(p.cur(), "lateral") {
		p.advance()
		lateral = true
	}
	if p.tokType() == TokenLParen {
		// Could be a subquery or a parenthesised join.
		if k := p.peek(); k.kw == kwSelect || k.kw == kwWith || k.kw == kwValues {
			return p.parseSubqueryTable(lateral)
		}
		return p.parseParenJoin()
	}

	// The name parts stay local, so their backing array can live on the stack.
	name, err := p.parseIdent("table name")
	if err != nil {
		return nil, err
	}
	var buf [4]string
	parts := append(buf[:0], name)
	for p.acceptType(TokenDot) {
		name, err = p.parseIdent("table name")
		if err != nil {
			return nil, err
		}
		parts = append(parts, name)
	}
	// Set-returning function as a FROM item: func(args) [WITH ORDINALITY] [alias].
	if p.tokType() == TokenLParen {
		return p.parseFuncTable(parts, lateral)
	}
	return p.parseRelation(parts)
}

// parseSubqueryTable parses (select) [AS] [alias [(cols)]].
func (p *parser) parseSubqueryTable(lateral bool) (*SubqueryTable, error) {
	p.advance() // (
	sub, err := p.parseSelect()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')'")
	if err != nil {
		return nil, err
	}
	st := &SubqueryTable{Select: sub, Lateral: lateral}
	p.acceptKw(kwAs)
	if p.tokType() != TokenIdent {
		return st, nil
	}
	st.Alias = identText(p.advance())
	if p.isColumnListAhead() {
		st.Columns, err = p.parseNameList()
		if err != nil {
			return nil, err
		}
	}
	return st, nil
}

// parseParenJoin parses a parenthesised table expression, (a JOIN b ...)
// [AS x].
func (p *parser) parseParenJoin() (TableExpr, error) {
	p.advance() // (
	inner, err := p.parseTableExpr()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')'")
	if err != nil {
		return nil, err
	}
	je, isJoin := inner.(*JoinExpr)
	if !isJoin {
		return inner, nil
	}
	alias, ok, err := p.parseTableAlias()
	if err != nil {
		return nil, err
	}
	if ok {
		je.Alias = alias
	}
	return inner, nil
}

// parseFuncTable parses a set-returning function call as a FROM item, after
// its dotted name parts: (args) [WITH ORDINALITY] [alias and column list].
func (p *parser) parseFuncTable(parts []string, lateral bool) (*FuncTable, error) {
	fn, err := p.parseCallTail(parts)
	if err != nil {
		return nil, err
	}
	ft := &FuncTable{Func: fn, Lateral: lateral}
	if p.isWord("with") && identIs(*p.peek(), "ordinality") {
		p.advance()
		p.advance()
		ft.Ordinality = true
	}
	// Alias and/or a column-definition list: AS x, AS x(c type), AS (c type).
	switch {
	case p.acceptKw(kwAs):
		if p.tokType() != TokenLParen {
			ft.Alias, err = p.parseIdent("function alias")
			if err != nil {
				return nil, err
			}
		}
	case p.tokType() == TokenIdent && !nonAliasWord(p.cur()):
		ft.Alias = identText(p.advance())
	default:
		return ft, nil
	}
	if p.tokType() == TokenLParen {
		ft.Columns, ft.ColumnsText, err = p.parseFuncColumnDefs()
		if err != nil {
			return nil, err
		}
	}
	return ft, nil
}

// parseRelation parses the alias and column aliases of a relation whose
// dotted name parts are already read.
func (p *parser) parseRelation(parts []string) (*TableName, error) {
	tn := p.slabs.tables.take(p.share(16))
	switch len(parts) {
	case 1:
		tn.Name = parts[0]
	default:
		tn.Schema, tn.Name = parts[len(parts)-2], parts[len(parts)-1]
	}
	alias, ok, err := p.parseTableAlias()
	if err != nil {
		return nil, err
	}
	if !ok {
		return tn, nil
	}
	tn.Alias = alias
	if p.isColumnListAhead() {
		tn.ColumnAliases, err = p.parseNameList()
		if err != nil {
			return nil, err
		}
	}
	return tn, nil
}

// wordFetch starts the FETCH FIRST clause, and a FETCH statement.
const wordFetch = "fetch"

// nonAliasWord reports whether t is a non-reserved identifier that introduces
// a following clause, and therefore must not be swallowed as a table alias.
func nonAliasWord(t Token) bool {
	if t.Type != TokenIdent {
		return false
	}
	switch strings.ToLower(t.Val) {
	case "for", "natural", wordFetch, "tablesample", "window":
		return true
	}
	return false
}

// parseTableAlias parses [AS] alias for a table, refusing clause keywords.
func (p *parser) parseTableAlias() (alias string, ok bool, err error) {
	if p.acceptKw(kwAs) {
		alias, err = p.parseIdent("table alias")
		return alias, err == nil, err
	}
	if p.tokType() == TokenIdent && !nonAliasWord(p.cur()) {
		return identText(p.advance()), true, nil
	}
	return "", false, nil
}

// ---------------------------------------------------------------------------
// ORDER BY / name lists
// ---------------------------------------------------------------------------

func (p *parser) parseOrderList() ([]OrderItem, error) {
	base := len(p.scratch.orders)
	for {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		it := OrderItem{Expr: e}
		switch {
		case p.acceptKw(kwAsc):
			it.Desc = false
		case p.acceptKw(kwDesc):
			it.Desc = true
		case p.acceptKw(kwUsing):
			op := p.cur()
			if _, isComp := compOp(op.Type); op.Type != TokenOp && !isComp {
				return nil, p.errf(op, "expected an operator after USING")
			}
			it.UsingOp = p.advance().Val
		}
		if p.acceptKw(kwNulls) {
			it.NullsSet = true
			if p.acceptKw(kwFirst) {
				it.NullsFirst = true
			} else if !p.acceptKw(kwLast) {
				return nil, p.errf(p.cur(), "expected FIRST or LAST after NULLS")
			}
		}
		p.scratch.orders = append(p.scratch.orders, it)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return pop(&p.scratch.orders, base), nil
}

func (p *parser) parseNameList() ([]string, error) {
	if _, err := p.expectType(TokenLParen, "'('"); err != nil {
		return nil, err
	}
	base := len(p.scratch.names)
	for {
		n, err := p.parseIdent("column name")
		if err != nil {
			return nil, err
		}
		p.scratch.names = append(p.scratch.names, n)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	names := p.cloneNames(p.scratch.names[base:])
	unwind(&p.scratch.names, base)
	return names, nil
}

// parseFuncColumnDefs parses a function-table column list, which may be plain
// names "(a, b)" or a column-definition list "(a int, b text)". It returns the
// column names and the verbatim "(...)" text (so a definition list keeps its
// types when deparsed).
func (p *parser) parseFuncColumnDefs() (names []string, text string, err error) {
	start := p.cur().Pos
	_, err = p.expectType(TokenLParen, "'('")
	if err != nil {
		return nil, "", err
	}
	for {
		var n string
		n, err = p.parseIdent("column name")
		if err != nil {
			return nil, "", err
		}
		names = append(names, n)
		// optional type name
		if p.tokType() != TokenComma && p.tokType() != TokenRParen {
			_, err = p.parseTypeName()
			if err != nil {
				return nil, "", err
			}
		}
		if !p.acceptType(TokenComma) {
			break
		}
	}
	rparen, err := p.expectType(TokenRParen, "')'")
	if err != nil {
		return nil, "", err
	}
	return names, p.src[start : rparen.Pos+1], nil
}

func (p *parser) parseExprList() ([]Expr, error) {
	base := len(p.scratch.exprs)
	for {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.scratch.exprs = append(p.scratch.exprs, e)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return p.popExprs(base), nil
}

// parseIdent reads one identifier (quoted or bare). Quoted identifiers keep
// their original case; bare identifiers are returned verbatim.
func (p *parser) parseIdent(what string) (string, error) {
	t := p.cur()
	if t.Type != TokenIdent {
		return "", p.errf(t, "expected %s", what)
	}
	p.advance()
	return identText(t), nil
}

// parseAttrName reads an attribute name following a '.', e.g. the "order" in
// "t.order". Postgres allows any keyword (reserved included) as a ColLabel in
// this position, so a bare identifier or any keyword token is accepted.
func (p *parser) parseAttrName(what string) (string, error) {
	t := p.cur()
	if t.Type != TokenIdent && t.Type != TokenKeyword {
		return "", p.errf(t, "expected %s", what)
	}
	p.advance()
	return identText(t), nil
}

// identText strips surrounding double quotes from a quoted identifier.
func identText(t Token) string {
	v := t.Val
	if t.plain {
		return v
	}
	if len(v) >= 2 && v[0] == '"' {
		return strings.ReplaceAll(v[1:len(v)-1], `""`, `"`)
	}
	return foldIdent(v)
}

// foldIdent folds an unquoted identifier to lower case, as PostgreSQL does:
// B and b name the same object, but "B" does not. Only ASCII letters fold,
// which matches downcase_identifier for multibyte encodings such as UTF-8.
func foldIdent(v string) string {
	if !hasUpper(v) {
		return v
	}
	b := []byte(v)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func sprintf(format string, args ...any) string {
	if len(args) == 0 {
		return format
	}
	return fmt.Sprintf(format, args...)
}

func describe(t Token) string {
	if t.Type == TokenEOF {
		return "end of input"
	}
	return strconv.Quote(t.Val)
}

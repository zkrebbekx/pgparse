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
	toks      []token
	pos       int
	stmtStart int  // token index where the current statement began
	depth     int  // current AST depth (guards against stack overflow)
	cteDepth  int  // number of CTE bodies around the current statement
	nodes     int  // running count of expression atoms built (guards memory)
	quiet     bool // errors are dropped, so do not build them; see orRaw
	failed    bool // the statement does not match the grammar; see phrase.go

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
		return p.errAt(p.cur(), "maximum nesting depth exceeded")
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
		return p.errAt(p.cur(), "input produces too many nodes (exceeds MaxNodes)")
	}
	return nil
}

// reset prepares the parser for the pool. It keeps the token and scratch
// buffers, and drops every reference to the input and the AST.
func (p *parser) reset() {
	p.scratch.reset()
	*p = parser{toks: p.toks[:0], scratch: p.scratch}
}

func (p *parser) cur() token { return p.toks[p.pos] }

// text returns the source text of t.
func (p *parser) text(t *token) string { return p.src[t.pos:t.end] }

// curText returns the source text of the current token.
func (p *parser) curText() string { return p.text(&p.toks[p.pos]) }

// tokType returns the type of the current token without a copy of the token.
func (p *parser) tokType() TokenType { return p.toks[p.pos].Type }

// peek returns the token after the current one, or EOF at the end, without a
// copy of the token.
func (p *parser) peek() *token { return &p.toks[min(p.pos+1, len(p.toks)-1)] }

func (p *parser) advance() token {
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

func (p *parser) expectType(tt TokenType, what string) (token, error) {
	t := p.cur()
	if t.Type != tt {
		return t, p.errf(t, "expected %s", what)
	}
	p.advance()
	return t, nil
}

func (p *parser) errf(t token, format string, args ...any) error {
	if p.quiet {
		return fallbackError{}
	}
	return p.errAt(t, sprintf(format, args...)+" near "+p.describe(t))
}

// errAt returns the syntax error msg at the token t.
func (p *parser) errAt(t token, msg string) error {
	if p.quiet {
		return fallbackError{}
	}
	return newSyntaxError(p.src, t.pos, msg)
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
	start := p.pos
	var with []*CTE
	if p.isKw(kwWith) {
		var err error
		with, err = p.parseWith()
		if err != nil {
			return nil, err
		}
	}
	p.stmtStart = start // A CTE body is a statement too, and sets this.
	switch {
	case p.isKw(kwSelect), p.isKw(kwValues), p.isWord(wordTable), p.tokType() == TokenLParen:
		// A statement may be a SELECT, a bare VALUES list, the "TABLE name"
		// shorthand, or a parenthesised set-operation select.
		s, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		return s, p.setWith(s, with)
	case p.isKw(kwInsert):
		return p.parseInsert(with)
	case p.isKw(kwUpdate):
		return p.parseUpdate(with)
	case p.isKw(kwDelete):
		return p.parseDelete(with)
	case p.isKw(kwCreate):
		return p.orRaw(p.create)
	case p.isKw(kwAlter):
		return p.orRaw(p.alter)
	case p.isKw(kwDrop):
		return p.orRaw(p.drop)
	}
	if word := p.firstWord(); word != "" {
		return p.parseUtility(word, with)
	}
	return nil, p.errf(p.cur(), "expected a statement (SELECT/INSERT/UPDATE/DELETE/CREATE/ALTER/DROP)")
}

// setWith attaches the WITH clause in front of the query s.
func (p *parser) setWith(s *SelectStmt, with []*CTE) error {
	if with == nil {
		return nil
	}
	if s.With != nil {
		return p.errf(p.cur(), "multiple WITH clauses are not allowed")
	}
	s.With = with
	return nil
}

// parseRawStmt consumes a recognised but unmodelled statement up to (not
// including) the top-level statement terminator, validating that delimiters are
// balanced, and preserves the verbatim SQL.
func (p *parser) parseRawStmt() (Stmt, error) {
	startTok := p.toks[p.stmtStart]
	kw := strings.ToUpper(p.text(&startTok))
	if startTok.kw == kwWith {
		kw = strings.ToUpper(p.curText()) // WITH ... MERGE
	}
	depth, block := 0, 0
scan:
	for !p.atEOF() {
		t := p.cur()
		if depth == 0 && block == 0 && t.Type == TokenSemicolon {
			break
		}
		block = p.rawBlock(block)
		switch t.Type {
		case TokenLParen, TokenLBracket:
			depth++
		case TokenRParen, TokenRBracket:
			if depth > 0 {
				depth--
			} else if p.cteDepth > 0 {
				break scan // the end of the CTE body
			}
		}
		p.advance()
	}
	end := len(p.src)
	if !p.atEOF() {
		end = p.cur().pos
	}
	sql := strings.TrimSpace(p.src[startTok.pos:end])
	return &RawStmt{keyword: kw, SQL: sql}, nil
}

// rawBlock returns the number of open BEGIN ATOMIC and CASE blocks after the
// current token, where block is the number before it. A semicolon in the body of
// an SQL function does not end the statement.
func (p *parser) rawBlock(block int) int {
	switch {
	case block == 0:
		if p.isWord("begin") && p.isWordAt(1, "atomic") {
			return 1
		}
	case p.isWord("case"):
		return block + 1
	case p.isWord("end"):
		return block - 1
	}
	return block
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
	if p.isColumnListAhead() {
		cte.Columns, err = p.parseNameList()
		if err != nil {
			return nil, err
		}
	}
	if !p.acceptKw(kwAs) {
		return nil, p.errf(p.cur(), "expected AS in WITH")
	}
	// Optional [NOT] MATERIALIZED hint.
	if p.acceptWord("materialized") {
		cte.Materialized = "MATERIALIZED"
	} else if p.acceptKw(kwNot) {
		err = p.expectWord("materialized")
		if err != nil {
			return nil, err
		}
		cte.Materialized = "NOT MATERIALIZED"
	}
	_, err = p.expectType(TokenLParen, "'(' before CTE body")
	if err != nil {
		return nil, err
	}
	p.cteDepth++
	cte.Stmt, err = p.parseStatement()
	if err != nil {
		return nil, err
	}
	p.cteDepth--
	_, err = p.expectType(TokenRParen, "')' after CTE body")
	if err != nil {
		return nil, err
	}
	// Optional SEARCH / CYCLE clauses on a recursive CTE — recognised and
	// preserved verbatim (not modelled), so deparse stays faithful.
	auxStart := p.cur().pos
	err = p.parseSearchCycle()
	if err != nil {
		return nil, err
	}
	if end := p.cur().pos; end > auxStart {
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
	if p.tokType() != TokenLParen || !isName(p.peek()) {
		return false
	}
	return !p.isWordAt(1, wordTable) && (p.peek().kw != kwValues || p.toks[min(p.pos+2, len(p.toks)-1)].Type != TokenLParen)
}

// ---------------------------------------------------------------------------
// SELECT
// ---------------------------------------------------------------------------

// parseSelect parses a full select expression: set operations with correct
// precedence (INTERSECT binds tighter than UNION/EXCEPT) followed by a single
// trailing ORDER BY / LIMIT / OFFSET that applies to the whole expression.
func (p *parser) parseSelect() (*SelectStmt, error) {
	// A WITH clause may lead a select expression anywhere it appears (subqueries,
	// set-op operands, LATERAL items), not only at statement top level.
	err := p.enter()
	if err != nil {
		return nil, err
	}
	var with []*CTE
	if p.isKw(kwWith) {
		with, err = p.parseWith()
		if err != nil {
			return nil, err
		}
	}
	first, err := p.parseSelectPrimary()
	if err != nil {
		return nil, err
	}
	node, err := p.parseSelectFrom(first)
	if err != nil {
		return nil, err
	}
	p.leave() // Only the success path: an error discards the parser.
	return node, p.setWith(node, with)
}

// parseSelectFrom parses the rest of a select expression after its first
// operand: the set operations and the trailing clauses.
func (p *parser) parseSelectFrom(first *SelectStmt) (*SelectStmt, error) {
	node, err := p.parseUnionExpr(first)
	if err != nil {
		return nil, err
	}
	// The tail binds to the entire (possibly set-op) expression, not to the
	// last operand, matching PostgreSQL.
	return node, p.parseTail(node)
}

// parseUnionExpr handles the lowest-precedence set operators, UNION and EXCEPT,
// left-associatively. Its first operand is already parsed.
func (p *parser) parseUnionExpr(first *SelectStmt) (*SelectStmt, error) {
	left, err := p.parseIntersectExpr(first)
	if err != nil {
		return nil, err
	}
	mark := p.depth
	for {
		op := SetOpUnion
		if p.isKw(kwExcept) {
			op = SetOpExcept
		} else if !p.isKw(kwUnion) {
			p.leaveTo(mark)
			return left, nil
		}
		all, err := p.parseSetOperator()
		if err != nil {
			return nil, err
		}
		right, err := p.parseSelectPrimary()
		if err != nil {
			return nil, err
		}
		right, err = p.parseIntersectExpr(right)
		if err != nil {
			return nil, err
		}
		left = &SelectStmt{SetOp: op, SetAll: all, Left: left, Right: right}
	}
}

// parseSetOperator consumes a set operator with its optional ALL or DISTINCT. It
// adds one level of depth, for the node that the operator makes.
func (p *parser) parseSetOperator() (all bool, err error) {
	err = p.enter()
	if err != nil {
		return false, err
	}
	p.advance() // UNION, EXCEPT or INTERSECT
	all = p.acceptKw(kwAll)
	if !all {
		p.acceptKw(kwDistinct)
	}
	return all, nil
}

// parseIntersectExpr handles INTERSECT, which binds tighter than UNION/EXCEPT.
// Its first operand is already parsed.
func (p *parser) parseIntersectExpr(left *SelectStmt) (*SelectStmt, error) {
	mark := p.depth
	for p.isKw(kwIntersect) {
		all, err := p.parseSetOperator()
		if err != nil {
			return nil, err
		}
		right, err := p.parseSelectPrimary()
		if err != nil {
			return nil, err
		}
		left = &SelectStmt{SetOp: SetOpIntersect, SetAll: all, Left: left, Right: right}
	}
	p.leaveTo(mark)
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
	if p.isWord(wordTable) {
		p.advance()
		name, err := p.parseTarget()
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
		err = p.parseInto(s)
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

// parseInto parses the target after INTO: [TEMP|UNLOGGED] [TABLE] name.
func (p *parser) parseInto(s *SelectStmt) error {
	if !p.acceptWord("local") {
		p.acceptWord("global")
	}
	if p.acceptWord("temporary") || p.acceptWord("temp") {
		s.IntoKind = IntoTemporary
	} else if p.acceptWord("unlogged") {
		s.IntoKind = IntoUnlogged
	}
	p.acceptWord(wordTable)
	var err error
	s.Into, err = p.parseQualified()
	return err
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
		s.GroupDistinct = p.acceptKw(kwDistinct)
		if !s.GroupDistinct {
			p.acceptKw(kwAll)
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

// parseTail parses the trailing ORDER BY / LIMIT / OFFSET shared by selects, and
// the locking clauses. PostgreSQL accepts the limit clauses in any order.
func (p *parser) parseTail(s *SelectStmt) error {
	if p.isKw(kwOrder) {
		p.advance()
		if s.OrderBy != nil {
			return p.errf(p.cur(), "multiple ORDER BY clauses are not allowed")
		}
		if !p.acceptKw(kwBy) {
			return p.errf(p.cur(), "expected BY after ORDER")
		}
		var err error
		s.OrderBy, err = p.parseOrderList()
		if err != nil {
			return err
		}
	}
	for p.queryContinues() {
		var err error
		switch {
		case p.isKw(kwLimit):
			err = p.parseLimit(s)
		case p.isKw(kwOffset):
			err = p.parseOffset(s)
		case p.isIdent(wordFetch):
			err = p.parseFetch(s)
		case p.acceptWords("for", "read", "only"):
		case p.isIdent("for"):
			// Row-level locking: FOR UPDATE|SHARE|... [OF t,...] [NOWAIT|SKIP LOCKED].
			var lc LockClause
			lc, err = p.parseLockClause()
			s.Locking = append(s.Locking, lc)
		default:
			return nil // a set operation or a second ORDER BY, which the caller rejects
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// parseLimit parses LIMIT count, or LIMIT ALL, which is no limit.
func (p *parser) parseLimit(s *SelectStmt) error {
	p.advance() // LIMIT
	if s.Limit != nil {
		return p.errf(p.cur(), "multiple LIMIT clauses are not allowed")
	}
	if p.acceptKw(kwAll) {
		return nil
	}
	var err error
	s.Limit, err = p.parseExpr()
	return err
}

// parseOffset parses OFFSET count [ROW|ROWS].
func (p *parser) parseOffset(s *SelectStmt) error {
	p.advance() // OFFSET
	if s.Offset != nil {
		return p.errf(p.cur(), "multiple OFFSET clauses are not allowed")
	}
	var err error
	s.Offset, err = p.parseExpr()
	if err != nil {
		return err
	}
	if !p.acceptWord("rows") {
		p.acceptWord("row")
	}
	return nil
}

// parseFetch parses FETCH FIRST|NEXT [count] ROW|ROWS ONLY|WITH TIES. Without a
// count, the limit is one row.
func (p *parser) parseFetch(s *SelectStmt) error {
	p.advance() // FETCH
	if s.Limit != nil {
		return p.errf(p.cur(), "multiple LIMIT clauses are not allowed")
	}
	if !p.acceptWord("first") {
		p.acceptWord("next")
	}
	if p.acceptWord("row") || p.acceptWord("rows") {
		s.Limit = p.newLiteral(LitInt, "1")
	} else {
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
		s.WithTies = true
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
		lc.Strength = sqlUpdate
	case p.isIdent("share"):
		p.advance()
		lc.Strength = "SHARE"
	case p.isIdent("key"):
		p.advance()
		p.acceptWord("share")
		lc.Strength = "KEY SHARE"
	case p.isIdent("no"):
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
	case p.peek().Type == TokenLParen && p.isIdent("rollup"):
		kind = "ROLLUP"
	case p.peek().Type == TokenLParen && p.isIdent("cube"):
		kind = "CUBE"
	case p.isIdent("grouping") && p.isWordAt(1, "sets"):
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
	if p.atSelectListEnd() {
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
		p.slabs.exprs.left--
	}
	return pop(&p.scratch.items, base), nil
}

// atSelectListEnd reports whether the current token cannot start a target, so
// that the target list before it is empty.
func (p *parser) atSelectListEnd() bool {
	switch p.tokType() {
	case TokenEOF, TokenSemicolon, TokenRParen:
		return true
	}
	switch p.toks[p.pos].kw {
	case kwFrom, kwInto, kwWhere, kwGroup, kwHaving, kwReturning:
		return true
	}
	return p.queryContinues()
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
			return p.identText(t), true, nil
		}
		return "", false, p.errf(t, "expected alias")
	}
	// A bare name that does not start a clause acts as an alias.
	t := &p.toks[p.pos]
	if !bareLabel(t.kw) || t.kw == kwNone && (t.Type != TokenIdent || p.startsClause(t) && !p.isIdent("natural")) {
		return "", false, nil
	}
	return p.identText(p.advance()), true, nil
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
	return popTo(&p.slabs.froms, &p.scratch.tables, base), nil
}

// parseTableExpr parses a table primary followed by any join chain.
func (p *parser) parseTableExpr() (TableExpr, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	left, err := p.parseTablePrimary()
	if err != nil {
		return nil, err
	}
	left, err = p.parseJoinChain(left)
	p.leave()
	return left, err
}

// parseJoinChain parses the joins after the table left.
func (p *parser) parseJoinChain(left TableExpr) (TableExpr, error) {
	mark := p.depth
	for p.isJoinStart() {
		natural := p.isIdent("natural")
		if natural {
			p.advance()
		}
		jk, ok := p.peekJoinKind()
		if !ok {
			return nil, p.errf(p.cur(), "expected JOIN after NATURAL")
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
	p.leaveTo(mark)
	return left, nil
}

// isJoinStart reports whether a join starts at the current token.
func (p *parser) isJoinStart() bool {
	switch p.toks[p.pos].kw {
	case kwJoin, kwInner, kwCross, kwLeft, kwRight, kwFull:
		return true
	}
	return p.isIdent("natural")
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
	// a JOIN b JOIN c ON x ON y: a join before the condition of this one belongs
	// to its right side.
	if p.isJoinStart() {
		je.Right, err = p.parseJoinChain(je.Right)
		if err != nil {
			return err
		}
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
			it.UsingOp, err = p.parseUsingOperator()
			if err != nil {
				return nil, err
			}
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

// parseUsingOperator parses the operator after ORDER BY x USING.
func (p *parser) parseUsingOperator() (string, error) {
	if p.isWord(wordOperator) && p.peek().Type == TokenLParen {
		return p.parseOperatorName()
	}
	op := p.cur()
	if !isOperator(op.Type) {
		return "", p.errf(op, "expected an operator after USING")
	}
	p.advance()
	return p.text(&op), nil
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
	start := p.cur().pos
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
			err = p.skipColumnType()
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
	return names, p.src[start : rparen.pos+1], nil
}

// skipColumnType consumes type [COLLATE collation].
func (p *parser) skipColumnType() error {
	_, err := p.parseTypeName()
	if err == nil && p.acceptWord(wordCollate) {
		_, err = p.parseCollationName()
	}
	return err
}

func (p *parser) parseExprList() ([]Expr, error) {
	first, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return p.parseMoreExprs(first)
}

// parseMoreExprs parses [, expr]* after the expression first, and returns the
// whole list.
func (p *parser) parseMoreExprs(first Expr) ([]Expr, error) {
	base := len(p.scratch.exprs)
	p.scratch.exprs = append(p.scratch.exprs, first)
	for p.acceptType(TokenComma) {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.scratch.exprs = append(p.scratch.exprs, e)
	}
	return p.popExprs(base), nil
}

// parseIdent reads one identifier (quoted or bare). Quoted identifiers keep
// their original case; bare identifiers are returned verbatim.
func (p *parser) parseIdent(what string) (string, error) {
	t := p.cur()
	if !isName(&t) {
		return "", p.errf(t, "expected %s", what)
	}
	p.advance()
	return p.identText(t), nil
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
	return p.identText(t), nil
}

// identText strips surrounding double quotes from a quoted identifier.
func (p *parser) identText(t token) string {
	v := p.text(&t)
	if t.plain {
		return v
	}
	if len(v) >= 2 && v[0] == '"' {
		return strings.ReplaceAll(v[1:len(v)-1], `""`, `"`)
	}
	if len(v) > 2 && v[1] == '&' {
		body, esc := splitUnicode(v)
		s, _ := decodeUnicode(body, esc) // The lexer rejects an invalid escape.
		return s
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

func (p *parser) describe(t token) string {
	if t.Type == TokenEOF {
		return "end of input"
	}
	return strconv.Quote(p.text(&t))
}

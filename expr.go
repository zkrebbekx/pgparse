package pgparse

import (
	"strconv"
	"strings"
)

// parseExpr is the expression entry point. Precedence is encoded by the call
// chain: OR → AND → NOT → comparison → additive → multiplicative → unary →
// postfix → primary (low to high binding). A depth guard prevents stack
// overflow on pathologically nested input.
func (p *parser) parseExpr() (Expr, error) {
	// Manual depth accounting (no defer) keeps this hot path cheap; on a panic
	// the whole parser is discarded, so a missed decrement is harmless.
	p.depth++
	if p.depth > maxNestingDepth {
		p.depth--
		return nil, newSyntaxError(p.src, p.cur().Pos, "maximum nesting depth exceeded")
	}
	e, err := p.parseOr()
	p.depth--
	return e, err
}

func (p *parser) parseOr() (Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	// mark restores the depth this chain adds once it is complete, so sibling
	// expressions do not inherit it. Only the success path needs restoring: on an
	// error the whole parser is discarded, so a leftover increment is harmless.
	mark := p.depth
	for p.acceptKw(kwOr) {
		if err := p.enter(); err != nil {
			return nil, err
		}
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: "OR", Left: left, Right: right}
	}
	p.depth = mark
	return left, nil
}

func (p *parser) parseAnd() (Expr, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	for p.acceptKw(kwAnd) {
		if err := p.enter(); err != nil {
			return nil, err
		}
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: "AND", Left: left, Right: right}
	}
	p.depth = mark
	return left, nil
}

func (p *parser) parseNot() (Expr, error) {
	if p.isKw(kwNot) {
		p.advance()
		// NOT recurses into itself; guard the depth so NOT … cannot
		// overflow the stack (an unrecoverable crash).
		if err := p.enter(); err != nil {
			return nil, err
		}
		operand, err := p.parseNot()
		p.leave()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "NOT", Operand: operand}, nil
	}
	return p.parseComparison()
}

// compOp returns the SQL text of a comparison operator token.
func compOp(t TokenType) (string, bool) {
	switch t {
	case TokenEq:
		return "=", true
	case TokenNeq:
		return "<>", true
	case TokenLt:
		return "<", true
	case TokenLte:
		return "<=", true
	case TokenGt:
		return ">", true
	case TokenGte:
		return ">=", true
	}
	return "", false
}

func (p *parser) parseComparison() (Expr, error) {
	left, err := p.parseOtherOp()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	for {
		// Each pass that consumes an operator nests one level deeper; bound it so
		// a chain cannot build a tree too deep for recursive consumers.
		err = p.enter()
		if err != nil {
			return nil, err
		}
		var done bool
		left, done, err = p.comparisonStep(left)
		if err != nil {
			return nil, err
		}
		if done {
			p.depth = mark
			return left, nil
		}
	}
}

// comparisonStep applies the comparison operator that follows left, if any.
// done is true when no comparison operator follows.
func (p *parser) comparisonStep(left Expr) (next Expr, done bool, err error) {
	if op, ok := compOp(p.cur().Type); ok {
		p.advance()
		if p.isKw(kwAny) || p.isKw(kwSome) || p.isKw(kwAll) {
			next, err = p.parseAnyAll(op, left)
			return next, false, err
		}
		var right Expr
		right, err = p.parseOtherOp()
		if err != nil {
			return nil, false, err
		}
		return &BinaryExpr{Op: op, Left: left, Right: right}, false, nil
	}
	if p.isKw(kwIs) {
		next, err = p.parseIsTail(left)
		return next, false, err
	}
	// optional NOT prefixing IN / BETWEEN / LIKE / ILIKE
	not := false
	if p.isKw(kwNot) {
		n := p.next()
		if n.Type != TokenKeyword || (n.kw != kwIn && n.kw != kwBetween && n.kw != kwLike && n.kw != kwILike) {
			return left, true, nil
		}
		p.advance()
		not = true
	}
	switch {
	case p.isKw(kwIn):
		next, err = p.parseInTail(left, not)
	case p.isKw(kwBetween):
		next, err = p.parseBetweenTail(left, not)
	case p.isKw(kwLike):
		p.advance()
		next, err = p.parseLikeTail(left, not, false)
	case p.isKw(kwILike):
		p.advance()
		next, err = p.parseLikeTail(left, not, true)
	default:
		if not {
			return nil, false, p.errf(p.cur(), "expected IN/BETWEEN/LIKE after NOT")
		}
		return left, true, nil
	}
	return next, false, err
}

func (p *parser) parseIsTail(left Expr) (Expr, error) {
	p.advance() // IS
	not := p.acceptKw(kwNot)
	switch {
	case p.acceptKw(kwNull):
		return &IsExpr{Expr: left, Not: not, Kind: LitNull}, nil
	case p.acceptKw(kwTrue):
		return &IsExpr{Expr: left, Not: not, Kind: LitBool, Bool: true}, nil
	case p.acceptKw(kwFalse):
		return &IsExpr{Expr: left, Not: not, Kind: LitBool, Bool: false}, nil
	case p.acceptKw(kwDistinct):
		if !p.acceptKw(kwFrom) {
			return nil, p.errf(p.cur(), "expected FROM after IS DISTINCT")
		}
		right, err := p.parseOtherOp()
		if err != nil {
			return nil, err
		}
		return &IsDistinctExpr{Left: left, Right: right, Not: not}, nil
	}
	return nil, p.errf(p.cur(), "expected NULL/TRUE/FALSE/DISTINCT after IS")
}

// parseArray parses ARRAY[...] or ARRAY(subquery), the ARRAY keyword consumed.
func (p *parser) parseArray() (Expr, error) {
	p.advance() // ARRAY
	if p.cur().Type == TokenLBracket {
		return p.parseArrayBrackets()
	}
	if _, err := p.expectType(TokenLParen, "'[' or '(' after ARRAY"); err != nil {
		return nil, err
	}
	sub, err := p.parseSelect()
	if err != nil {
		return nil, err
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return &ArrayExpr{Subquery: sub}, nil
}

// parseArrayBrackets parses a "[...]" array literal whose elements may be nested
// "[...]" sub-arrays (multidimensional arrays).
func (p *parser) parseArrayBrackets() (Expr, error) {
	// Nested "[[[ …" recurses here; guard the depth to avoid a stack overflow.
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	p.advance() // [
	a := &ArrayExpr{}
	if p.cur().Type != TokenRBracket {
		els, err := p.parseArrayElements()
		if err != nil {
			return nil, err
		}
		a.Elements = els
	}
	if _, err := p.expectType(TokenRBracket, "']' to close array"); err != nil {
		return nil, err
	}
	return a, nil
}

// parseArrayElements parses elem [, elem]* inside ARRAY[...], where an element
// may itself be a "[...]" sub-array.
func (p *parser) parseArrayElements() ([]Expr, error) {
	var els []Expr
	for {
		var el Expr
		var err error
		if p.cur().Type == TokenLBracket {
			el, err = p.parseArrayBrackets()
		} else {
			el, err = p.parseExpr()
		}
		if err != nil {
			return nil, err
		}
		els = append(els, el)
		if !p.acceptType(TokenComma) {
			return els, nil
		}
	}
}

func (p *parser) parseInTail(left Expr, not bool) (Expr, error) {
	p.advance() // IN
	if _, err := p.expectType(TokenLParen, "'(' after IN"); err != nil {
		return nil, err
	}
	in := &InExpr{Expr: left, Not: not}
	if p.isKw(kwSelect) || p.isKw(kwWith) {
		sub, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		in.Subquery = sub
	} else {
		list, err := p.parseExprList()
		if err != nil {
			return nil, err
		}
		in.List = list
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return in, nil
}

func (p *parser) parseBetweenTail(left Expr, not bool) (Expr, error) {
	p.advance() // BETWEEN
	low, err := p.parseOtherOp()
	if err != nil {
		return nil, err
	}
	if !p.acceptKw(kwAnd) {
		return nil, p.errf(p.cur(), "expected AND in BETWEEN")
	}
	high, err := p.parseOtherOp()
	if err != nil {
		return nil, err
	}
	return &BetweenExpr{Expr: left, Not: not, Low: low, High: high}, nil
}

func (p *parser) parseLikeTail(left Expr, not, ilike bool) (Expr, error) {
	pat, err := p.parseOtherOp()
	if err != nil {
		return nil, err
	}
	return &LikeExpr{Expr: left, Pattern: pat, Not: not, ILike: ilike}, nil
}

// parseOtherOp handles PostgreSQL's open operator class (JSON/array/bitwise/
// regex operators plus ||), which binds tighter than comparison but looser than
// arithmetic. All such operators are left-associative.
func (p *parser) parseOtherOp() (Expr, error) {
	left, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	for p.cur().Type == TokenOp || p.cur().Type == TokenConcat {
		err = p.enter()
		if err != nil {
			return nil, err
		}
		op := p.advance().Val
		if p.isKw(kwAny) || p.isKw(kwSome) || p.isKw(kwAll) {
			left, err = p.parseAnyAll(op, left)
			if err != nil {
				return nil, err
			}
			continue
		}
		right, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
	p.depth = mark
	return left, nil
}

// parseAnyAll parses the right-hand "ANY/SOME/ALL (array | subquery)" of a
// quantified comparison, the operator already consumed.
func (p *parser) parseAnyAll(op string, left Expr) (Expr, error) {
	isAny := p.isKw(kwAny) || p.isKw(kwSome)
	p.advance() // ANY/SOME/ALL
	if _, err := p.expectType(TokenLParen, "'(' after ANY/ALL"); err != nil {
		return nil, err
	}
	var right Expr
	if p.isKw(kwSelect) || p.isKw(kwWith) || p.cur().Type == TokenLParen {
		sub, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		right = &SubqueryExpr{Select: sub}
	} else {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		right = e
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return &AnyAllExpr{Op: op, Any: isAny, Left: left, Right: right}, nil
}

func (p *parser) parseAdditive() (Expr, error) {
	left, err := p.parseMultiplicative()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	for {
		var op string
		switch p.cur().Type {
		case TokenPlus:
			op = "+"
		case TokenMinus:
			op = "-"
		default:
			p.depth = mark
			return left, nil
		}
		if err := p.enter(); err != nil {
			return nil, err
		}
		p.advance()
		right, err := p.parseMultiplicative()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
}

func (p *parser) parseMultiplicative() (Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	for {
		var op string
		switch p.cur().Type {
		case TokenStar:
			op = "*"
		case TokenSlash:
			op = "/"
		case TokenPercent:
			op = "%"
		case TokenCaret:
			op = "^"
		default:
			p.depth = mark
			return left, nil
		}
		if err := p.enter(); err != nil {
			return nil, err
		}
		p.advance()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
}

func (p *parser) parseUnary() (Expr, error) {
	var op string
	switch {
	case p.cur().Type == TokenMinus:
		op = "-"
	case p.cur().Type == TokenPlus:
		op = "+"
	case p.cur().Type == TokenOp && p.cur().Val == "~":
		// Prefix bitwise NOT (the same token is the infix regex-match operator,
		// disambiguated by position).
		op = "~"
	default:
		return p.parsePostfix()
	}
	p.advance()
	// Prefix operators recurse into parseUnary; guard the depth so a run of
	// "- - - …" / "~ ~ ~ …" cannot overflow the stack (an unrecoverable crash).
	if err := p.enter(); err != nil {
		return nil, err
	}
	operand, err := p.parseUnary()
	p.leave()
	if err != nil {
		return nil, err
	}
	if op == "+" {
		return operand, nil // unary plus is a no-op
	}
	return &UnaryExpr{Op: op, Operand: operand}, nil
}

// parsePostfix handles trailing :: casts and array subscripts a[i] / a[lo:hi]
// (both left-associative, highest binding).
func (p *parser) parsePostfix() (Expr, error) {
	e, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	mark := p.depth
	for {
		// Each postfix suffix (::cast, [subscript], .field, COLLATE) nests one
		// level deeper; bound the chain so it cannot outgrow recursive consumers.
		err = p.enter()
		if err != nil {
			return nil, err
		}
		var done bool
		e, done, err = p.postfixStep(e)
		if err != nil {
			return nil, err
		}
		if done {
			p.depth = mark
			return e, nil
		}
	}
}

// postfixStep applies the postfix suffix that follows e, if any. done is true
// when no suffix follows.
func (p *parser) postfixStep(e Expr) (next Expr, done bool, err error) {
	if p.isWord("collate") {
		p.advance()
		var coll string
		coll, err = p.parseCollationName()
		if err != nil {
			return nil, false, err
		}
		return &CollateExpr{Expr: e, Collation: coll}, false, nil
	}
	switch p.cur().Type {
	case TokenCast:
		p.advance()
		var typ string
		typ, err = p.parseTypeName()
		if err != nil {
			return nil, false, err
		}
		return &CastExpr{Expr: e, Type: typ}, false, nil
	case TokenLBracket:
		next, err = p.parseSubscript(e)
		return next, false, err
	case TokenDot:
		// Field selection on a complex expression: (x).f, arr[1].f, f().f.
		p.advance()
		if p.cur().Type == TokenStar {
			p.advance()
			return &FieldExpr{Expr: e, Field: "*"}, false, nil
		}
		var field string
		field, err = p.parseAttrName("field name after '.'")
		if err != nil {
			return nil, false, err
		}
		return &FieldExpr{Expr: e, Field: field}, false, nil
	}
	return e, true, nil
}

// parseCollationName reads a (possibly schema-qualified, possibly quoted)
// collation name, returning it as written.
func (p *parser) parseCollationName() (string, error) {
	t := p.cur()
	if t.Type != TokenIdent {
		return "", p.errf(t, "expected a collation name")
	}
	p.advance()
	var name strings.Builder
	name.WriteString(t.Val)
	for p.cur().Type == TokenDot {
		p.advance()
		name.WriteString("." + p.advance().Val)
	}
	return name.String(), nil
}

// parseSubscript parses one [i] or [lo:hi] suffix. Either slice bound may be
// omitted (a[:hi], a[lo:]).
func (p *parser) parseSubscript(base Expr) (Expr, error) {
	p.advance() // [
	sub := &SubscriptExpr{Base: base}
	if p.cur().Type != TokenColon && p.cur().Type != TokenRBracket {
		lo, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		sub.Lower = lo
	}
	if p.acceptType(TokenColon) {
		sub.Slice = true
		if p.cur().Type != TokenRBracket {
			hi, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			sub.Upper = hi
		}
	}
	if _, err := p.expectType(TokenRBracket, "']' to close subscript"); err != nil {
		return nil, err
	}
	return sub, nil
}

func (p *parser) parsePrimary() (Expr, error) {
	// parsePrimary is the single choke point every expression atom passes
	// through, so charging the node budget here bounds the whole tree's size
	// (and, with it, memory-amplifying input like a giant VALUES or IN list).
	if err := p.countNode(); err != nil {
		return nil, err
	}
	t := p.cur()
	switch t.Type {
	case TokenNumber:
		p.advance()
		return numberLiteral(t.Val), nil
	case TokenString:
		p.advance()
		return &Literal{Kind: LitString, Val: unquoteString(t.Val)}, nil
	case TokenParam:
		p.advance()
		n, _ := strconv.Atoi(t.Val[1:])
		return &Param{Num: n}, nil
	case TokenStar:
		p.advance()
		return &Star{}, nil
	case TokenLParen:
		return p.parseParenOrSubquery()
	case TokenKeyword:
		return p.parseKeywordPrimary(t)
	case TokenIdent:
		return p.parseNameOrCall()
	}
	return nil, p.errf(t, "unexpected token in expression")
}

func (p *parser) parseParenOrSubquery() (Expr, error) {
	p.advance() // (
	if p.isKw(kwSelect) || p.isKw(kwWith) {
		sub, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectType(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		return &SubqueryExpr{Select: sub}, nil
	}
	inner, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	// A comma turns the parenthesised group into a row/tuple constructor.
	if p.cur().Type == TokenComma {
		elems := []Expr{inner}
		for p.acceptType(TokenComma) {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			elems = append(elems, e)
		}
		if _, err := p.expectType(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		return &RowExpr{Elements: elems}, nil
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return &ParenExpr{Expr: inner}, nil
}

func (p *parser) parseKeywordPrimary(t Token) (Expr, error) {
	switch t.kw {
	case kwNull:
		p.advance()
		return &Literal{Kind: LitNull, Val: "NULL"}, nil
	case kwTrue:
		p.advance()
		return &Literal{Kind: LitBool, Val: "true"}, nil
	case kwFalse:
		p.advance()
		return &Literal{Kind: LitBool, Val: "false"}, nil
	case kwCase:
		return p.parseCase()
	case kwCast:
		return p.parseCastFunc()
	case kwExists:
		p.advance()
		if _, err := p.expectType(TokenLParen, "'(' after EXISTS"); err != nil {
			return nil, err
		}
		sub, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectType(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		return &ExistsExpr{Select: sub}, nil
	case kwInterval:
		p.advance()
		s := p.cur()
		if s.Type != TokenString {
			return nil, p.errf(s, "expected string after INTERVAL")
		}
		p.advance()
		// Optional unit qualifier: INTERVAL '90' day, INTERVAL '1-2' year to month.
		for isIntervalUnit(p.cur()) {
			p.advance()
		}
		return &CastExpr{Expr: &Literal{Kind: LitString, Val: unquoteString(s.Val)}, Type: "interval"}, nil
	case kwArray:
		return p.parseArray()
	}
	return nil, p.errf(t, "unexpected keyword %q in expression", t.Val)
}

// parseCase parses both simple and searched CASE expressions.
func (p *parser) parseCase() (Expr, error) {
	p.advance() // CASE
	ce := &CaseExpr{}
	if !p.isKw(kwWhen) {
		op, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		ce.Operand = op
	}
	for p.acceptKw(kwWhen) {
		cond, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if !p.acceptKw(kwThen) {
			return nil, p.errf(p.cur(), "expected THEN in CASE")
		}
		res, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		ce.Whens = append(ce.Whens, CaseWhen{Cond: cond, Result: res})
	}
	if p.acceptKw(kwElse) {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		ce.Else = e
	}
	if !p.acceptKw(kwEnd) {
		return nil, p.errf(p.cur(), "expected END to close CASE")
	}
	return ce, nil
}

func (p *parser) parseCastFunc() (Expr, error) {
	p.advance() // CAST
	if _, err := p.expectType(TokenLParen, "'(' after CAST"); err != nil {
		return nil, err
	}
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if !p.acceptKw(kwAs) {
		return nil, p.errf(p.cur(), "expected AS in CAST")
	}
	typ, err := p.parseTypeName()
	if err != nil {
		return nil, err
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return &CastExpr{Expr: e, Type: typ}, nil
}

// parseNameOrCall parses a qualified name, a "table.*", or a function call.
func (p *parser) parseNameOrCall() (Expr, error) {
	// Gather the dotted name parts in a stack buffer first, then allocate the
	// AST slice exactly once. A qualified ref like t.col would otherwise cost a
	// 1-element slice plus an append-grow reallocation. parseCallTail only reads
	// the parts, so passing the stack-backed slice to it does not escape.
	var buf [4]string
	parts := append(buf[:0], identText(p.advance()))
	for p.cur().Type == TokenDot {
		p.advance()
		if p.cur().Type == TokenStar {
			p.advance()
			star := make([]string, len(parts)+1)
			copy(star, parts)
			star[len(parts)] = "*"
			return &ColumnRef{Parts: star}, nil
		}
		id, err := p.parseAttrName("name after '.'")
		if err != nil {
			return nil, err
		}
		parts = append(parts, id)
	}
	// Typed string literal: TYPE 'literal' (e.g. date '1998-12-01').
	if len(parts) == 1 && p.cur().Type == TokenString && isTypeWord(parts[0]) {
		s := p.advance()
		return &CastExpr{
			Expr: &Literal{Kind: LitString, Val: unquoteString(s.Val)},
			Type: strings.ToLower(parts[0]),
		}, nil
	}
	if p.cur().Type == TokenLParen {
		return p.parseCallTail(parts)
	}
	return &ColumnRef{Parts: cloneParts(parts)}, nil
}

// cloneParts returns a heap copy of the (possibly stack-backed) name parts,
// sized exactly, for storage in an AST node.
func cloneParts(parts []string) []string {
	out := make([]string, len(parts))
	copy(out, parts)
	return out
}

// parseCallTail parses the "( ... )" of a function call, given its name parts.
func (p *parser) parseCallTail(parts []string) (Expr, error) {
	fc := &FuncCall{}
	switch len(parts) {
	case 1:
		fc.Name = parts[0]
	case 2:
		fc.Schema, fc.Name = parts[0], parts[1]
	default:
		return nil, p.errf(p.cur(), "function name has too many qualifiers")
	}
	p.advance() // (
	err := p.parseCallArgs(fc)
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' after function arguments")
	if err != nil {
		return nil, err
	}
	// WITHIN GROUP (ORDER BY ...) for ordered-set aggregates.
	if identIs(p.cur(), "within") {
		p.advance()
		fc.WithinGroup, err = p.parseWithinGroup()
		if err != nil {
			return nil, err
		}
	}
	// FILTER (WHERE predicate).
	if identIs(p.cur(), "filter") {
		p.advance()
		fc.Filter, err = p.parseFilter()
		if err != nil {
			return nil, err
		}
	}
	if p.acceptKw(kwOver) {
		fc.Over, err = p.parseWindowSpec()
		if err != nil {
			return nil, err
		}
	}
	return fc, nil
}

// parseCallArgs parses the arguments of the call fc, up to its ')'.
func (p *parser) parseCallArgs(fc *FuncCall) error {
	switch {
	case fc.Schema == "" && isSpecialFunc(fc.Name):
		return p.parseSpecialArgs(fc)
	case p.cur().Type == TokenStar:
		p.advance()
		fc.Star = true
		return nil
	case p.cur().Type == TokenRParen:
		return nil
	}
	fc.Distinct = p.acceptKw(kwDistinct)
	p.acceptWord("variadic")
	var err error
	fc.Args, err = p.parseVariadicArgs()
	if err != nil {
		return err
	}
	// Aggregate ORDER BY: array_agg(x ORDER BY y DESC).
	if p.isKw(kwOrder) {
		p.advance()
		if !p.acceptKw(kwBy) {
			return p.errf(p.cur(), "expected BY after ORDER")
		}
		fc.OrderBy, err = p.parseOrderList()
	}
	return err
}

// parseWithinGroup parses the rest of WITHIN GROUP (ORDER BY ...).
func (p *parser) parseWithinGroup() ([]OrderItem, error) {
	if !p.acceptKw(kwGroup) {
		return nil, p.errf(p.cur(), "expected GROUP after WITHIN")
	}
	if _, err := p.expectType(TokenLParen, "'(' after WITHIN GROUP"); err != nil {
		return nil, err
	}
	if !p.isKw(kwOrder) {
		return nil, p.errf(p.cur(), "expected ORDER BY in WITHIN GROUP")
	}
	p.advance()
	if !p.acceptKw(kwBy) {
		return nil, p.errf(p.cur(), "expected BY after ORDER")
	}
	og, err := p.parseOrderList()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' to close WITHIN GROUP")
	if err != nil {
		return nil, err
	}
	return og, nil
}

// parseFilter parses the rest of FILTER (WHERE predicate).
func (p *parser) parseFilter() (Expr, error) {
	if _, err := p.expectType(TokenLParen, "'(' after FILTER"); err != nil {
		return nil, err
	}
	if !p.acceptKw(kwWhere) {
		return nil, p.errf(p.cur(), "expected WHERE in FILTER")
	}
	pred, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' to close FILTER")
	if err != nil {
		return nil, err
	}
	return pred, nil
}

// parseVariadicArgs parses a function argument list allowing a VARIADIC marker
// before any argument. Named-argument syntax (name => value) parses as an
// ordinary "=>" operator expression and needs no special handling here.
func (p *parser) parseVariadicArgs() ([]Expr, error) {
	var list []Expr
	for {
		p.acceptWord("variadic")
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		list = append(list, e)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return list, nil
}

func (p *parser) parseWindowSpec() (*WindowDef, error) {
	// OVER window_name — a reference to a named WINDOW definition.
	if p.cur().Type == TokenIdent {
		return &WindowDef{Ref: identText(p.advance())}, nil
	}
	if _, err := p.expectType(TokenLParen, "'(' or window name after OVER"); err != nil {
		return nil, err
	}
	w := &WindowDef{}
	// Optional base window name: OVER (w ORDER BY ...).
	if _, isFrame := frameMode(p.cur()); p.cur().Type == TokenIdent && !isFrame {
		w.Ref = identText(p.advance())
	}
	if p.isKw(kwPartition) {
		p.advance()
		if !p.acceptKw(kwBy) {
			return nil, p.errf(p.cur(), "expected BY after PARTITION")
		}
		parts, err := p.parseExprList()
		if err != nil {
			return nil, err
		}
		w.PartitionBy = parts
	}
	if p.isKw(kwOrder) {
		p.advance()
		if !p.acceptKw(kwBy) {
			return nil, p.errf(p.cur(), "expected BY after ORDER")
		}
		ord, err := p.parseOrderList()
		if err != nil {
			return nil, err
		}
		w.OrderBy = ord
	}
	// Optional frame clause: ROWS|RANGE|GROUPS ...
	if mode, ok := frameMode(p.cur()); ok {
		p.advance()
		frame, err := p.parseFrame(mode)
		if err != nil {
			return nil, err
		}
		w.Frame = frame
	}
	if _, err := p.expectType(TokenRParen, "')' to close OVER"); err != nil {
		return nil, err
	}
	return w, nil
}

// frameMode reports whether t introduces a frame clause (ROWS/RANGE/GROUPS),
// which are non-reserved words matched by text.
func frameMode(t Token) (string, bool) {
	if t.Type != TokenIdent {
		return "", false
	}
	switch strings.ToLower(t.Val) {
	case "rows":
		return "ROWS", true
	case "range":
		return "RANGE", true
	case "groups":
		return "GROUPS", true
	}
	return "", false
}

// parseFrameExtent parses the bounds of the frame f: start, or BETWEEN start
// AND end.
func (p *parser) parseFrameExtent(f *WindowFrame) error {
	between := p.acceptKw(kwBetween)
	start, err := p.parseFrameBound()
	if err != nil {
		return err
	}
	f.Start = start
	if !between {
		return nil
	}
	if !p.acceptKw(kwAnd) {
		return p.errf(p.cur(), "expected AND in frame BETWEEN")
	}
	end, err := p.parseFrameBound()
	if err != nil {
		return err
	}
	f.End = &end
	return nil
}

// parseFrame parses the body of a frame clause after the mode word, supporting
// both the single-bound form and BETWEEN start AND end.
func (p *parser) parseFrame(mode string) (*WindowFrame, error) {
	f := &WindowFrame{Mode: mode}
	if err := p.parseFrameExtent(f); err != nil {
		return nil, err
	}
	// Optional EXCLUDE clause — preserved verbatim so deparse stays faithful.
	if identIs(p.cur(), "exclude") {
		start := p.cur().Pos
		p.advance()
		switch {
		case identIs(p.cur(), "current"):
			p.advance()
			if identIs(p.cur(), "row") {
				p.advance()
			}
		case identIs(p.cur(), "no"):
			p.advance()
			p.acceptWord("others")
		case identIs(p.cur(), "ties"), identIs(p.cur(), "others"), p.isKw(kwGroup):
			p.advance()
		}
		f.Exclude = strings.TrimSpace(p.src[start:p.cur().Pos])
	}
	return f, nil
}

// parseFrameBound parses one frame endpoint: UNBOUNDED PRECEDING/FOLLOWING,
// CURRENT ROW, or "N PRECEDING/FOLLOWING".
func (p *parser) parseFrameBound() (FrameBound, error) {
	if identIs(p.cur(), "unbounded") {
		p.advance()
		if identIs(p.cur(), "preceding") {
			p.advance()
			return FrameBound{Kind: FrameUnboundedPreceding}, nil
		}
		if identIs(p.cur(), "following") {
			p.advance()
			return FrameBound{Kind: FrameUnboundedFollowing}, nil
		}
		return FrameBound{}, p.errf(p.cur(), "expected PRECEDING or FOLLOWING after UNBOUNDED")
	}
	if identIs(p.cur(), "current") {
		p.advance()
		if !identIs(p.cur(), "row") {
			return FrameBound{}, p.errf(p.cur(), "expected ROW after CURRENT")
		}
		p.advance()
		return FrameBound{Kind: FrameCurrentRow}, nil
	}
	// N PRECEDING / N FOLLOWING
	off, err := p.parseAdditive()
	if err != nil {
		return FrameBound{}, err
	}
	if identIs(p.cur(), "preceding") {
		p.advance()
		return FrameBound{Kind: FramePreceding, Offset: off}, nil
	}
	if identIs(p.cur(), "following") {
		p.advance()
		return FrameBound{Kind: FrameFollowing, Offset: off}, nil
	}
	return FrameBound{}, p.errf(p.cur(), "expected PRECEDING or FOLLOWING in frame bound")
}

// parseTypeName parses a single-token type name plus optional precision and
// array suffix, e.g. int, varchar(255), numeric(10,2), text[].
func (p *parser) parseTypeName() (string, error) {
	t := p.cur()
	if t.Type != TokenIdent && t.Type != TokenKeyword {
		return "", p.errf(t, "expected a type name")
	}
	p.advance()
	var b strings.Builder
	b.WriteString(strings.ToLower(t.Val))
	if p.cur().Type == TokenLParen {
		b.WriteByte('(')
		p.advance()
		first := true
		for p.cur().Type != TokenRParen && !p.atEOF() {
			if !first {
				b.WriteByte(',')
			}
			first = false
			b.WriteString(p.advance().Val)
			p.acceptType(TokenComma)
		}
		if _, err := p.expectType(TokenRParen, "')' in type modifier"); err != nil {
			return "", err
		}
		b.WriteByte(')')
	}
	for p.cur().Type == TokenLBracket {
		p.advance()
		p.acceptType(TokenRBracket)
		b.WriteString("[]")
	}
	return b.String(), nil
}

// numberLiteral classifies a numeric literal as int or float.
func numberLiteral(raw string) *Literal {
	if strings.ContainsAny(raw, ".eE") {
		return &Literal{Kind: LitFloat, Val: raw}
	}
	return &Literal{Kind: LitInt, Val: raw}
}

// unquoteString strips the surrounding quotes from a SQL string literal and
// collapses doubled quotes. Dollar-quoted bodies are returned verbatim.
func unquoteString(raw string) string {
	// Strip a string-literal prefix (E'...', B'...', X'...').
	if len(raw) >= 2 && isStringPrefix(raw[0]) && raw[1] == '\'' {
		raw = raw[1:]
	}
	if len(raw) >= 2 && raw[0] == '\'' {
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'")
	}
	if len(raw) >= 2 && raw[0] == '$' {
		// $tag$ body $tag$ — strip both tags
		if i := strings.IndexByte(raw[1:], '$'); i >= 0 {
			tag := raw[:i+2]
			return raw[len(tag) : len(raw)-len(tag)]
		}
	}
	return raw
}

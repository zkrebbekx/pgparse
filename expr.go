package pgparse

import (
	"strconv"
	"strings"
)

// prec is the binding strength of an infix operator. A higher value binds
// tighter. precNone marks a token that does not continue an expression.
type prec uint8

const (
	precNone  prec = iota
	precOr         // OR
	precAnd        // AND
	precNot        // prefix NOT; no infix operator has this level
	precCmp        // = <> < <= > >= IS IN BETWEEN LIKE ILIKE
	precOther      // || and the open operator class: JSON, array, bitwise, regex
	precAdd        // + -
	precMul        // * / % ^
	precUnary      // the operands of precMul
)

// parseExpr is the expression entry point. A depth guard prevents stack
// overflow on pathologically nested input.
func (p *parser) parseExpr() (Expr, error) {
	// Manual depth accounting (no defer) keeps this hot path cheap; on a panic
	// the whole parser is discarded, so a missed decrement is harmless.
	if err := p.enter(); err != nil {
		return nil, err
	}
	e, err := p.parseBinary(precOr)
	p.depth--
	return e, err
}

// parseBinary parses an operand and every infix operator after it that binds at
// least as tightly as lowest. This is precedence climbing: one loop replaces a
// chain of one function per level, so a plain operand costs one level check.
// All infix operators are left-associative.
func (p *parser) parseBinary(lowest prec) (Expr, error) {
	var left Expr
	var err error
	if lowest <= precNot && p.isKw(kwNot) {
		left, err = p.parseNot()
	} else {
		left, err = p.parseUnary()
	}
	if err != nil {
		return nil, err
	}
	// The levels in this loop only fall, because an operand takes every operator
	// that binds tighter. Each operator of one level adds a level of tree depth;
	// mark restores the depth when the level changes and when the chain ends, so
	// sibling expressions do not inherit it. An error discards the parser, so
	// only the success path restores the depth.
	mark, last := p.depth, precNone
	for {
		level := p.infixPrec()
		if level < lowest || level == precNone {
			p.depth = mark
			return left, nil
		}
		if level != last {
			p.depth, last = mark, level
		}
		err = p.enter()
		if err != nil {
			return nil, err
		}
		left, err = p.parseInfix(left, level)
		if err != nil {
			return nil, err
		}
	}
}

// parseNot parses NOT operand.
func (p *parser) parseNot() (Expr, error) {
	p.advance() // NOT
	// NOT recurses into itself; guard the depth so a run of NOTs cannot
	// overflow the stack (an unrecoverable crash).
	if err := p.enter(); err != nil {
		return nil, err
	}
	operand, err := p.parseBinary(precNot)
	p.leave()
	if err != nil {
		return nil, err
	}
	return &UnaryExpr{Op: "NOT", Operand: operand}, nil
}

// infixPrec returns the level of the current token as an infix operator, or
// precNone when it does not continue an expression.
func (p *parser) infixPrec() prec {
	t := &p.toks[p.pos]
	switch t.Type {
	case TokenKeyword:
		return p.keywordPrec(t.kw)
	case TokenEq, TokenNeq, TokenLt, TokenLte, TokenGt, TokenGte:
		return precCmp
	case TokenOp, TokenConcat:
		return precOther
	case TokenPlus, TokenMinus:
		return precAdd
	case TokenStar, TokenSlash, TokenPercent, TokenCaret:
		return precMul
	}
	return precNone
}

// keywordPrec returns the level of the current keyword kw as an infix operator.
func (p *parser) keywordPrec(kw keyword) prec {
	switch kw {
	case kwAnd:
		return precAnd
	case kwOr:
		return precOr
	case kwIs, kwIn, kwBetween, kwLike, kwILike:
		return precCmp
	case kwNot:
		// NOT continues an expression only as NOT IN/BETWEEN/LIKE/ILIKE.
		switch p.peek().kw {
		case kwIn, kwBetween, kwLike, kwILike:
			return precCmp
		}
	}
	return precNone
}

// parseInfix parses the operator at the current token, which has the given
// level, and its right side.
func (p *parser) parseInfix(left Expr, level prec) (Expr, error) {
	var op string
	switch level {
	case precOr:
		op = "OR"
	case precAnd:
		op = "AND"
	case precCmp:
		var ok bool
		op, ok = compOp(p.tokType())
		if !ok {
			return p.parsePredicate(left)
		}
	case precOther, precAdd, precMul:
		op = p.toks[p.pos].Val
	case precNone, precNot, precUnary:
		// infixPrec does not return these levels.
	}
	p.advance()
	if (level == precCmp || level == precOther) && p.isQuantifier() {
		return p.parseAnyAll(op, left)
	}
	right, err := p.parseBinary(level + 1)
	if err != nil {
		return nil, err
	}
	return p.newBinary(op, left, right), nil
}

// isQuantifier reports whether the current token is ANY, SOME or ALL.
func (p *parser) isQuantifier() bool {
	return p.isKw(kwAny) || p.isKw(kwSome) || p.isKw(kwAll)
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

// parsePredicate applies the keyword predicate that follows left:
// IS, or [NOT] IN/BETWEEN/LIKE/ILIKE.
func (p *parser) parsePredicate(left Expr) (Expr, error) {
	if p.isKw(kwIs) {
		return p.parseIsTail(left)
	}
	not := p.acceptKw(kwNot)
	switch {
	case p.isKw(kwIn):
		return p.parseInTail(left, not)
	case p.isKw(kwBetween):
		return p.parseBetweenTail(left, not)
	case p.acceptKw(kwLike):
		return p.parseLikeTail(left, not, false)
	case p.acceptKw(kwILike):
		return p.parseLikeTail(left, not, true)
	}
	return nil, p.errf(p.cur(), "expected IN/BETWEEN/LIKE after NOT")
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
		right, err := p.parseBinary(precOther)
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
	if p.tokType() == TokenLBracket {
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
	if p.tokType() != TokenRBracket {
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
	base := len(p.scratch.exprs)
	for {
		var el Expr
		var err error
		if p.tokType() == TokenLBracket {
			el, err = p.parseArrayBrackets()
		} else {
			el, err = p.parseExpr()
		}
		if err != nil {
			return nil, err
		}
		p.scratch.exprs = append(p.scratch.exprs, el)
		if !p.acceptType(TokenComma) {
			return p.popExprs(base), nil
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
	low, err := p.parseBinary(precOther)
	if err != nil {
		return nil, err
	}
	if !p.acceptKw(kwAnd) {
		return nil, p.errf(p.cur(), "expected AND in BETWEEN")
	}
	high, err := p.parseBinary(precOther)
	if err != nil {
		return nil, err
	}
	return &BetweenExpr{Expr: left, Not: not, Low: low, High: high}, nil
}

func (p *parser) parseLikeTail(left Expr, not, ilike bool) (Expr, error) {
	pat, err := p.parseBinary(precOther)
	if err != nil {
		return nil, err
	}
	return &LikeExpr{Expr: left, Pattern: pat, Not: not, ILike: ilike}, nil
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
	if p.isKw(kwSelect) || p.isKw(kwWith) || p.tokType() == TokenLParen {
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

func (p *parser) parseUnary() (Expr, error) {
	t := &p.toks[p.pos]
	// A prefix "~" is bitwise NOT. The same token is the infix regex-match
	// operator; the position tells them apart.
	if t.Type != TokenMinus && t.Type != TokenPlus && (t.Type != TokenOp || t.Val != "~") {
		return p.parsePostfix()
	}
	op := t.Val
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
	for p.isPostfix() {
		// Each postfix suffix (::cast, [subscript], .field, COLLATE) nests one
		// level deeper; bound the chain so it cannot outgrow recursive consumers.
		err = p.enter()
		if err != nil {
			return nil, err
		}
		e, err = p.parseSuffix(e)
		if err != nil {
			return nil, err
		}
	}
	p.depth = mark
	return e, nil
}

// isPostfix reports whether the current token starts a postfix suffix.
func (p *parser) isPostfix() bool {
	switch p.tokType() {
	case TokenCast, TokenLBracket, TokenDot:
		return true
	case TokenIdent:
		return p.isWord(wordCollate)
	}
	return false
}

// parseSuffix applies the postfix suffix that follows e.
func (p *parser) parseSuffix(e Expr) (Expr, error) {
	if p.tokType() == TokenLBracket {
		return p.parseSubscript(e)
	}
	switch p.advance().Type {
	case TokenCast:
		typ, err := p.parseTypeName()
		if err != nil {
			return nil, err
		}
		return &CastExpr{Expr: e, Type: typ}, nil
	case TokenDot:
		// Field selection on a complex expression: (x).f, arr[1].f, f().f.
		if p.acceptType(TokenStar) {
			return &FieldExpr{Expr: e, Field: "*"}, nil
		}
		field, err := p.parseAttrName("field name after '.'")
		if err != nil {
			return nil, err
		}
		return &FieldExpr{Expr: e, Field: field}, nil
	}
	coll, err := p.parseCollationName() // COLLATE
	if err != nil {
		return nil, err
	}
	return &CollateExpr{Expr: e, Collation: coll}, nil
}

// wordCollate starts a COLLATE suffix.
const wordCollate = "collate"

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
	for p.tokType() == TokenDot {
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
	if p.tokType() != TokenColon && p.tokType() != TokenRBracket {
		lo, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		sub.Lower = lo
	}
	if p.acceptType(TokenColon) {
		sub.Slice = true
		if p.tokType() != TokenRBracket {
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
		return p.newLiteral(numberKind(t.Val), t.Val), nil
	case TokenString:
		p.advance()
		return p.newLiteral(LitString, unquoteString(t.Val)), nil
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
	if p.tokType() == TokenComma {
		base := len(p.scratch.exprs)
		p.scratch.exprs = append(p.scratch.exprs, inner)
		for p.acceptType(TokenComma) {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			p.scratch.exprs = append(p.scratch.exprs, e)
		}
		if _, err := p.expectType(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		return &RowExpr{Elements: p.popExprs(base)}, nil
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
		return p.newLiteral(LitNull, "NULL"), nil
	case kwTrue:
		p.advance()
		return p.newLiteral(LitBool, "true"), nil
	case kwFalse:
		p.advance()
		return p.newLiteral(LitBool, "false"), nil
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
		return &CastExpr{Expr: p.newLiteral(LitString, unquoteString(s.Val)), Type: "interval"}, nil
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
	for p.tokType() == TokenDot {
		p.advance()
		if p.tokType() == TokenStar {
			p.advance()
			return p.newColumnRef(append(parts, "*")), nil
		}
		id, err := p.parseAttrName("name after '.'")
		if err != nil {
			return nil, err
		}
		parts = append(parts, id)
	}
	// Typed string literal: TYPE 'literal' (e.g. date '1998-12-01').
	if len(parts) == 1 && p.tokType() == TokenString && isTypeWord(parts[0]) {
		s := p.advance()
		return &CastExpr{
			Expr: p.newLiteral(LitString, unquoteString(s.Val)),
			Type: strings.ToLower(parts[0]),
		}, nil
	}
	if p.tokType() == TokenLParen {
		return p.parseCallTail(parts)
	}
	return p.newColumnRef(parts), nil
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
	case p.tokType() == TokenStar:
		p.advance()
		fc.Star = true
		return nil
	case p.tokType() == TokenRParen:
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
	base := len(p.scratch.exprs)
	for {
		p.acceptWord("variadic")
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

func (p *parser) parseWindowSpec() (*WindowDef, error) {
	// OVER window_name — a reference to a named WINDOW definition.
	if p.tokType() == TokenIdent {
		return &WindowDef{Ref: identText(p.advance())}, nil
	}
	if _, err := p.expectType(TokenLParen, "'(' or window name after OVER"); err != nil {
		return nil, err
	}
	w := &WindowDef{}
	// Optional base window name: OVER (w ORDER BY ...).
	if _, isFrame := frameMode(p.cur()); p.tokType() == TokenIdent && !isFrame {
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
	off, err := p.parseBinary(precAdd)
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
	name := strings.ToLower(t.Val)
	if p.tokType() != TokenLParen && p.tokType() != TokenLBracket {
		return name, nil
	}
	var b strings.Builder
	b.WriteString(name)
	if p.tokType() == TokenLParen {
		b.WriteByte('(')
		p.advance()
		first := true
		for p.tokType() != TokenRParen && !p.atEOF() {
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
	for p.tokType() == TokenLBracket {
		p.advance()
		p.acceptType(TokenRBracket)
		b.WriteString("[]")
	}
	return b.String(), nil
}

// numberKind classifies a numeric literal as int or float.
func numberKind(raw string) LiteralKind {
	for i := range len(raw) {
		if c := raw[i]; c == '.' || c == 'e' || c == 'E' {
			return LitFloat
		}
	}
	return LitInt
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

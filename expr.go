package pgparse

import (
	"strconv"
	"strings"
)

// prec is the binding strength of an infix operator. A higher value binds
// tighter. precNone marks a token that does not continue an expression.
type prec uint8

const (
	precNone    prec = iota
	precOr           // OR
	precAnd          // AND
	precNot          // prefix NOT; no infix operator has this level
	precIs           // IS ISNULL NOTNULL
	precCmp          // = <> < <= > >=
	precMatch        // IN BETWEEN LIKE ILIKE SIMILAR OVERLAPS
	precOther        // || and the open operator class: JSON, array, bitwise, regex
	precAdd          // + -
	precMul          // * / %
	precPow          // ^
	precAt           // AT TIME ZONE, AT LOCAL
	precCollate      // COLLATE
	precUnary        // the operands of precCollate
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
	case TokenIdent:
		return p.wordPrec(p.text(t))
	case TokenEq, TokenNeq, TokenLt, TokenLte, TokenGt, TokenGte:
		return precCmp
	case TokenOp, TokenConcat:
		return precOther
	case TokenPlus, TokenMinus:
		return precAdd
	case TokenStar, TokenSlash, TokenPercent:
		return precMul
	case TokenCaret:
		return precPow
	}
	return precNone
}

// wordPrec returns the level of the current identifier w as an infix operator.
// These words are not pgparse keywords, because most of them can also be names.
func (p *parser) wordPrec(w string) prec {
	switch len(w) {
	case len("at"):
		if wordEqual(w, "at") && (p.isWordAt(1, "local") || (p.isWordAt(1, "time") && p.isWordAt(2, "zone"))) {
			return precAt
		}
	case len("isnull"):
		if wordEqual(w, "isnull") {
			return precIs
		}
	case len(wordCollate): // and NOTNULL, SIMILAR
		switch {
		case wordEqual(w, wordCollate):
			return precCollate
		case wordEqual(w, "notnull"):
			return precIs
		case wordEqual(w, "similar") && p.isWordAt(1, "to"):
			return precMatch
		}
	case len(wordOperator): // and OVERLAPS
		if wordEqual(w, "overlaps") {
			return precMatch
		}
		if wordEqual(w, wordOperator) && p.peek().Type == TokenLParen {
			return precOther
		}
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
	case kwIs:
		return precIs
	case kwIn, kwBetween, kwLike, kwILike:
		return precMatch
	case kwNot:
		// NOT continues an expression only as NOT IN/BETWEEN/LIKE/ILIKE/SIMILAR.
		switch p.peek().kw {
		case kwIn, kwBetween, kwLike, kwILike:
			return precMatch
		}
		if p.isWordAt(1, "similar") && p.isWordAt(2, "to") {
			return precMatch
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
	case precIs, precMatch, precAt, precCollate:
		return p.parsePredicate(left)
	case precCmp:
		op, _ = compOp(p.tokType())
	case precOther:
		if p.tokType() == TokenIdent {
			var err error
			op, err = p.parseOperatorName()
			if err != nil {
				return nil, err
			}
			return p.parseOperand(op, left, level)
		}
		op = p.curText()
	case precAdd, precMul, precPow:
		op = p.curText()
	case precNone, precNot, precUnary:
		// infixPrec does not return these levels.
	}
	p.advance()
	return p.parseOperand(op, left, level)
}

// parseOperand parses the right side of the infix operator op.
func (p *parser) parseOperand(op string, left Expr, level prec) (Expr, error) {
	if level >= precCmp && p.isQuantifier() {
		return p.parseAnyAll(op, left)
	}
	right, err := p.parseBinary(level + 1)
	if err != nil {
		return nil, err
	}
	return p.newBinary(op, left, right), nil
}

// parseOperatorName parses OPERATOR(schema.op), and returns its text.
func (p *parser) parseOperatorName() (string, error) {
	var b strings.Builder
	b.WriteString("OPERATOR(")
	p.advance() // OPERATOR
	p.advance() // (
	for isName(&p.toks[p.pos]) {
		b.WriteString(quoteIdent(p.identText(p.advance())))
		b.WriteByte('.')
		if _, err := p.expectType(TokenDot, "'.' in OPERATOR()"); err != nil {
			return "", err
		}
	}
	t := p.cur()
	if !isOperator(t.Type) {
		return "", p.errf(t, "expected an operator in OPERATOR()")
	}
	p.advance()
	b.WriteString(p.text(&t))
	b.WriteByte(')')
	_, err := p.expectType(TokenRParen, "')' after OPERATOR(")
	return b.String(), err
}

// isOperator reports whether tt is the type of an operator token.
func isOperator(tt TokenType) bool {
	switch tt {
	case TokenOp, TokenConcat, TokenPlus, TokenMinus, TokenStar, TokenSlash,
		TokenPercent, TokenCaret:
		return true
	}
	_, ok := compOp(tt)
	return ok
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

// parsePredicate applies the operator with words that follows left: IS, ISNULL,
// NOTNULL, OVERLAPS, AT, COLLATE, or [NOT] IN/BETWEEN/LIKE/ILIKE/SIMILAR TO.
func (p *parser) parsePredicate(left Expr) (Expr, error) {
	if p.tokType() == TokenIdent && !p.isWord("similar") {
		return p.parseWordOperator(left)
	}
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
		return p.parseLikeTail(&LikeExpr{Expr: left, Not: not})
	case p.acceptKw(kwILike):
		return p.parseLikeTail(&LikeExpr{Expr: left, Not: not, ILike: true})
	case p.acceptWords("similar", "to"):
		return p.parseLikeTail(&LikeExpr{Expr: left, Not: not, Similar: true})
	}
	return nil, p.errf(p.cur(), "expected IN/BETWEEN/LIKE after NOT")
}

// parseWordOperator applies ISNULL, NOTNULL, OVERLAPS, COLLATE, AT TIME ZONE or
// AT LOCAL to left.
func (p *parser) parseWordOperator(left Expr) (Expr, error) {
	op, level := "OVERLAPS", precMatch
	switch {
	case p.acceptWord("isnull"):
		return &IsExpr{Expr: left, Kind: LitNull}, nil
	case p.acceptWord("notnull"):
		return &IsExpr{Expr: left, Not: true, Kind: LitNull}, nil
	case p.acceptWord(wordCollate):
		coll, err := p.parseCollationName()
		if err != nil {
			return nil, err
		}
		return &CollateExpr{Expr: left, Collation: coll}, nil
	case p.acceptWords("at", "local"):
		return &PostfixExpr{Operand: left, Op: "AT LOCAL"}, nil
	case p.acceptWords("at", "time", "zone"):
		op, level = "AT TIME ZONE", precAt
	default:
		p.advance() // OVERLAPS
	}
	right, err := p.parseBinary(level + 1)
	if err != nil {
		return nil, err
	}
	return p.newBinary(op, left, right), nil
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
		right, err := p.parseBinary(precIs + 1)
		if err != nil {
			return nil, err
		}
		return &IsDistinctExpr{Left: left, Right: right, Not: not}, nil
	}
	test := p.parseIsTest()
	if test == "" {
		return nil, p.errf(p.cur(), "expected NULL/TRUE/FALSE/DISTINCT after IS")
	}
	if not {
		test = "NOT " + test
	}
	return &PostfixExpr{Operand: left, Op: "IS " + test}, nil
}

// parseIsTest parses a test that follows IS [NOT] and has only words: UNKNOWN,
// DOCUMENT, [form] NORMALIZED or JSON [type] [WITH|WITHOUT UNIQUE [KEYS]]. It
// returns the words in upper case, or "" when there is none.
func (p *parser) parseIsTest() string {
	for _, w := range [...]string{wordUnknown, "document", "normalized"} {
		if p.acceptWord(w) {
			return strings.ToUpper(w)
		}
	}
	for _, form := range [...]string{"nfc", "nfd", "nfkc", "nfkd"} {
		if p.acceptWords(form, "normalized") {
			return strings.ToUpper(form) + " NORMALIZED"
		}
	}
	if !p.acceptWord(wordJSON) {
		return ""
	}
	a := callArgs{p: p, text: []string{"JSON"}}
	if !a.accept("value") && !a.accept("array") && !a.accept("object") {
		a.accept("scalar")
	}
	a.uniqueKeys()
	return strings.Join(a.text, " ")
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
	sub, first, err := p.parseSubqueryOrExpr()
	if err != nil {
		return nil, err
	}
	if sub == nil && p.tokType() == TokenRParen {
		sub = innerSelect(first)
	}
	if sub != nil {
		in.Subquery = sub
	} else {
		in.List, err = p.parseMoreExprs(first)
		if err != nil {
			return nil, err
		}
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return in, nil
}

func (p *parser) parseBetweenTail(left Expr, not bool) (Expr, error) {
	p.advance() // BETWEEN
	symmetric := p.acceptWord("symmetric")
	if !symmetric {
		p.acceptWord("asymmetric")
	}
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
	return &BetweenExpr{Expr: left, Not: not, Low: low, High: high, Symmetric: symmetric}, nil
}

// parseLikeTail parses the pattern of x, and its optional ESCAPE. A quantifier in
// place of the pattern gives an AnyAllExpr.
func (p *parser) parseLikeTail(x *LikeExpr) (Expr, error) {
	if !x.Similar && p.isQuantifier() {
		op := "LIKE"
		if x.ILike {
			op = "ILIKE"
		}
		if x.Not {
			op = "NOT " + op
		}
		return p.parseAnyAll(op, x.Expr)
	}
	var err error
	x.Pattern, err = p.parseBinary(precOther)
	if err != nil {
		return nil, err
	}
	if p.acceptWord("escape") {
		x.Escape, err = p.parseBinary(precOther)
		if err != nil {
			return nil, err
		}
	}
	return x, nil
}

// parseAnyAll parses the right-hand "ANY/SOME/ALL (array | subquery)" of a
// quantified comparison, the operator already consumed.
func (p *parser) parseAnyAll(op string, left Expr) (Expr, error) {
	isAny := p.isKw(kwAny) || p.isKw(kwSome)
	p.advance() // ANY/SOME/ALL
	if _, err := p.expectType(TokenLParen, "'(' after ANY/ALL"); err != nil {
		return nil, err
	}
	sub, right, err := p.parseSubqueryOrExpr()
	if err != nil {
		return nil, err
	}
	if sub == nil {
		sub = innerSelect(right)
	}
	if sub != nil {
		right = &SubqueryExpr{Select: sub}
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return &AnyAllExpr{Op: op, Any: isAny, Left: left, Right: right}, nil
}

// parseSimple parses an operand that is only a number or a column, a or t.a, in
// lower case. These are most operands, and this function gives the same result
// as parsePostfix with much less work. It returns nil, and consumes nothing, for
// any other operand.
func (p *parser) parseSimple(t *token) Expr {
	if p.nodes >= MaxNodes {
		return nil // parsePostfix returns the error.
	}
	// Each token here is followed by another, because the last one is TokenEOF.
	if t.Type == TokenNumber {
		if !p.endsOperand(p.pos + 1) {
			return nil
		}
		p.nodes++
		p.pos++
		raw := p.text(t)
		return p.newLiteral(numberKind(raw), raw)
	}
	if !t.plain {
		return nil
	}
	if p.endsOperand(p.pos + 1) {
		p.nodes++
		p.pos++
		c := p.slabs.cols.take()
		c.Parts = p.slabs.names.takeN(1)
		c.Parts[0] = p.text(t)
		return c
	}
	if p.toks[p.pos+1].Type != TokenDot {
		return nil
	}
	name := &p.toks[p.pos+2]
	if name.Type != TokenIdent || !name.plain || !p.endsOperand(p.pos+3) {
		return nil
	}
	p.nodes++
	p.pos += 3
	c := p.slabs.cols.take()
	c.Parts = p.slabs.names.takeN(2)
	c.Parts[0], c.Parts[1] = p.text(t), p.text(name)
	return c
}

// endsOperand reports whether the token at i cannot continue the operand before
// it, so that the operand is complete.
func (p *parser) endsOperand(i int) bool {
	const enders = 1<<TokenEOF | 1<<TokenKeyword | 1<<TokenComma | 1<<TokenSemicolon |
		1<<TokenRParen | 1<<TokenRBracket | 1<<TokenColon | 1<<TokenStar | 1<<TokenPlus |
		1<<TokenMinus | 1<<TokenSlash | 1<<TokenPercent | 1<<TokenCaret | 1<<TokenEq |
		1<<TokenNeq | 1<<TokenLt | 1<<TokenLte | 1<<TokenGt | 1<<TokenGte |
		1<<TokenConcat | 1<<TokenOp
	t := &p.toks[i]
	// WITH can continue a type name: time with time zone '10:00'.
	return enders>>t.Type&1 != 0 && t.kw != kwWith
}

func (p *parser) parseUnary() (Expr, error) {
	t := &p.toks[p.pos]
	switch t.Type {
	case TokenMinus, TokenPlus, TokenOp, TokenConcat:
	case TokenIdent, TokenNumber:
		if e := p.parseSimple(t); e != nil {
			return e, nil
		}
		return p.parsePostfix()
	default:
		return p.parsePostfix()
	}
	op := p.text(t)
	p.advance()
	// Prefix operators recurse; guard the depth so a run of "- - - …" / "~ ~ ~ …"
	// cannot overflow the stack (an unrecoverable crash).
	if err := p.enter(); err != nil {
		return nil, err
	}
	var operand Expr
	var err error
	if t.Type == TokenOp || t.Type == TokenConcat {
		operand, err = p.parseBinary(precOther + 1)
	} else {
		operand, err = p.parseUnary()
	}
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
		// Each postfix suffix (::cast, [subscript], .field) nests one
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
	}
	return false
}

// parseSuffix applies the postfix suffix that follows e.
func (p *parser) parseSuffix(e Expr) (Expr, error) {
	if p.tokType() == TokenLBracket {
		return p.parseSubscript(e)
	}
	if p.advance().Type == TokenCast {
		typ, err := p.parseTypeName()
		if err != nil {
			return nil, err
		}
		return &CastExpr{Expr: e, Type: typ}, nil
	}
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

// wordCollate starts a COLLATE clause.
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
	name.WriteString(p.text(&t))
	for p.tokType() == TokenDot {
		p.advance()
		name.WriteString("." + p.curText())
		p.advance()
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
		return p.newLiteral(numberKind(p.text(&t)), p.text(&t)), nil
	case TokenString:
		p.advance()
		return p.stringLiteral(p.text(&t)), nil
	case TokenParam:
		p.advance()
		n, _ := strconv.Atoi(p.src[t.pos+1 : t.end])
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
	sub, inner, err := p.parseSubqueryOrExpr()
	if err != nil {
		return nil, err
	}
	var e Expr
	switch {
	case sub != nil:
		e = &SubqueryExpr{Select: sub}
	case p.tokType() == TokenComma:
		// A comma turns the parenthesised group into a row/tuple constructor.
		row := &RowExpr{}
		row.Elements, err = p.parseMoreExprs(inner)
		if err != nil {
			return nil, err
		}
		e = row
	default:
		e = &ParenExpr{Expr: inner}
	}
	_, err = p.expectType(TokenRParen, "')'")
	if err != nil {
		return nil, err
	}
	return e, nil
}

// isSelectStart reports whether a query starts at the current token.
func (p *parser) isSelectStart() bool {
	switch t := &p.toks[p.pos]; t.kw {
	case kwSelect, kwWith:
		return true
	case kwValues:
		return p.peek().Type == TokenLParen
	case kwNone:
		return t.Type == TokenIdent && wordEqual(p.text(t), wordTable)
	}
	return false
}

// parseSubqueryOrExpr parses what follows a '(' that can start a query or an
// expression, and returns one of the two. A query can itself start with a
// parenthesis: ((SELECT 1) UNION SELECT 2).
func (p *parser) parseSubqueryOrExpr() (*SelectStmt, Expr, error) {
	if p.isSelectStart() {
		sub, err := p.parseSelect()
		return sub, nil, err
	}
	e, err := p.parseExpr()
	if err != nil {
		return nil, nil, err
	}
	if sub := innerSelect(e); sub != nil && p.queryContinues() {
		sub, err = p.parseSelectFrom(sub)
		return sub, nil, err
	}
	return nil, e, nil
}

// innerSelect returns the query of e when e is a subquery in one or more pairs
// of parentheses, or nil.
func innerSelect(e Expr) *SelectStmt {
	if q, ok := unparen(e).(*SubqueryExpr); ok {
		return q.Select
	}
	return nil
}

// queryContinues reports whether the current token can continue a query after
// an operand in parentheses: a set operation, or a clause such as ORDER BY.
func (p *parser) queryContinues() bool {
	switch t := &p.toks[p.pos]; t.kw {
	case kwUnion, kwIntersect, kwExcept, kwOrder, kwLimit, kwOffset:
		return true
	case kwNone:
		return t.Type == TokenIdent && (wordEqual(p.text(t), wordFetch) || wordEqual(p.text(t), "for"))
	}
	return false
}

func (p *parser) parseKeywordPrimary(t token) (Expr, error) {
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
		return p.parseInterval()
	case kwArray:
		return p.parseArray()
	}
	if nameKeyword(t.kw) || (funcKeyword(t.kw) && p.peek().Type == TokenLParen) {
		return p.parseNameOrCall()
	}
	return nil, p.errf(t, "unexpected keyword %q in expression", p.text(&t))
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
	start := p.pos
	first := p.advance()
	parts := append(buf[:0], p.identText(first))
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
	switch p.tokType() {
	case TokenString: // date '1998-12-01'
		return p.parseTypedLiteral(start)
	case TokenIdent, TokenKeyword: // timestamp with time zone '1998-12-01'
		if len(parts) == 1 && p.typedLiteralAhead(parts[0]) && !first.quoted {
			return p.parseTypedLiteral(start)
		}
		if parts[0] == wordCollation && p.isWord("for") && p.peek().Type == TokenLParen {
			return p.parseCollationFor()
		}
	case TokenLParen:
		return p.parseCall(start, parts)
	}
	c := p.newColumnRef(parts)
	c.Quoted = len(parts) == 1 && first.quoted && valueFunc(parts[0])
	return c, nil
}

// parseCollationFor parses the rest of COLLATION FOR (expr), which calls the
// function pg_collation_for.
func (p *parser) parseCollationFor() (Expr, error) {
	p.advance() // FOR
	p.advance() // (
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' after COLLATION FOR")
	if err != nil {
		return nil, err
	}
	return &FuncCall{Schema: "pg_catalog", Name: "pg_collation_for", Args: []Expr{e}}, nil
}

// parseCall parses the call of the function with the dotted name parts that
// start at the token start, or a construct that looks like a call: a typed
// literal, OPERATOR(op) before an operand, or COLLATION FOR (expr).
func (p *parser) parseCall(start int, parts []string) (Expr, error) {
	if len(parts) == 1 && parts[0] == wordOperator && !p.toks[start].quoted {
		return p.parseOperatorPrefix(start)
	}
	e, err := p.parseCallTail(parts)
	if err != nil {
		return nil, err
	}
	// varchar(3) 'text' or time(3) with time zone '10:00'
	if p.tokType() == TokenString || (len(parts) == 1 && len(e.Args) == 1 && p.typedLiteralAhead(parts[0])) {
		return p.parseTypedLiteral(start)
	}
	e.Quoted = p.toks[start].quoted && len(parts) == 1 && syntaxFunc(parts[0])
	return e, nil
}

// parseOperatorPrefix parses OPERATOR(op) operand from the token at start.
func (p *parser) parseOperatorPrefix(start int) (Expr, error) {
	p.pos = start
	op, err := p.parseOperatorName()
	if err != nil {
		return nil, err
	}
	err = p.enter()
	if err != nil {
		return nil, err
	}
	operand, err := p.parseBinary(precOther + 1)
	p.leave()
	if err != nil {
		return nil, err
	}
	return &UnaryExpr{Op: op, Operand: operand}, nil
}

// parseCallTail parses the "( ... )" of a function call, given its name parts.
func (p *parser) parseCallTail(parts []string) (*FuncCall, error) {
	fc := &FuncCall{}
	switch len(parts) {
	case 1:
		fc.Name = parts[0]
	case 2:
		fc.Schema, fc.Name = parts[0], parts[1]
	default:
		return nil, p.errf(p.cur(), "function name has too many qualifiers")
	}
	quoted := p.toks[p.pos-1].quoted
	p.advance() // (
	err := p.parseCallArgs(fc, quoted)
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' after function arguments")
	if err != nil {
		return nil, err
	}
	// WITHIN GROUP (ORDER BY ...) for ordered-set aggregates.
	if p.isIdent("within") {
		p.advance()
		fc.WithinGroup, err = p.parseWithinGroup()
		if err != nil {
			return nil, err
		}
	}
	// FILTER (WHERE predicate).
	if p.isIdent("filter") {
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

// parseCallArgs parses the arguments of the call fc, up to its ')'. A quoted
// name does not select the syntax of an SQL function.
func (p *parser) parseCallArgs(fc *FuncCall, quoted bool) error {
	switch {
	case fc.Schema == "" && !quoted && isSpecialFunc(fc.Name):
		return p.parseSpecialArgs(fc)
	case p.tokType() == TokenStar:
		p.advance()
		fc.Star = true
		return nil
	case p.tokType() == TokenRParen:
		return nil
	}
	fc.Distinct = p.acceptKw(kwDistinct)
	if !fc.Distinct {
		p.acceptKw(kwAll)
	}
	parse := p.parseCallArg
	if fc.Name == "row" {
		parse = p.parseValue // An UPDATE can assign a row with DEFAULT in it.
	}
	base := len(p.scratch.exprs)
	for {
		fc.Variadic = p.acceptWord("variadic")
		e, err := parse()
		if err != nil {
			return err
		}
		p.scratch.exprs = append(p.scratch.exprs, e)
		// VARIADIC marks the last argument.
		if fc.Variadic || !p.acceptType(TokenComma) {
			break
		}
	}
	fc.Args = p.popExprs(base)
	if p.isKw(kwOrder) {
		return p.parseCallOrder(fc)
	}
	return nil
}

// parseCallOrder parses the ORDER BY in the arguments of an aggregate:
// array_agg(x ORDER BY y DESC).
func (p *parser) parseCallOrder(fc *FuncCall) error {
	p.advance() // ORDER
	if !p.acceptKw(kwBy) {
		return p.errf(p.cur(), "expected BY after ORDER")
	}
	var err error
	fc.OrderBy, err = p.parseOrderList()
	return err
}

// parseCallArg parses one function argument. A named argument, name => value or
// name := value, becomes a BinaryExpr with the name as a ColumnRef on the left.
func (p *parser) parseCallArg() (Expr, error) {
	next := p.peek()
	named := next.Type == TokenAssign || (next.Type == TokenOp && p.text(next) == "=>")
	if !named || (p.tokType() != TokenIdent && p.tokType() != TokenKeyword) {
		return p.parseExpr()
	}
	name := p.newColumnRef([]string{p.identText(p.advance())})
	op := p.curText()
	p.advance()
	value, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return p.newBinary(op, name, value), nil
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

func (p *parser) parseWindowSpec() (*WindowDef, error) {
	// OVER window_name — a reference to a named WINDOW definition.
	if isName(&p.toks[p.pos]) {
		return &WindowDef{Ref: p.identText(p.advance())}, nil
	}
	if _, err := p.expectType(TokenLParen, "'(' or window name after OVER"); err != nil {
		return nil, err
	}
	w := &WindowDef{}
	// Optional base window name: OVER (w ORDER BY ...).
	if _, isFrame := p.frameMode(p.cur()); p.tokType() == TokenIdent && !isFrame {
		w.Ref = p.identText(p.advance())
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
	if mode, ok := p.frameMode(p.cur()); ok {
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
func (p *parser) frameMode(t token) (string, bool) {
	if t.Type != TokenIdent {
		return "", false
	}
	switch strings.ToLower(p.text(&t)) {
	case "rows":
		return sqlRows, true
	case "range":
		return sqlRange, true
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
	if p.isIdent("exclude") {
		start := p.cur().pos
		p.advance()
		switch {
		case p.isIdent("current"):
			p.advance()
			if p.isIdent("row") {
				p.advance()
			}
		case p.isIdent("no"):
			p.advance()
			p.acceptWord("others")
		case p.isIdent("ties"), p.isIdent("others"), p.isKw(kwGroup):
			p.advance()
		}
		f.Exclude = strings.TrimSpace(p.src[start:p.cur().pos])
	}
	return f, nil
}

// parseFrameBound parses one frame endpoint: UNBOUNDED PRECEDING/FOLLOWING,
// CURRENT ROW, or "N PRECEDING/FOLLOWING".
func (p *parser) parseFrameBound() (FrameBound, error) {
	// UNBOUNDED and CURRENT can also be names in an offset expression.
	switch {
	case p.acceptWords("unbounded", "preceding"):
		return FrameBound{Kind: FrameUnboundedPreceding}, nil
	case p.acceptWords("unbounded", "following"):
		return FrameBound{Kind: FrameUnboundedFollowing}, nil
	case p.acceptWords("current", "row"):
		return FrameBound{Kind: FrameCurrentRow}, nil
	}
	// N PRECEDING / N FOLLOWING
	off, err := p.parseBinary(precAdd)
	if err != nil {
		return FrameBound{}, err
	}
	if p.isIdent("preceding") {
		p.advance()
		return FrameBound{Kind: FramePreceding, Offset: off}, nil
	}
	if p.isIdent("following") {
		p.advance()
		return FrameBound{Kind: FrameFollowing, Offset: off}, nil
	}
	return FrameBound{}, p.errf(p.cur(), "expected PRECEDING or FOLLOWING in frame bound")
}

// numberKind classifies a numeric literal as int or float.
func numberKind(raw string) LiteralKind {
	if len(raw) > 1 && raw[0] == '0' && isBasePrefix(raw[1]) {
		return LitInt // 0x1E is not a float
	}
	for i := range len(raw) {
		if c := raw[i]; c == '.' || c == 'e' || c == 'E' {
			return LitFloat
		}
	}
	return LitInt
}

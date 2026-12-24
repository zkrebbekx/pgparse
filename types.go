package pgparse

import "strings"

// parseTypeName parses a type name and returns its text in a normal form: in
// lower case unless quoted, with one space between words. It accepts SETOF, a
// qualified name, the multi-word SQL types, modifiers, %TYPE and array bounds.
func (p *parser) parseTypeName() (string, error) {
	t := p.cur()
	if t.Type != TokenIdent && t.Type != TokenKeyword {
		return "", p.errf(t, "expected a type name")
	}
	p.advance()
	name := p.typeWord(&t)
	if !p.typeContinues(&t) {
		return name, nil
	}
	var b strings.Builder
	if name == "setof" && isName(&p.toks[p.pos]) {
		b.WriteString("setof ")
		t = p.advance()
		name = p.typeWord(&t)
	}
	b.WriteString(name)
	if err := p.parseTypeTail(&b, name); err != nil {
		return "", err
	}
	p.parseArrayBounds(&b)
	return b.String(), nil
}

// typeWord returns the text of a word in a type name.
func (p *parser) typeWord(t *token) string {
	if t.plain || (t.quoted && p.src[t.pos] == '"') {
		return p.text(t)
	}
	if t.quoted { // U&"name"
		return `"` + strings.ReplaceAll(p.identText(*t), `"`, `""`) + `"`
	}
	return strings.ToLower(p.text(t))
}

// typeContinues reports whether the token after the first word t of a type name
// can belong to the type.
func (p *parser) typeContinues(t *token) bool {
	switch next := &p.toks[p.pos]; next.Type {
	case TokenLParen, TokenLBracket, TokenDot, TokenPercent:
		return true
	case TokenIdent:
		return !t.quoted
	case TokenKeyword:
		return next.kw == kwArray || next.kw == kwWith || wordEqual(p.text(t), "setof")
	}
	return false
}

// parseTypeTail parses what follows the first word of a type name, up to its
// array bounds.
func (p *parser) parseTypeTail(b *strings.Builder, name string) error {
	if p.tokType() == TokenDot {
		for p.acceptType(TokenDot) {
			t := p.cur()
			if t.Type != TokenIdent && t.Type != TokenKeyword {
				return p.errf(t, "expected a type name")
			}
			p.advance()
			b.WriteString("." + p.typeWord(&t))
		}
		if p.tokType() == TokenPercent && p.isWordAt(1, "type") {
			p.advance()
			p.advance()
			b.WriteString("%type")
			return nil
		}
		return p.parseTypeModifiers(b)
	}
	if w := p.secondTypeWord(name); w != "" {
		p.advance()
		b.WriteString(" " + w)
		if name == typeNational && p.acceptWord(wordVarying) {
			b.WriteString(" " + wordVarying)
		}
	}
	if err := p.parseTypeModifiers(b); err != nil {
		return err
	}
	switch name {
	case wordTime, wordTimestamp:
		p.parseTimeZone(b)
	case typeInterval:
		return p.parseIntervalFields(b)
	}
	return nil
}

// The words of the SQL type names with their own syntax.
const (
	typeNChar    = "nchar"
	typeNational = "national"
	typeBit      = "bit"
	typeChar     = "char"
	typeCharLong = "character"
	typeInterval = "interval"
	wordVarying  = "varying"
)

// secondTypeWord returns the current word when it is the second word of the
// multi-word type that starts with name, or "".
func (p *parser) secondTypeWord(name string) string {
	switch name {
	case "double":
		if p.isWord("precision") {
			return "precision"
		}
	case typeCharLong, typeChar, typeNChar, typeBit:
		if p.isWord(wordVarying) {
			return wordVarying
		}
	case typeNational:
		if p.isWord(typeCharLong) {
			return typeCharLong
		}
		if p.isWord(typeChar) {
			return typeChar
		}
	}
	return ""
}

// parseTimeZone parses the optional WITH|WITHOUT TIME ZONE of a time type.
func (p *parser) parseTimeZone(b *strings.Builder) {
	switch {
	case p.acceptWords("with", "time", "zone"):
		b.WriteString(" with time zone")
	case p.acceptWords("without", "time", "zone"):
		b.WriteString(" without time zone")
	}
}

// intervalField returns the rank of the lowercase word w as an interval field,
// from 1 for year to 6 for second, or 0 when it is not one.
func intervalField(w string) int {
	switch w {
	case "year":
		return 1
	case "month":
		return 2
	case "day":
		return 3
	case "hour":
		return 4
	case "minute":
		return 5
	case fieldSecond:
		return 6
	}
	return 0
}

const fieldSecond = "second"

// fieldAt returns the interval field n tokens ahead and its rank.
func (p *parser) fieldAt(n int) (word string, rank int) {
	t := &p.toks[min(p.pos+n, len(p.toks)-1)]
	if t.Type != TokenIdent || len(p.text(t)) > len(fieldSecond) {
		return "", 0
	}
	word = p.typeWord(t)
	return word, intervalField(word)
}

// parseIntervalFields parses the optional fields of an interval type: field
// [TO field], with a precision after SECOND.
func (p *parser) parseIntervalFields(b *strings.Builder) error {
	word, from := p.fieldAt(0)
	if from == 0 {
		return nil
	}
	p.advance()
	b.WriteString(" " + word)
	if p.isWord("to") {
		last, to := p.fieldAt(1)
		// YEAR goes with MONTH only. The other fields go with a smaller field.
		if to <= from || (from == 1) != (to == 2) || from == 2 {
			return p.errf(*p.peek(), "expected a smaller interval field after TO")
		}
		p.advance()
		p.advance()
		word = last
		b.WriteString(" to " + word)
	}
	if word == fieldSecond {
		return p.parseTypeModifiers(b)
	}
	return nil
}

// parseTypeModifiers parses the optional "(...)" after a type name. Each
// modifier is a constant or a name.
func (p *parser) parseTypeModifiers(b *strings.Builder) error {
	if !p.acceptType(TokenLParen) {
		return nil
	}
	for sep := byte('('); ; sep = ',' {
		b.WriteByte(sep)
		if p.acceptType(TokenMinus) {
			b.WriteByte('-')
		}
		t := p.cur()
		switch t.Type {
		case TokenNumber, TokenIdent, TokenKeyword, TokenString:
			b.WriteString(p.text(&t))
		default:
			return p.errf(t, "expected a type modifier")
		}
		p.advance()
		if !p.acceptType(TokenComma) {
			break
		}
	}
	b.WriteByte(')')
	_, err := p.expectType(TokenRParen, "')' in type modifier")
	return err
}

// parseArrayBounds parses the optional array part of a type: [], [n] or ARRAY.
func (p *parser) parseArrayBounds(b *strings.Builder) {
	if p.acceptKw(kwArray) {
		if !p.parseArrayBound(b) {
			b.WriteString("[]")
		}
		return
	}
	for p.parseArrayBound(b) {
	}
}

// parseArrayBound parses one [] or [n], and reports whether there was one.
func (p *parser) parseArrayBound(b *strings.Builder) bool {
	if p.tokType() != TokenLBracket {
		return false
	}
	switch {
	case p.peek().Type == TokenRBracket:
		p.advance()
		p.advance()
		b.WriteString("[]")
		return true
	case p.peek().Type == TokenNumber && p.toks[min(p.pos+2, len(p.toks)-1)].Type == TokenRBracket:
		p.advance()
		b.WriteString("[" + p.curText() + "]")
		p.advance()
		p.advance()
		return true
	}
	return false
}

// typedLiteralAhead reports whether the tokens from the current one continue a
// multi-word type name that starts with name, in front of a string literal.
func (p *parser) typedLiteralAhead(name string) bool {
	switch name {
	case wordTime, wordTimestamp:
		return (p.isWord("with") || p.isWord("without")) && p.isWordAt(1, "time")
	case "double", typeCharLong, typeChar, typeNChar, typeBit, typeNational:
		return p.secondTypeWord(name) != ""
	}
	return false
}

// parseTypedLiteral parses TYPE 'text' from the token at start.
func (p *parser) parseTypedLiteral(start int) (Expr, error) {
	p.pos = start
	typ, err := p.parseTypeName()
	if err != nil {
		return nil, err
	}
	s, err := p.expectType(TokenString, "a string after the type name")
	if err != nil {
		return nil, err
	}
	return &CastExpr{Expr: p.stringLiteral(p.text(&s)), Type: typ, Prefix: true}, nil
}

// parseInterval parses INTERVAL 'text' [fields] or INTERVAL(p) 'text'. Without a
// literal, interval is an ordinary name.
func (p *parser) parseInterval() (Expr, error) {
	next := p.peek().Type
	if next == TokenLParen {
		return p.parseTypedLiteral(p.pos)
	}
	if next != TokenString {
		return p.parseNameOrCall()
	}
	p.advance()
	lit := p.stringLiteral(p.curText())
	p.advance()
	typ := typeInterval
	if _, rank := p.fieldAt(0); rank != 0 {
		var b strings.Builder
		b.Grow(len("interval minute to second(6)"))
		b.WriteString(typ)
		if err := p.parseIntervalFields(&b); err != nil {
			return nil, err
		}
		typ = b.String()
	}
	return &CastExpr{Expr: lit, Type: typ, Prefix: true}, nil
}

// fixedLength reports whether the type typ has the length 1 in a cast when it
// has no modifier, although TYPE 'text' does not limit the length.
func fixedLength(typ string) bool {
	switch typ {
	case typeChar, typeCharLong, typeNChar, "national character", "national char", typeBit:
		return true
	}
	return false
}

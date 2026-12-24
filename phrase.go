package pgparse

import "strings"

// This file has the parsing helpers for the utility and DDL statements.
//
// These statements have a large, flat grammar, and a statement that does not
// fit it becomes a RawStmt. So the helpers do not return errors. The first
// mismatch sets parser.failed. After that, every helper matches nothing, each
// loop ends, and orRaw drops the partial result.

// orRaw runs parse for the statement at p.stmtStart. When parse fails, or does
// not reach the end of the statement, it accepts the statement as a RawStmt.
//
// A statement inside another utility statement has no such fallback. It fails, and
// the outer statement becomes the RawStmt. So no tree has a RawStmt deep inside,
// and the parser scans the text of a nested statement only once.
func (p *parser) orRaw(parse func() Stmt) (Stmt, error) {
	if p.quiet {
		stmt := parse()
		if p.failed || !p.atStmtEnd() {
			p.fail()
			return nil, p.errf(p.cur(), "unexpected syntax")
		}
		return stmt, nil
	}
	start, depth, cteDepth := p.stmtStart, p.depth, p.cteDepth
	p.quiet = true
	stmt := parse()
	ok := !p.failed && p.atStmtEnd()
	p.quiet, p.failed = false, false
	if ok {
		return stmt, nil
	}
	// The failed parse can stop at any depth. Restore it, or each fallback takes
	// away from the depth that the rest of the script can use.
	p.pos, p.stmtStart, p.depth, p.cteDepth = start, start, depth, cteDepth
	return p.parseRawStmt()
}

// atStmtEnd reports whether the parser is at a statement boundary.
func (p *parser) atStmtEnd() bool {
	switch p.tokType() {
	case TokenEOF, TokenSemicolon:
		return true
	case TokenRParen:
		return p.cteDepth > 0
	}
	return false
}

// fail records that the statement does not match the grammar.
func (p *parser) fail() { p.failed = true }

// check records an error of a parser that returns one.
func (p *parser) check(err error) {
	if err != nil {
		p.failed = true
	}
}

// match returns the number of tokens that phrase covers at the current
// position, or 0. A phrase is one or more upper-case words with one space
// between them. A quoted name never matches.
func (p *parser) match(phrase string) int {
	if p.failed {
		return 0
	}
	for n := 0; ; n++ {
		word, rest, more := strings.Cut(phrase, " ")
		t := &p.toks[min(p.pos+n, len(p.toks)-1)]
		if (t.Type != TokenIdent && t.Type != TokenKeyword) || !upperEqual(p.text(t), word) {
			return 0
		}
		if !more {
			return n + 1
		}
		phrase = rest
	}
}

// upperEqual reports whether v is the upper-case ASCII word, in any letter case.
func upperEqual(v, word string) bool {
	if len(v) != len(word) {
		return false
	}
	for i := range len(v) {
		if lowerByte(v[i]) != lowerByte(word[i]) {
			return false
		}
	}
	return true
}

// at reports whether phrase is next.
func (p *parser) at(phrase string) bool { return p.match(phrase) > 0 }

// eat consumes phrase when it is next.
func (p *parser) eat(phrase string) bool {
	n := p.match(phrase)
	p.pos += n
	return n > 0
}

// want consumes phrase, or fails.
func (p *parser) want(phrase string) {
	if !p.eat(phrase) {
		p.fail()
	}
}

// eatAny consumes the first of the phrases that is next and returns it, or "".
func (p *parser) eatAny(phrases ...string) string {
	for _, s := range phrases {
		if p.eat(s) {
			return s
		}
	}
	return ""
}

// wantAny consumes the first of the phrases that is next and returns it, or
// fails.
func (p *parser) wantAny(phrases ...string) string {
	s := p.eatAny(phrases...)
	if s == "" {
		p.fail()
	}
	return s
}

// atTok reports whether the next token has the type tt.
func (p *parser) atTok(tt TokenType) bool { return !p.failed && p.tokType() == tt }

// eatTok consumes the next token when it has the type tt.
func (p *parser) eatTok(tt TokenType) bool { return !p.failed && p.acceptType(tt) }

// wantTok consumes a token of the type tt, or fails.
func (p *parser) wantTok(tt TokenType) {
	if !p.eatTok(tt) {
		p.fail()
	}
}

// commas runs item for each part of a list separated by commas.
func (p *parser) commas(item func()) {
	for item(); p.eatTok(TokenComma); {
		item()
	}
}

// parens runs item for each part of a list in parentheses.
func (p *parser) parens(item func()) {
	p.wantTok(TokenLParen)
	p.commas(item)
	p.wantTok(TokenRParen)
}

// name parses a name.
func (p *parser) name() string {
	if p.failed || !isName(&p.toks[p.pos]) {
		p.fail()
		return ""
	}
	return p.checkName(p.identText(p.advance()))
}

// checkName returns name. It fails for the empty name "", which PostgreSQL rejects.
func (p *parser) checkName(name string) string {
	if name == "" {
		p.fail()
	}
	return name
}

// label parses a name in a position where PostgreSQL allows every keyword.
func (p *parser) label() string {
	if p.failed || (!p.atTok(TokenIdent) && !p.atTok(TokenKeyword)) {
		p.fail()
		return ""
	}
	return p.checkName(p.identText(p.advance()))
}

// names parses name [, name]*.
func (p *parser) names() []string {
	var out []string
	p.commas(func() { out = append(out, p.name()) })
	return out
}

// parenNames parses (name [, name]*).
func (p *parser) parenNames() []string {
	var out []string
	p.parens(func() { out = append(out, p.name()) })
	return out
}

// optParenNames parses (name [, name]*) when a parenthesis is next.
func (p *parser) optParenNames() []string {
	if !p.atTok(TokenLParen) {
		return nil
	}
	return p.parenNames()
}

// path parses name[.name]*. The parts after the first can be keywords.
func (p *parser) path() []string {
	out := []string{p.name()}
	for p.eatTok(TokenDot) {
		out = append(out, p.label())
	}
	return out
}

// paths parses path [, path]*.
func (p *parser) paths() [][]string {
	var out [][]string
	p.commas(func() { out = append(out, p.path()) })
	return out
}

// relation parses the name of a table, a view, an index or a sequence.
func (p *parser) relation() *TableName {
	if p.failed {
		return nil
	}
	tn, err := p.parseQualified()
	p.check(err)
	return tn
}

// relations parses relation [, relation]*.
func (p *parser) relations() []*TableName {
	var out []*TableName
	p.commas(func() { out = append(out, p.relation()) })
	return out
}

// inheritedRelation parses [ONLY] name [*].
func (p *parser) inheritedRelation() *TableName {
	if p.failed {
		return nil
	}
	tn, err := p.parseTarget()
	p.check(err)
	return tn
}

// typeName parses a type name and returns its normal form.
func (p *parser) typeName() string {
	if p.failed {
		return ""
	}
	typ, err := p.parseTypeName()
	p.check(err)
	return typ
}

// typeNames parses (type [, type]*).
func (p *parser) typeNames() []string {
	var out []string
	p.parens(func() { out = append(out, p.typeName()) })
	return out
}

// value parses an expression.
func (p *parser) value() Expr {
	if p.failed {
		return nil
	}
	e, err := p.parseExpr()
	p.check(err)
	return e
}

// parenValue parses (expression).
func (p *parser) parenValue() Expr {
	p.wantTok(TokenLParen)
	e := p.value()
	p.wantTok(TokenRParen)
	return e
}

// parenValues parses (expression [, expression]*).
func (p *parser) parenValues() []Expr {
	var out []Expr
	p.parens(func() { out = append(out, p.value()) })
	return out
}

// query parses a SELECT, VALUES or TABLE query.
func (p *parser) query() *SelectStmt {
	if p.failed {
		return nil
	}
	s, err := p.parseSelect()
	p.check(err)
	return s
}

// statement parses a complete statement inside another one.
func (p *parser) statement() Stmt {
	if p.failed {
		return nil
	}
	p.check(p.enter())
	if p.failed {
		return nil
	}
	s, err := p.parseStatement()
	p.leave()
	p.check(err)
	return s
}

// str parses a string literal and returns its value, with the escapes of an
// E'...' literal decoded.
func (p *parser) str() string {
	if !p.atTok(TokenString) {
		p.fail()
		return ""
	}
	raw := p.curText()
	switch raw[0] {
	case 'b', 'B', 'x', 'X', 'n', 'N':
		p.fail()
		return ""
	}
	p.advance()
	if raw[0] == 'e' || raw[0] == 'E' {
		s, ok := decodeEscapes(unquoteEscape(raw[1:]))
		if !ok {
			p.fail()
		}
		return s
	}
	return unquoteString(raw)
}

// nameOrStr parses a name or a string literal. The two have the same meaning.
func (p *parser) nameOrStr() string {
	if p.atTok(TokenString) {
		return p.str()
	}
	return p.label()
}

// nonEmpty parses a name or a string literal. It fails for the empty string, because
// the field that holds the value uses "" for an absent clause.
func (p *parser) nonEmpty() string { return p.checkName(p.nameOrStr()) }

// number parses [+|-] number and returns its text, without a plus sign.
func (p *parser) number() string {
	sign := ""
	if p.eatTok(TokenMinus) {
		sign = "-"
	} else {
		p.eatTok(TokenPlus)
	}
	if !p.atTok(TokenNumber) {
		p.fail()
		return ""
	}
	text := p.curText()
	p.advance()
	return sign + text
}

// atNumber reports whether a number with an optional sign is next.
func (p *parser) atNumber() bool {
	if p.atTok(TokenMinus) || p.atTok(TokenPlus) {
		return p.peek().Type == TokenNumber
	}
	return p.atTok(TokenNumber)
}

// cascade parses the optional [CASCADE|RESTRICT], and reports CASCADE. RESTRICT
// is the default.
func (p *parser) cascade() bool {
	return p.eatAny("CASCADE", "RESTRICT") == "CASCADE"
}

// flag is a part of a statement that is there or not.
type flag struct {
	on   bool
	text string
}

// flags renders the text of each flag that is on.
func (d *deparser) flags(list ...flag) {
	for _, f := range list {
		if f.on {
			d.ws(f.text)
		}
	}
}

// path renders the parts of a qualified name.
func (d *deparser) path(parts []string) {
	for i, s := range parts {
		if i > 0 {
			d.char('.')
		}
		d.ws(quoteIdent(s))
	}
}

// str renders s as a string literal.
func (d *deparser) str(s string) {
	d.ws(quoteString(s))
}

func quoteString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// cascade renders the optional CASCADE.
func (d *deparser) cascade(on bool) { d.flags(flag{on, " CASCADE"}) }

// ifExists renders the optional IF EXISTS.
func (d *deparser) ifExists(on bool) { d.flags(flag{on, "IF EXISTS "}) }

// optIfExists renders IF EXISTS after a space.
func (d *deparser) optIfExists(on bool) { d.flags(flag{on, " IF EXISTS"}) }

// concurrently renders the optional CONCURRENTLY.
func (d *deparser) concurrently(on bool) { d.flags(flag{on, "CONCURRENTLY "}) }

// nullsNotDistinct renders the optional NULLS NOT DISTINCT.
func (d *deparser) nullsNotDistinct(on bool) { d.flags(flag{on, " NULLS NOT DISTINCT"}) }

// ifNotExists renders the optional IF NOT EXISTS.
func (d *deparser) ifNotExists(on bool) { d.flags(flag{on, "IF NOT EXISTS "}) }

// create renders CREATE with the optional OR REPLACE.
func (d *deparser) create(orReplace bool) {
	d.flags(flag{orReplace, "CREATE OR REPLACE "}, flag{!orReplace, "CREATE "})
}

// persistence renders the optional TEMPORARY and UNLOGGED.
func (d *deparser) persistence(temporary, unlogged bool) {
	d.flags(flag{temporary, "TEMPORARY "}, flag{unlogged, "UNLOGGED "})
}

// body renders the source text of a function, with dollar quotes when it has a
// quote or a line break.
func (d *deparser) body(s string) {
	if !strings.ContainsAny(s, "'\n") || strings.Contains(s, "$$") || strings.HasSuffix(s, "$") {
		d.str(s)
		return
	}
	d.ws("$$")
	d.ws(s)
	d.ws("$$")
}

// optNames renders " (a, b)", or nothing for an empty list.
func (d *deparser) optNames(names []string) {
	if len(names) > 0 {
		d.ws(" (")
		d.identList(names)
		d.char(')')
	}
}

// optPath renders keyword and a qualified name, or nothing for an empty name.
func (d *deparser) optPath(keyword string, parts []string) {
	if len(parts) > 0 {
		d.ws(keyword)
		d.path(parts)
	}
}

// optIdent renders keyword and a name, or nothing for an empty name.
func (d *deparser) optIdent(keyword, name string) {
	if name != "" {
		d.ws(keyword)
		d.ws(quoteIdent(name))
	}
}

// parenClause renders keyword and an expression in parentheses, or nothing when
// e is nil.
func (d *deparser) parenClause(keyword string, e Expr) {
	if e != nil {
		d.ws(keyword)
		d.char('(')
		d.expr(e)
		d.char(')')
	}
}

// relation renders [ONLY] name.
func (d *deparser) relation(t *TableName) {
	if t.Only {
		d.ws("ONLY ")
	}
	d.tableName(t)
}

// list renders n items with ", " between them.
func (d *deparser) list(n int, item func(i int)) {
	for i := range n {
		if i > 0 {
			d.ws(", ")
		}
		item(i)
	}
}

// relations renders a list of tables.
func (d *deparser) relations(tables []*TableName) {
	d.list(len(tables), func(i int) { d.relation(tables[i]) })
}

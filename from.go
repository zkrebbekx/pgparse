package pgparse

// wordFetch starts the FETCH FIRST clause, and a FETCH statement.
const wordFetch = "fetch"

// startsClause reports whether t is an identifier that starts a clause, and
// therefore cannot be an alias.
func (p *parser) startsClause(t *token) bool {
	if t.Type != TokenIdent {
		return false
	}
	switch len(p.text(t)) {
	case len("for"):
		return wordEqual(p.text(t), "for")
	case len(wordFetch):
		// GRANT follows a query in CREATE SCHEMA.
		return wordEqual(p.text(t), wordFetch) || wordEqual(p.text(t), wordGrant)
	case len("window"):
		return wordEqual(p.text(t), "window")
	case len("natural"):
		return wordEqual(p.text(t), "natural")
	case len("tablesample"):
		return wordEqual(p.text(t), "tablesample")
	}
	return false
}

// parseTableAlias parses [AS] alias for a table, refusing clause keywords.
func (p *parser) parseTableAlias() (alias string, ok bool, err error) {
	if p.acceptKw(kwAs) {
		alias, err = p.parseIdent("table alias")
		return alias, err == nil, err
	}
	// SET is not an alias, because it follows the table in UPDATE.
	if t := &p.toks[p.pos]; isName(t) && t.kw != kwSet && !p.startsClause(t) {
		return p.identText(p.advance()), true, nil
	}
	return "", false, nil
}

// parseAliasColumns parses [AS] alias [(cols)].
func (p *parser) parseAliasColumns() (alias string, cols []string, err error) {
	alias, ok, err := p.parseTableAlias()
	if err != nil || !ok {
		return "", nil, err
	}
	if p.isColumnListAhead() {
		cols, err = p.parseNameList()
	}
	return alias, cols, err
}

// parseTablePrimary parses a single relation, subquery, or parenthesised join.
func (p *parser) parseTablePrimary() (TableExpr, error) {
	// LATERAL is reserved, but it is not a pgparse keyword.
	lateral := p.isIdent("lateral")
	if lateral {
		p.advance()
	}
	if p.tokType() == TokenLParen {
		return p.parseParenTable(lateral)
	}
	if p.startsSpecialTable() {
		return p.parseSpecialTable(lateral)
	}

	// The name parts stay local, so their backing array can live on the stack.
	start := p.pos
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
		p.pos = start
		return p.parseExprTable(lateral)
	}
	isFunc := valueFunc(name) || name == wordCollation && p.isWord("for")
	if len(parts) == 1 && isFunc && !p.toks[start].quoted {
		p.pos = start
		return p.parseExprTable(lateral)
	}
	tn := p.slabs.tables.take()
	err = p.setTableName(tn, parts)
	if err != nil {
		return nil, err
	}
	return p.parseRelation(tn)
}

// startsSpecialTable reports whether the current token starts a FROM item that
// parseSpecialTable parses.
func (p *parser) startsSpecialTable() bool {
	switch t := &p.toks[p.pos]; t.kw {
	case kwNone:
		if len(p.text(t)) != len("only") { // and ROWS
			return false
		}
		next := p.peek()
		return wordEqual(p.text(t), "only") && (next.Type == TokenLParen || isName(next)) ||
			wordEqual(p.text(t), "rows") && next.kw == kwFrom
	case kwCast:
		return true
	case kwLeft, kwRight:
		return p.peek().Type == TokenLParen
	}
	return false
}

// parseSpecialTable parses ONLY t, ROWS FROM (...), CAST(...), or a call of
// left() or right(), as a FROM item.
func (p *parser) parseSpecialTable(lateral bool) (TableExpr, error) {
	if p.isWord("only") {
		tn, err := p.parseTarget()
		if err != nil {
			return nil, err
		}
		return p.parseRelation(tn)
	}
	if p.acceptWords("rows", "from") {
		return p.parseRowsFrom(lateral)
	}
	return p.parseExprTable(lateral)
}

// parseParenTable parses a FROM item in parentheses: a subquery with its alias,
// or a table expression such as (a JOIN b ...) [AS x].
func (p *parser) parseParenTable(lateral bool) (TableExpr, error) {
	p.advance() // (
	st := &SubqueryTable{}
	var err error
	if p.isSelectStart() {
		st.Select, err = p.parseSelect()
	} else {
		var inner TableExpr
		inner, err = p.parseTableExpr()
		if err != nil {
			return nil, err
		}
		// ((SELECT 1) UNION SELECT 2) starts like a table expression, and so does
		// ((SELECT 1)).
		sub, ok := inner.(*SubqueryTable)
		if !ok || sub.Alias != "" || sub.Lateral {
			return p.parseParenJoin(inner)
		}
		st = sub
		st.Select, err = p.parseSelectFrom(st.Select)
	}
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')'")
	if err != nil {
		return nil, err
	}
	st.Lateral = lateral
	st.Alias, st.Columns, err = p.parseAliasColumns()
	if err != nil {
		return nil, err
	}
	return st, nil
}

// parseParenJoin parses the rest of (inner) [AS x [(cols)]].
func (p *parser) parseParenJoin(inner TableExpr) (TableExpr, error) {
	_, err := p.expectType(TokenRParen, "')'")
	if err != nil {
		return nil, err
	}
	je, isJoin := inner.(*JoinExpr)
	if !isJoin {
		return inner, nil
	}
	alias, cols, err := p.parseAliasColumns()
	if err != nil {
		return nil, err
	}
	if !je.Paren {
		je.UsingAlias, je.Alias = je.Alias, ""
	}
	je.Paren = true
	if alias != "" {
		je.Alias, je.Columns = alias, cols
	}
	return je, nil
}

// parseExprTable parses a function call as a FROM item, with its optional
// WITH ORDINALITY and alias.
func (p *parser) parseExprTable(lateral bool) (*FuncTable, error) {
	fn, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	ft := &FuncTable{Func: fn, Lateral: lateral}
	return ft, p.parseFuncAlias(ft)
}

// parseRowsFrom parses the rest of ROWS FROM (f() [AS (defs)], ...).
func (p *parser) parseRowsFrom(lateral bool) (*FuncTable, error) {
	if _, err := p.expectType(TokenLParen, "'(' after ROWS FROM"); err != nil {
		return nil, err
	}
	out := &FuncTable{Lateral: lateral}
	for {
		fn, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		ft := &FuncTable{Func: fn}
		if p.acceptKw(kwAs) {
			ft.Columns, ft.ColumnsText, err = p.parseFuncColumnDefs()
			if err != nil {
				return nil, err
			}
		}
		out.RowsFrom = append(out.RowsFrom, ft)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	if _, err := p.expectType(TokenRParen, "')' after ROWS FROM"); err != nil {
		return nil, err
	}
	return out, p.parseFuncAlias(out)
}

// parseFuncAlias parses [WITH ORDINALITY] and the alias of the function table
// ft, which can have a column-definition list: AS x, AS x(c type), AS (c type).
func (p *parser) parseFuncAlias(ft *FuncTable) error {
	ft.Ordinality = p.acceptWords("with", "ordinality")
	if !p.isKw(kwAs) || p.peek().Type != TokenLParen {
		alias, ok, err := p.parseTableAlias()
		if err != nil || !ok {
			return err
		}
		ft.Alias = alias
	} else {
		p.advance() // AS
	}
	if p.tokType() != TokenLParen {
		return nil
	}
	var err error
	ft.Columns, ft.ColumnsText, err = p.parseFuncColumnDefs()
	return err
}

// parseRelation parses the optional *, alias, column aliases and TABLESAMPLE
// clause of the relation tn.
func (p *parser) parseRelation(tn *TableName) (*TableName, error) {
	p.acceptType(TokenStar) // t * is t with its child tables, the default.
	var err error
	tn.Alias, tn.ColumnAliases, err = p.parseAliasColumns()
	if err != nil {
		return nil, err
	}
	if p.isIdent("tablesample") {
		tn.Sample, err = p.parseTableSample()
		if err != nil {
			return nil, err
		}
	}
	return tn, nil
}

// parseTableSample parses TABLESAMPLE method (args) [REPEATABLE (seed)].
func (p *parser) parseTableSample() (*TableSample, error) {
	p.advance() // TABLESAMPLE
	method, err := p.parseQualified()
	if err != nil {
		return nil, err
	}
	ts := &TableSample{Schema: method.Schema, Method: method.Name}
	_, err = p.expectType(TokenLParen, "'(' after the sampling method")
	if err != nil {
		return nil, err
	}
	ts.Args, err = p.parseExprList()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' after the sampling arguments")
	if err != nil || !p.acceptWord("repeatable") {
		return ts, err
	}
	_, err = p.expectType(TokenLParen, "'(' after REPEATABLE")
	if err != nil {
		return nil, err
	}
	ts.Seed, err = p.parseExpr()
	if err != nil {
		return nil, err
	}
	_, err = p.expectType(TokenRParen, "')' after the seed")
	return ts, err
}

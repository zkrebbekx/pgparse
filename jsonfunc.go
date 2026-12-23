package pgparse

// json parses the arguments of an SQL/JSON function: values, with an optional
// key each, and then clauses.
func (a *callArgs) json() error {
	if a.fc.Name == fnJSONArray && a.p.isSelectStart() {
		sel, err := a.p.parseSelect()
		if err != nil {
			return err
		}
		a.fc.Subquery = sel
		err = a.format()
		if err != nil {
			return err
		}
		return a.jsonClauses()
	}
	if !a.atEnd() && !a.p.isWord("returning") {
		if err := a.jsonValues(); err != nil {
			return err
		}
	}
	if n := len(a.fc.Args); n != 2 && needsPath(a.fc.Name) {
		return a.p.errf(a.p.cur(), "expected a value and a path")
	}
	if a.p.isKw(kwOrder) {
		if err := a.p.parseCallOrder(a.fc); err != nil {
			return err
		}
	}
	return a.jsonClauses()
}

// needsPath reports whether the SQL/JSON function name takes a value and a path.
func needsPath(name string) bool {
	switch name {
	case "json_query", "json_exists", "json_value", "json_table":
		return true
	}
	return false
}

// jsonValues parses value [, value]*.
func (a *callArgs) jsonValues() error {
	for {
		if err := a.jsonValue(); err != nil {
			return err
		}
		if !a.acceptComma() {
			return nil
		}
	}
}

// jsonValue parses [KEY] key VALUE|: value, or a value with no key. FORMAT JSON
// can follow the value.
func (a *callArgs) jsonValue() error {
	if a.p.isWord("key") && a.keyWord() {
		a.accept("key")
	}
	if err := a.expr(); err != nil {
		return err
	}
	if a.accept("value") {
		if err := a.expr(); err != nil {
			return err
		}
	} else if a.p.tokType() == TokenColon {
		a.p.advance()
		a.add(":")
		if err := a.expr(); err != nil {
			return err
		}
	}
	return a.format()
}

// keyWord reports whether the word KEY at the current token is the keyword and
// not a column: an expression follows it.
func (a *callArgs) keyWord() bool {
	switch next := a.p.peek(); next.Type {
	case TokenIdent:
		return !wordEqual(a.p.text(next), "value") && !wordEqual(a.p.text(next), "format")
	case TokenString, TokenNumber, TokenParam, TokenLParen:
		return true
	}
	return false
}

// format parses the optional FORMAT JSON [ENCODING name].
func (a *callArgs) format() error {
	if a.accept("format", wordJSON) && a.accept("encoding") {
		return a.label("encoding name")
	}
	return nil
}

// jsonClauses parses the clauses after the values of an SQL/JSON function. It
// accepts them in any order.
func (a *callArgs) jsonClauses() error {
	for !a.atEnd() {
		var err error
		switch {
		case a.accept("passing"):
			err = a.passing()
		case a.accept("returning"):
			err = a.typeName()
			if err == nil {
				err = a.format()
			}
		case a.accept("columns"):
			err = a.columns(a.jsonColumn)
		case a.accept("as"):
			err = a.label("path name")
		default:
			var ok bool
			ok, err = a.jsonOption()
			if err == nil && !ok {
				return a.p.errf(a.p.cur(), "expected ')' after function arguments")
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// passing parses value AS name [, value AS name]*.
func (a *callArgs) passing() error {
	for {
		err := a.expr()
		if err != nil {
			return err
		}
		err = a.format()
		if err != nil {
			return err
		}
		if !a.accept("as") {
			return a.p.errf(a.p.cur(), "expected AS in PASSING")
		}
		err = a.label("variable name")
		if err != nil {
			return err
		}
		if !a.acceptComma() {
			return nil
		}
	}
}

// jsonOption parses one clause of keywords, and reports whether there was one.
func (a *callArgs) jsonOption() (bool, error) {
	switch {
	case a.accept(wordNull, wordOn, wordNull), a.accept("absent", wordOn, wordNull):
		return true, nil
	case a.uniqueKeys(), a.wrapper(), a.quotes():
		return true, nil
	}
	return a.behavior()
}

// uniqueKeys parses WITH|WITHOUT UNIQUE [KEYS].
func (a *callArgs) uniqueKeys() bool {
	if !a.accept(wordWith, "unique") && !a.accept(wordWithout, "unique") {
		return false
	}
	a.accept("keys")
	return true
}

// wrapper parses WITH|WITHOUT [CONDITIONAL|UNCONDITIONAL] [ARRAY] WRAPPER.
func (a *callArgs) wrapper() bool {
	for _, with := range [...]string{wordWith, wordWithout} {
		if a.accept(with, "wrapper") || a.accept(with, "array", "wrapper") {
			return true
		}
		for _, cond := range [...]string{"conditional", "unconditional"} {
			if a.accept(with, cond, "wrapper") || a.accept(with, cond, "array", "wrapper") {
				return true
			}
		}
	}
	return false
}

// quotes parses KEEP|OMIT QUOTES [ON SCALAR STRING].
func (a *callArgs) quotes() bool {
	if !a.accept("keep", "quotes") && !a.accept("omit", "quotes") {
		return false
	}
	a.accept(wordOn, "scalar", "string")
	return true
}

// behavior parses action ON EMPTY|ERROR, and reports whether there was one.
func (a *callArgs) behavior() (bool, error) {
	switch {
	case a.accept("default"):
		if err := a.expr(); err != nil {
			return false, err
		}
	case a.accept(wordError), a.accept(wordNull), a.accept("true"), a.accept("false"),
		a.accept(wordUnknown), a.accept(wordEmpty, "array"), a.accept(wordEmpty, "object"),
		a.accept(wordEmpty):
	default:
		return false, nil
	}
	if !a.accept(wordOn, wordEmpty) && !a.accept(wordOn, wordError) {
		return false, a.p.errf(a.p.cur(), "expected ON EMPTY or ON ERROR")
	}
	return true, nil
}

// columns parses a parenthesised column list, one column at a time.
func (a *callArgs) columns(column func() error) error {
	// NESTED COLUMNS recurses here.
	if err := a.p.enter(); err != nil {
		return err
	}
	err := a.punct(TokenLParen, "'(' after COLUMNS")
	if err != nil {
		return err
	}
	for {
		err = column()
		if err != nil {
			return err
		}
		if !a.acceptComma() {
			break
		}
	}
	a.p.leave()
	return a.punct(TokenRParen, "')' after COLUMNS")
}

// jsonColumn parses one column of JSON_TABLE.
func (a *callArgs) jsonColumn() error {
	if a.p.isWord("nested") && (a.p.isWordAt(1, "path") || a.p.peek().Type == TokenString) {
		return a.nestedColumns()
	}
	err := a.label("column name")
	if err != nil {
		return err
	}
	if a.accept("for", "ordinality") {
		return nil
	}
	err = a.typeName()
	if err != nil {
		return err
	}
	err = a.format()
	if err != nil {
		return err
	}
	a.accept("exists")
	if a.accept("path") {
		err = a.expr()
		if err != nil {
			return err
		}
	}
	for !a.atEnd() && a.p.tokType() != TokenComma {
		ok, err := a.jsonOption()
		if err != nil {
			return err
		}
		if !ok {
			return a.p.errf(a.p.cur(), "unexpected token in JSON_TABLE column")
		}
	}
	return nil
}

// nestedColumns parses NESTED [PATH] path [AS name] COLUMNS (...).
func (a *callArgs) nestedColumns() error {
	a.accept("nested")
	a.accept("path")
	err := a.expr()
	if err != nil {
		return err
	}
	if a.accept("as") {
		err = a.label("path name")
		if err != nil {
			return err
		}
	}
	if !a.accept("columns") {
		return a.p.errf(a.p.cur(), "expected COLUMNS after NESTED PATH")
	}
	return a.columns(a.jsonColumn)
}

package pgparse

// nameKeyword reports whether kw is a pgparse keyword that PostgreSQL does not
// reserve, so that it can also name a column, a table or a function.
func nameKeyword(kw keyword) bool {
	switch kw {
	case kwBy, kwRecursive, kwInsert, kwUpdate, kwSet, kwDelete, kwConflict,
		kwNothing, kwNulls, kwFirst, kwLast, kwOver, kwPartition, kwAlter, kwDrop,
		kwValues, kwBetween, kwExists, kwInterval:
		return true
	}
	return false
}

// bareLabel reports whether kw can be a column label without AS. PostgreSQL
// allows every keyword there, except those that can continue the statement.
func bareLabel(kw keyword) bool {
	switch kw {
	case kwArray, kwAs, kwCreate, kwExcept, kwFrom, kwGroup, kwHaving,
		kwIntersect, kwInto, kwLimit, kwOffset, kwOn, kwOrder, kwOver, kwReturning,
		kwUnion, kwWhere, kwWith:
		return false
	}
	return true
}

// funcKeyword reports whether kw is a keyword that PostgreSQL allows as a
// function name but not as a column name.
func funcKeyword(kw keyword) bool {
	switch kw {
	case kwLeft, kwRight, kwFull, kwInner, kwOuter, kwCross, kwJoin, kwLike,
		kwILike, kwIs:
		return true
	}
	return false
}

// wordTable starts the "TABLE name" query.
const wordTable = "table"

// wordCollation starts COLLATION FOR (expr).
const wordCollation = "collation"

// isName reports whether t can be a column, table or alias name.
func isName(t *token) bool {
	return t.Type == TokenIdent || nameKeyword(t.kw)
}

// valueFunc reports whether the lowercase word w is an SQL value function,
// which PostgreSQL calls without parentheses. In quotes, the same word is an
// ordinary name.
func valueFunc(w string) bool {
	switch w {
	case "user", "current_user", "session_user", "system_user", "current_role",
		"current_catalog", "current_schema", "current_date", "current_time",
		"current_timestamp", "localtime", "localtimestamp":
		return true
	}
	return false
}

// reservedWord reports whether the lowercase word w needs quotes as a name,
// although it is not a pgparse keyword.
//
// bareIdent depends on one fact: each word here with an underscore is a value
// function.
func reservedWord(w string) bool {
	switch w {
	case wordAnalyse, wordAnalyze, "asymmetric", "authorization", "binary", "both",
		"check", "collate", wordCollation, "column", "concurrently", "constraint",
		"deferrable", "fetch", "for", "foreign", "freeze", wordGrant, "initially",
		"isnull", "lateral", "leading", "natural", "notnull", "only", "overlaps",
		"placing", "primary", "references", "similar", "symmetric", "table",
		"tablesample", "to", "trailing", "unique", "variadic", "verbose", "window",
		// The SQL value functions; see valueFunc.
		"user", "current_user", "session_user", "system_user", "current_role",
		"current_catalog", "current_schema", "current_date", "current_time",
		"current_timestamp", "localtime", "localtimestamp":
		return true
	}
	return false
}

// syntaxFunc reports whether the lowercase word w names a function that has its
// own syntax, so that the quoted name is a different function.
func syntaxFunc(w string) bool {
	switch w {
	case "coalesce", "greatest", "least", "nullif", "normalize", "row", "grouping",
		"merge_action", wordOperator:
		return true
	}
	return isSpecialFunc(w)
}

// typeWord reports whether the lowercase word w is a type or a special function
// in PostgreSQL's grammar, so that a function with that name needs quotes. The
// words are the col_name_keyword list of gram.y.
func typeWord(w string) bool {
	switch w {
	case "between", "bigint", "bit", "boolean", "char", "character", "dec", "decimal",
		"exists", "float", "inout", "int", "integer", "interval", "national", "nchar",
		"none", "numeric", "out", "precision", "real", "setof", "smallint", wordTime,
		wordTimestamp, "values", "varchar", "xmlconcat":
		return true
	}
	return syntaxFunc(w)
}

// isWordAt reports whether the token n places after the current one is the
// lowercase word s, unquoted, in any letter case.
func (p *parser) isWordAt(n int, s string) bool {
	t := &p.toks[min(p.pos+n, len(p.toks)-1)]
	return (t.Type == TokenIdent || t.Type == TokenKeyword) && wordEqual(p.text(t), s)
}

// acceptWords consumes the lowercase words in order, or nothing when the next
// tokens differ.
func (p *parser) acceptWords(words ...string) bool {
	for i, w := range words {
		if !p.isWordAt(i, w) {
			return false
		}
	}
	for range words {
		p.advance()
	}
	return true
}

// parseQualified parses name[.name[.name]] as a table name with no alias.
func (p *parser) parseQualified() (*TableName, error) {
	var buf [3]string
	parts := buf[:0]
	for {
		name, err := p.parseIdent("table name")
		if err != nil {
			return nil, err
		}
		parts = append(parts, name)
		if !p.acceptType(TokenDot) {
			break
		}
	}
	tn := &TableName{}
	return tn, p.setTableName(tn, parts)
}

// setTableName stores the dotted name parts in tn.
func (p *parser) setTableName(tn *TableName, parts []string) error {
	switch len(parts) {
	case 1:
		tn.Name = parts[0]
	case 2:
		tn.Schema, tn.Name = parts[0], parts[1]
	case 3:
		tn.Catalog, tn.Schema, tn.Name = parts[0], parts[1], parts[2]
	default:
		return p.errf(p.cur(), "table name has too many qualifiers")
	}
	return nil
}

// parseOnly consumes ONLY before a table name. paren is true when the name that
// follows is in parentheses.
func (p *parser) parseOnly() (only, paren bool) {
	if !p.isWord("only") {
		return false, false
	}
	if next := p.peek(); next.Type != TokenLParen && !isName(next) {
		return false, false // a table with the name "only"
	}
	p.advance()
	return true, p.acceptType(TokenLParen)
}

// parseTarget parses the target table of a data-modifying statement:
// [ONLY] name [*].
func (p *parser) parseTarget() (*TableName, error) {
	only, paren := p.parseOnly()
	tn, err := p.parseQualified()
	if err != nil {
		return nil, err
	}
	tn.Only = only
	if paren {
		_, err = p.expectType(TokenRParen, "')' after ONLY")
		return tn, err
	}
	p.acceptType(TokenStar)
	return tn, nil
}

// isIdent reports whether the current token is an identifier equal
// (case-insensitively) to s. It is used for the words that are not pgparse
// keywords, which the lexer treats as ordinary identifiers.
func (p *parser) isIdent(s string) bool {
	t := &p.toks[p.pos]
	return t.Type == TokenIdent && wordEqual(p.text(t), s)
}

package pgparse

import "strings"

// The SQL special functions: they use keyword-delimited argument syntax
// rather than a plain comma-separated list.
const (
	fnExtract   = "extract"
	fnSubstring = "substring"
	fnPosition  = "position"
	fnTrim      = "trim"
	fnOverlay   = "overlay"
)

// typeWord reports whether the lowercase identifier w may introduce a typed
// string literal, e.g. date '2020-01-01' or timestamp '...'. These words are
// not reserved keywords in pgparse, so the lexer yields them as identifiers.
func typeWord(w string) bool {
	switch w {
	case "date", "time", "timestamp", "timestamptz", "numeric", "decimal",
		"real", "money", "uuid", "json", "jsonb", "bytea", "bool", "boolean",
		"inet", "cidr", "macaddr", "point", "line", "lseg", "box", "path",
		"polygon", "circle", "tsvector", "tsquery", "xml", "bit", "varbit",
		"oid", "int2", "int4", "int8", "float4", "float8":
		return true
	}
	return false
}

func isTypeWord(s string) bool {
	return typeWord(s) || typeWord(strings.ToLower(s))
}

// intervalUnit reports whether the lowercase identifier w is a trailing
// qualifier allowed after INTERVAL 'literal'.
func intervalUnit(w string) bool {
	switch w {
	case "year", "years", "month", "months", "day", "days", "hour", "hours",
		"minute", "minutes", "second", "seconds", "week", "weeks", "decade",
		"century", "millennium", "microsecond", "microseconds", "millisecond",
		"milliseconds", "to":
		return true
	}
	return false
}

func isIntervalUnit(t Token) bool {
	if t.Type != TokenIdent {
		return false
	}
	return intervalUnit(strings.ToLower(t.Val))
}

func isSpecialFunc(name string) bool {
	switch strings.ToLower(name) {
	case fnExtract, fnSubstring, fnPosition, fnTrim, fnOverlay:
		return true
	}
	return false
}

// identIs reports whether t is an identifier equal (case-insensitively) to s.
// It is used for the non-reserved words that appear inside special functions
// (from, for, placing) which the lexer treats as ordinary identifiers.
func identIs(t Token, s string) bool {
	return t.Type == TokenIdent && strings.EqualFold(t.Val, s)
}

// parseSpecialArgs parses the keyword-delimited argument grammar of the SQL
// special functions, populating fc.Args. The caller has already consumed '('
// and is responsible for the closing ')'.
func (p *parser) parseSpecialArgs(fc *FuncCall) error {
	var err error
	switch strings.ToLower(fc.Name) {
	case fnExtract:
		fc.Args, err = p.parseExtractArgs()
	case fnPosition:
		fc.Args, err = p.parsePositionArgs()
	case fnTrim:
		fc.Args, err = p.parseTrimArgs()
	default:
		fc.Args, err = p.parseSubstringArgs()
	}
	return err
}

// parseExtractArgs parses extract(field FROM source).
func (p *parser) parseExtractArgs() ([]Expr, error) {
	field := p.cur()
	if field.Type != TokenIdent && field.Type != TokenKeyword {
		return nil, p.errf(field, "expected field name in extract()")
	}
	p.advance()
	if !p.acceptKw(kwFrom) {
		return nil, p.errf(p.cur(), "expected FROM in extract()")
	}
	src, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return []Expr{&Literal{Kind: LitString, Val: strings.ToLower(field.Val)}, src}, nil
}

// parsePositionArgs parses position(substr IN string). The needle is parsed
// below comparison level so it does not swallow the IN.
func (p *parser) parsePositionArgs() ([]Expr, error) {
	needle, err := p.parseOtherOp()
	if err != nil {
		return nil, err
	}
	if !p.acceptKw(kwIn) {
		return nil, p.errf(p.cur(), "expected IN in position()")
	}
	hay, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return []Expr{needle, hay}, nil
}

// parseTrimArgs parses trim([leading|trailing|both] [chars] [FROM] string).
func (p *parser) parseTrimArgs() ([]Expr, error) {
	if id := p.cur(); identIs(id, "leading") || identIs(id, "trailing") || identIs(id, "both") {
		p.advance()
	}
	first, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	args := []Expr{first}
	if p.acceptKw(kwFrom) {
		str, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		args = append(args, str)
	}
	return args, nil
}

// parseSubstringArgs parses the arguments of substring and overlay:
// expr [FROM expr] [FOR expr] [PLACING expr], or the plain comma-separated
// form.
func (p *parser) parseSubstringArgs() ([]Expr, error) {
	first, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	args := []Expr{first}
	for p.acceptType(TokenComma) || p.acceptKw(kwFrom) || p.acceptIdent("for") || p.acceptIdent("placing") {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		args = append(args, e)
	}
	return args, nil
}

// acceptIdent consumes the current token if it is the identifier s (case
// insensitive). Unlike acceptWord, it does not match a keyword.
func (p *parser) acceptIdent(s string) bool {
	if identIs(p.cur(), s) {
		p.advance()
		return true
	}
	return false
}

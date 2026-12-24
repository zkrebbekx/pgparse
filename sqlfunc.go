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
	fnJSONArray = "json_array"
)

const (
	wordOperator = "operator"
	wordOn       = "on"
	wordNull     = "null"
	wordWith     = "with"
	wordWithout  = "without"
	wordError    = "error"
	wordEmpty    = "empty"
	wordUnknown  = "unknown"
	wordJSON     = "json"
)

// isSpecialFunc reports whether the lowercase name has arguments with keywords.
func isSpecialFunc(name string) bool {
	switch name {
	case fnExtract, fnSubstring, fnPosition, fnTrim, fnOverlay, "treat":
		return true
	}
	return isJSONFunc(name) || isXMLFunc(name)
}

// isJSONFunc reports whether name is an SQL/JSON function.
func isJSONFunc(name string) bool {
	switch name {
	case wordJSON, "json_scalar", "json_serialize", "json_object", fnJSONArray,
		"json_objectagg", "json_arrayagg", "json_query", "json_exists",
		"json_value", "json_table":
		return true
	}
	return false
}

// isXMLFunc reports whether name is an SQL/XML function with keywords.
func isXMLFunc(name string) bool {
	switch name {
	case "xmlelement", "xmlattributes", "xmlforest", "xmlnamespaces", "xmlparse",
		"xmlpi", "xmlroot", "xmlserialize", "xmlexists", "xmltable":
		return true
	}
	return false
}

// callArgs gathers the arguments of a function that has keywords between them.
// The words since the last argument are in text.
type callArgs struct {
	p    *parser
	fc   *FuncCall
	text []string
	buf  [4]string // the first storage of text
}

// parseSpecialArgs parses the arguments of the special function fc. The caller
// has already consumed '(' and is responsible for the closing ')'.
func (p *parser) parseSpecialArgs(fc *FuncCall) error {
	a := &callArgs{p: p, fc: fc}
	a.text = a.buf[:0]
	fc.Args, fc.Keywords = make([]Expr, 0, 3), make([]string, 0, 3)
	var err error
	switch {
	case isJSONFunc(fc.Name):
		err = a.json()
	case isXMLFunc(fc.Name):
		err = a.xml()
	default:
		err = a.standard()
	}
	if err != nil {
		return err
	}
	a.finish()
	if len(fc.Args) == 0 {
		fc.Args = nil
	}
	return nil
}

// finish stores the words after the last argument, and drops Keywords when the
// call has the ordinary comma-separated form.
func (a *callArgs) finish() {
	if len(a.text) > 0 {
		a.fc.Keywords = append(a.fc.Keywords, strings.Join(a.text, " "))
	}
	for _, k := range a.fc.Keywords {
		if k != "" {
			return
		}
	}
	a.fc.Keywords = nil
}

// add appends the words to the text before the next argument.
func (a *callArgs) add(words ...string) { a.text = append(a.text, words...) }

// comma records a comma. It joins the word before it.
func (a *callArgs) comma() {
	if n := len(a.text); n > 0 {
		a.text[n-1] += ","
	} else {
		a.text = append(a.text, ",")
	}
}

// accept consumes the lowercase words in order and records them in upper case.
func (a *callArgs) accept(words ...string) bool {
	if !a.p.acceptWords(words...) {
		return false
	}
	for _, w := range words {
		a.add(upperWord(w))
	}
	return true
}

// upperWord returns w in upper case, without an allocation for the words of the
// standard functions.
func upperWord(w string) string {
	switch w {
	case "from":
		return sqlFrom
	case "for":
		return "FOR"
	case "in":
		return "IN"
	}
	return strings.ToUpper(w)
}

// acceptComma consumes and records a comma.
func (a *callArgs) acceptComma() bool {
	if a.p.acceptType(TokenComma) {
		a.comma()
		return true
	}
	return false
}

// punct consumes and records the punctuation token tt.
func (a *callArgs) punct(tt TokenType, what string) error {
	t, err := a.p.expectType(tt, what)
	if err == nil {
		a.add(a.p.text(&t))
	}
	return err
}

// push records e as the next argument, after the words before it.
func (a *callArgs) push(e Expr) {
	text := ""
	if len(a.text) != 1 || a.text[0] != "," {
		text = strings.Join(a.text, " ")
	}
	a.fc.Args = append(a.fc.Args, e)
	a.fc.Keywords = append(a.fc.Keywords, text)
	a.text = a.text[:0]
}

// expr parses an expression as the next argument.
func (a *callArgs) expr() error {
	e, err := a.p.parseCallArg()
	if err != nil {
		return err
	}
	a.push(e)
	return nil
}

// label parses a name and records it.
func (a *callArgs) label(what string) error {
	name, err := a.p.parseAttrName(what)
	if err == nil {
		a.add(quoteIdent(name))
	}
	return err
}

// typeName parses a type name and records it.
func (a *callArgs) typeName() error {
	typ, err := a.p.parseTypeName()
	if err == nil {
		a.add(typ)
	}
	return err
}

// atEnd reports whether the current token closes the argument list.
func (a *callArgs) atEnd() bool { return a.p.tokType() == TokenRParen }

// standard parses the arguments of extract, position, trim, overlay, substring
// and treat.
func (a *callArgs) standard() error {
	switch a.fc.Name {
	case fnExtract:
		return a.extract()
	case fnPosition:
		return a.position()
	case fnTrim:
		return a.trim()
	case fnSubstring, fnOverlay:
		if a.atEnd() {
			return nil
		}
		return a.exprsBetween("from", "for", "placing", "similar", "escape")
	}
	if err := a.expr(); err != nil {
		return err
	}
	if !a.accept("as") {
		return a.p.errf(a.p.cur(), "expected AS in treat()")
	}
	return a.typeName()
}

// exprsBetween parses expressions with a comma or one of the words between them.
func (a *callArgs) exprsBetween(words ...string) error {
	for {
		if err := a.expr(); err != nil {
			return err
		}
		if a.acceptComma() {
			continue
		}
		found := false
		for _, w := range words {
			found = found || a.accept(w)
		}
		if !found {
			return nil
		}
	}
}

// extract parses extract(field FROM source).
func (a *callArgs) extract() error {
	field := a.p.cur()
	var name string
	switch field.Type {
	case TokenIdent, TokenKeyword:
		name = a.p.identText(field)
	case TokenString:
		name = unquoteString(a.p.text(&field))
	default:
		return a.p.errf(field, "expected field name in extract()")
	}
	a.p.advance()
	a.push(a.p.newLiteral(LitString, name))
	if !a.accept("from") {
		return a.p.errf(a.p.cur(), "expected FROM in extract()")
	}
	return a.expr()
}

// position parses position(substr IN string). The needle is parsed below
// comparison level so it does not swallow the IN.
func (a *callArgs) position() error {
	needle, err := a.p.parseBinary(precOther)
	if err != nil {
		return err
	}
	a.push(needle)
	if !a.accept("in") {
		return a.p.errf(a.p.cur(), "expected IN in position()")
	}
	hay, err := a.p.parseBinary(precOther)
	if err != nil {
		return err
	}
	a.push(hay)
	return nil
}

// trim parses trim([LEADING|TRAILING|BOTH] [chars] [FROM] string).
func (a *callArgs) trim() error {
	if !a.accept("leading") && !a.accept("trailing") {
		a.accept("both")
	}
	a.accept("from")
	return a.exprsBetween("from")
}

// callText returns the words before argument i of f, or "" for a plain comma.
func (f *FuncCall) callText(i int) string {
	if i < len(f.Keywords) {
		return f.Keywords[i]
	}
	return ""
}

// keywordArgs renders the arguments of f with the keywords between them.
func (d *deparser) keywordArgs(f *FuncCall) {
	if f.Subquery != nil {
		d.selectStmt(f.Subquery)
	}
	for i, e := range f.Args {
		text := f.callText(i)
		switch {
		case i == 0 && text == "":
		case i == 0:
			d.ws(text + " ")
		case text == "" || text[0] == ',':
			d.ws("," + strings.TrimPrefix(text, ","))
			d.char(' ')
		default:
			d.ws(" " + text + " ")
		}
		if f.Name == fnExtract && i == 0 {
			d.extractField(e)
		} else {
			d.expr(e)
		}
	}
	d.callOrder(f)
	if len(f.Keywords) > len(f.Args) {
		if len(f.Args) > 0 || f.Subquery != nil {
			d.char(' ')
		}
		d.ws(f.Keywords[len(f.Args)])
	}
}

// extractField renders the field of extract(field FROM source).
func (d *deparser) extractField(e Expr) {
	lit, ok := e.(*Literal)
	if ok && lit.Kind == LitString && quoteIdent(lit.Val) == lit.Val {
		d.ws(lit.Val) // field name, emitted bare
		return
	}
	d.expr(e)
}

// defaultKeywords returns the keywords for a call that has none, when its
// function needs them.
func defaultKeywords(f *FuncCall) []string {
	if len(f.Args) != 2 {
		return nil
	}
	switch f.Name {
	case fnExtract:
		return []string{"", sqlFrom}
	case fnPosition:
		return []string{"", "IN"}
	}
	return nil
}

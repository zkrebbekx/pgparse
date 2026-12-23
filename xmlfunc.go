package pgparse

// xml parses the arguments of an SQL/XML function.
func (a *callArgs) xml() error {
	switch a.fc.Name {
	case "xmlelement", "xmlpi":
		return a.xmlNamed()
	case "xmlparse":
		if err := a.document(); err != nil {
			return err
		}
		if !a.accept("preserve", "whitespace") {
			a.accept("strip", "whitespace")
		}
		return nil
	case "xmlserialize":
		return a.xmlSerialize()
	case "xmlroot":
		return a.xmlRoot()
	case "xmlexists":
		return a.xmlPassing()
	case "xmltable":
		return a.xmlTable()
	}
	return a.labelled()
}

// xmlNamed parses NAME label [, expr]*.
func (a *callArgs) xmlNamed() error {
	if !a.accept("name") {
		return a.p.errf(a.p.cur(), "expected NAME")
	}
	if err := a.label("XML name"); err != nil {
		return err
	}
	if !a.acceptComma() {
		return nil
	}
	return a.exprsBetween()
}

// labelled parses [DEFAULT] expr [AS label] [, ...], the arguments of
// xmlattributes, xmlforest and xmlnamespaces.
func (a *callArgs) labelled() error {
	for {
		a.accept("default")
		err := a.expr()
		if err != nil {
			return err
		}
		if a.accept("as") {
			err = a.label("label")
			if err != nil {
				return err
			}
		}
		if !a.acceptComma() {
			return nil
		}
	}
}

// document parses DOCUMENT|CONTENT expr.
func (a *callArgs) document() error {
	if !a.accept("document") && !a.accept("content") {
		return a.p.errf(a.p.cur(), "expected DOCUMENT or CONTENT")
	}
	return a.expr()
}

// xmlSerialize parses DOCUMENT|CONTENT expr AS type [[NO] INDENT].
func (a *callArgs) xmlSerialize() error {
	if err := a.document(); err != nil {
		return err
	}
	if !a.accept("as") {
		return a.p.errf(a.p.cur(), "expected AS in xmlserialize()")
	}
	if err := a.typeName(); err != nil {
		return err
	}
	if !a.accept("indent") {
		a.accept("no", "indent")
	}
	return nil
}

// xmlRoot parses expr, VERSION expr|NO VALUE [, STANDALONE YES|NO|NO VALUE].
func (a *callArgs) xmlRoot() error {
	if err := a.expr(); err != nil {
		return err
	}
	if !a.acceptComma() || !a.accept("version") {
		return a.p.errf(a.p.cur(), "expected VERSION in xmlroot()")
	}
	if !a.accept("no", "value") {
		if err := a.expr(); err != nil {
			return err
		}
	}
	if !a.acceptComma() {
		return nil
	}
	if !a.accept("standalone") {
		return a.p.errf(a.p.cur(), "expected STANDALONE in xmlroot()")
	}
	if !a.accept("yes") && !a.accept("no", "value") && !a.accept("no") {
		return a.p.errf(a.p.cur(), "expected YES or NO after STANDALONE")
	}
	return nil
}

// xmlPassing parses expr PASSING [BY REF|VALUE] expr [BY REF|VALUE].
func (a *callArgs) xmlPassing() error {
	if err := a.expr(); err != nil {
		return err
	}
	if !a.accept("passing") {
		return a.p.errf(a.p.cur(), "expected PASSING")
	}
	a.passingMechanism()
	if err := a.expr(); err != nil {
		return err
	}
	a.passingMechanism()
	return nil
}

func (a *callArgs) passingMechanism() {
	if !a.accept("by", "ref") {
		a.accept("by", "value")
	}
}

// xmlTable parses [XMLNAMESPACES(...),] expr PASSING expr COLUMNS column [, ...].
func (a *callArgs) xmlTable() error {
	if a.p.isWord("xmlnamespaces") {
		if err := a.expr(); err != nil {
			return err
		}
		if !a.acceptComma() {
			return a.p.errf(a.p.cur(), "expected ',' after XMLNAMESPACES")
		}
	}
	if err := a.xmlPassing(); err != nil {
		return err
	}
	if !a.accept("columns") {
		return a.p.errf(a.p.cur(), "expected COLUMNS in xmltable()")
	}
	for {
		if err := a.xmlColumn(); err != nil {
			return err
		}
		if !a.acceptComma() {
			return nil
		}
	}
}

// xmlColumn parses one column of XMLTABLE.
func (a *callArgs) xmlColumn() error {
	err := a.label("column name")
	if err != nil {
		return err
	}
	if a.accept("for", "ordinality") {
		return nil
	}
	err = a.typeName()
	for err == nil {
		switch {
		case a.accept("path"), a.accept("default"):
			// PATH and DEFAULT take an expression without a predicate, so that
			// NOT NULL can follow it.
			var e Expr
			e, err = a.p.parseBinary(precOther)
			if err == nil {
				a.push(e)
			}
		case a.accept("not", wordNull), a.accept(wordNull):
		default:
			return nil
		}
	}
	return err
}

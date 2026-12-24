package pgparse

// parseInsert parses INSERT INTO table [(cols)] VALUES ... | SELECT ...
// with optional ON CONFLICT and RETURNING.
func (p *parser) parseInsert(with []*CTE) (*InsertStmt, error) {
	p.advance() // INSERT
	if !p.acceptKw(kwInto) {
		return nil, p.errf(p.cur(), "expected INTO after INSERT")
	}
	tn, err := p.parseQualified()
	if err != nil {
		return nil, err
	}
	if p.acceptKw(kwAs) {
		tn.Alias, err = p.parseIdent("table alias")
		if err != nil {
			return nil, err
		}
	}
	ins := &InsertStmt{With: with, Table: tn}

	if p.isColumnListAhead() {
		ins.Columns, err = p.parseColumnTargets()
		if err != nil {
			return nil, err
		}
	}

	err = p.parseInsertSource(ins)
	if err != nil {
		return nil, err
	}
	if p.isKw(kwOn) {
		ins.OnConflict, err = p.parseOnConflict()
		if err != nil {
			return nil, err
		}
	}
	ins.Returning, ins.ReturningAliases, err = p.parseReturning()
	if err != nil {
		return nil, err
	}
	return ins, nil
}

// parseInsertSource parses the rows that ins inserts: [OVERRIDING ... VALUE]
// and VALUES or a query, or DEFAULT VALUES.
func (p *parser) parseInsertSource(ins *InsertStmt) error {
	switch {
	case p.acceptWords("overriding", "user", "value"):
		ins.Overriding = sqlUser
	case p.acceptWords("overriding", "system", "value"):
		ins.Overriding = "SYSTEM"
	case p.acceptKw(kwDefault):
		if !p.acceptKw(kwValues) {
			return p.errf(p.cur(), "expected VALUES after DEFAULT")
		}
		ins.DefaultValues = true
		return nil
	}
	var err error
	if p.acceptKw(kwValues) {
		ins.Rows, err = p.parseValuesRows()
		// With a set operation or a clause such as ORDER BY, VALUES is a query.
		if err == nil && p.queryContinues() {
			ins.Select, err = p.parseSelectFrom(&SelectStmt{Values: ins.Rows})
			ins.Rows = nil
		}
		return err
	}
	if !p.isSelectStart() && p.tokType() != TokenLParen {
		return p.errf(p.cur(), "expected VALUES, SELECT, or DEFAULT VALUES in INSERT")
	}
	ins.Select, err = p.parseSelect()
	return err
}

// parseReturning parses the optional RETURNING clause of a data-modifying
// statement: RETURNING [WITH (OLD|NEW AS name, ...)] targets.
func (p *parser) parseReturning() ([]SelectItem, ReturningAliases, error) {
	var names ReturningAliases
	if !p.acceptKw(kwReturning) {
		return nil, names, nil
	}
	if p.acceptKw(kwWith) {
		if err := p.parseReturningAliases(&names); err != nil {
			return nil, names, err
		}
	}
	if p.atSelectListEnd() {
		return nil, names, p.errf(p.cur(), "expected an expression after RETURNING")
	}
	items, err := p.parseSelectList()
	return items, names, err
}

// parseReturningAliases parses (OLD|NEW AS name [, ...]) into names.
func (p *parser) parseReturningAliases(names *ReturningAliases) error {
	if _, err := p.expectType(TokenLParen, "'(' after RETURNING WITH"); err != nil {
		return err
	}
	for {
		target := &names.New
		if p.acceptWord("old") {
			target = &names.Old
		} else if err := p.expectWord("new"); err != nil {
			return err
		}
		if !p.acceptKw(kwAs) || *target != "" {
			return p.errf(p.cur(), "expected one AS name for each of OLD and NEW")
		}
		name, err := p.parseIdent("row alias")
		if err != nil {
			return err
		}
		*target = name
		if !p.acceptType(TokenComma) {
			break
		}
	}
	_, err := p.expectType(TokenRParen, "')' after RETURNING WITH")
	return err
}

// parseDMLWhere parses the condition after the WHERE of UPDATE or DELETE, which
// can be CURRENT OF cursor.
func (p *parser) parseDMLWhere() (Expr, error) {
	if !p.acceptWords("current", "of") {
		return p.parseExpr()
	}
	cursor, err := p.parseIdent("cursor name")
	if err != nil {
		return nil, err
	}
	return &CurrentOfExpr{Cursor: cursor}, nil
}

// parseValue parses an expression, or DEFAULT, as the value of a column.
func (p *parser) parseValue() (Expr, error) {
	if p.acceptKw(kwDefault) {
		return p.newLiteral(LitDefault, "DEFAULT"), nil
	}
	return p.parseExpr()
}

func (p *parser) parseValuesRows() ([][]Expr, error) {
	var rows [][]Expr
	for {
		if _, err := p.expectType(TokenLParen, "'(' before VALUES row"); err != nil {
			return nil, err
		}
		base := len(p.scratch.exprs)
		for {
			e, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			p.scratch.exprs = append(p.scratch.exprs, e)
			if !p.acceptType(TokenComma) {
				break
			}
		}
		if _, err := p.expectType(TokenRParen, "')' after VALUES row"); err != nil {
			return nil, err
		}
		rows = append(rows, p.popExprs(base))
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return rows, nil
}

func (p *parser) parseOnConflict() (*OnConflict, error) {
	p.advance() // ON
	if !p.acceptKw(kwConflict) {
		return nil, p.errf(p.cur(), "expected CONFLICT after ON")
	}
	oc := &OnConflict{}
	if err := p.parseConflictTarget(oc); err != nil {
		return nil, err
	}
	if !p.acceptKw(kwDo) {
		return nil, p.errf(p.cur(), "expected DO in ON CONFLICT")
	}
	if p.acceptKw(kwNothing) {
		oc.DoNothing = true
		return oc, nil
	}
	if !p.acceptKw(kwUpdate) {
		return nil, p.errf(p.cur(), "expected UPDATE or NOTHING after DO")
	}
	if !p.acceptKw(kwSet) {
		return nil, p.errf(p.cur(), "expected SET after DO UPDATE")
	}
	asgs, err := p.parseAssignments()
	if err != nil {
		return nil, err
	}
	oc.DoUpdate = asgs
	if p.acceptKw(kwWhere) {
		oc.UpdateWhere, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	return oc, nil
}

// parseConflictTarget parses the optional conflict target of oc:
// ON CONSTRAINT name, or (targets) [WHERE predicate].
func (p *parser) parseConflictTarget(oc *OnConflict) error {
	var err error
	switch {
	case p.acceptWord("on") || p.isWord("constraint"):
		err = p.expectWord("constraint")
		if err != nil {
			return err
		}
		oc.Constraint, err = p.parseIdent("constraint name")
	case p.isColumnListAhead():
		oc.Targets, err = p.parseExprTargets()
		if err == nil && p.acceptKw(kwWhere) {
			oc.IndexWhere, err = p.parseExpr()
		}
	}
	return err
}

// parseUpdate parses UPDATE table SET ... [FROM ...] [WHERE ...] [RETURNING ...].
func (p *parser) parseUpdate(with []*CTE) (*UpdateStmt, error) {
	p.advance() // UPDATE
	tn, err := p.parseTarget()
	if err != nil {
		return nil, err
	}
	tn.Alias, _, err = p.parseTableAlias()
	if err != nil {
		return nil, err
	}
	up := &UpdateStmt{With: with, Table: tn}
	if !p.acceptKw(kwSet) {
		return nil, p.errf(p.cur(), "expected SET in UPDATE")
	}
	up.Set, err = p.parseAssignments()
	if err != nil {
		return nil, err
	}
	if p.acceptKw(kwFrom) {
		up.From, err = p.parseFromList()
		if err != nil {
			return nil, err
		}
	}
	if p.acceptKw(kwWhere) {
		up.Where, err = p.parseDMLWhere()
		if err != nil {
			return nil, err
		}
	}
	up.Returning, up.ReturningAliases, err = p.parseReturning()
	if err != nil {
		return nil, err
	}
	return up, nil
}

// parseDelete parses DELETE FROM table [USING ...] [WHERE ...] [RETURNING ...].
func (p *parser) parseDelete(with []*CTE) (*DeleteStmt, error) {
	p.advance() // DELETE
	if !p.acceptKw(kwFrom) {
		return nil, p.errf(p.cur(), "expected FROM after DELETE")
	}
	tn, err := p.parseTarget()
	if err != nil {
		return nil, err
	}
	tn.Alias, _, err = p.parseTableAlias()
	if err != nil {
		return nil, err
	}
	del := &DeleteStmt{With: with, Table: tn}
	if p.acceptKw(kwUsing) {
		del.Using, err = p.parseFromList()
		if err != nil {
			return nil, err
		}
	}
	if p.acceptKw(kwWhere) {
		del.Where, err = p.parseDMLWhere()
		if err != nil {
			return nil, err
		}
	}
	del.Returning, del.ReturningAliases, err = p.parseReturning()
	if err != nil {
		return nil, err
	}
	return del, nil
}

// parseAssignments parses a SET list: either "col = expr" or the multi-column
// "(col, ...) = (expr, ...)" / "(col, ...) = (SELECT ...)" form, comma-separated.
func (p *parser) parseAssignments() ([]Assignment, error) {
	var asgs []Assignment
	for {
		a, err := p.parseAssignment()
		if err != nil {
			return nil, err
		}
		asgs = append(asgs, a)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	return asgs, nil
}

func (p *parser) parseAssignment() (Assignment, error) {
	if p.tokType() == TokenLParen {
		return p.parseMultiAssignment()
	}
	// The target is a column, possibly with a subscript or field indirection
	// (e.g. tags[1], composite.field).
	lhs, err := p.parsePostfix()
	if err != nil {
		return Assignment{}, err
	}
	var a Assignment
	if cr, ok := lhs.(*ColumnRef); ok && len(cr.Parts) == 1 {
		a.Column = cr.Parts[0]
	} else {
		a.Target = lhs
	}
	if !p.acceptType(TokenEq) {
		return Assignment{}, p.errf(p.cur(), "expected '=' in assignment")
	}
	a.Value, err = p.parseValue()
	if err != nil {
		return Assignment{}, err
	}
	return a, nil
}

// parseMultiAssignment parses "(a, b) = (v1, v2)", "(a, b) = (SELECT ...)" or
// "(a, b) = ROW(...)".
func (p *parser) parseMultiAssignment() (Assignment, error) {
	a, err := p.parseMultiTarget()
	if err != nil {
		return Assignment{}, err
	}
	if !p.acceptType(TokenEq) {
		return Assignment{}, p.errf(p.cur(), "expected '=' after column list")
	}
	if p.tokType() != TokenLParen {
		a.Value, err = p.parseExpr()
		return a, err
	}
	p.advance() // (
	if p.isKw(kwDefault) {
		a.Values, err = p.parseValueList(nil)
	} else {
		var sub *SelectStmt
		var first Expr
		sub, first, err = p.parseSubqueryOrExpr()
		switch {
		case err != nil:
		case sub != nil:
			a.Value = &SubqueryExpr{Select: sub}
		default:
			a.Values, err = p.parseValueList(first)
		}
	}
	if err != nil {
		return Assignment{}, err
	}
	if _, err := p.expectType(TokenRParen, "')' after value list"); err != nil {
		return Assignment{}, err
	}
	return a, nil
}

// parseMultiTarget parses the target list of a multi-column assignment.
func (p *parser) parseMultiTarget() (Assignment, error) {
	start := p.pos
	cols, err := p.parseNameList()
	if err == nil {
		return Assignment{Columns: cols}, nil
	}
	// One of the targets can have a subscript or a field.
	p.pos = start
	var a Assignment
	for p.advance(); ; p.advance() { // ( or ,
		target, targetErr := p.parsePostfix()
		if targetErr != nil {
			return a, err
		}
		a.Targets = append(a.Targets, target)
		if p.tokType() != TokenComma {
			break
		}
	}
	if !p.acceptType(TokenRParen) {
		return a, err
	}
	return a, nil
}

// parseValueList parses the values after first, or all of them when first is
// nil. A value can be DEFAULT.
func (p *parser) parseValueList(first Expr) ([]Expr, error) {
	base := len(p.scratch.exprs)
	if first != nil {
		p.scratch.exprs = append(p.scratch.exprs, first)
	}
	for first == nil || p.acceptType(TokenComma) {
		e, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		first = e
		p.scratch.exprs = append(p.scratch.exprs, e)
	}
	return p.popExprs(base), nil
}

// parseColumnTargets parses an INSERT column list "(target, ...)" where each
// target is a column with optional subscript/field indirection (f, f[1],
// f[1:2], f[1].g). Targets are stored as their rendered text.
func (p *parser) parseColumnTargets() ([]string, error) {
	if _, err := p.expectType(TokenLParen, "'('"); err != nil {
		return nil, err
	}
	var out []string
	for {
		e, err := p.parsePostfix()
		if err != nil {
			return nil, err
		}
		out = append(out, Deparse(e))
		if !p.acceptType(TokenComma) {
			break
		}
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return out, nil
}

// parseExprTargets parses an ON CONFLICT target list "(expr, ...)", which may
// contain expressions (e.g. lower(name)). Targets are stored as rendered text.
func (p *parser) parseExprTargets() ([]string, error) {
	if _, err := p.expectType(TokenLParen, "'('"); err != nil {
		return nil, err
	}
	var out []string
	for {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		target := Deparse(e)
		if isName(&p.toks[p.pos]) { // operator class
			class, err := p.parseQualified()
			if err != nil {
				return nil, err
			}
			target += " " + Deparse(class)
		}
		out = append(out, target)
		if !p.acceptType(TokenComma) {
			break
		}
	}
	if _, err := p.expectType(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return out, nil
}

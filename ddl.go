package pgparse

import (
	"slices"
	"strings"
)

// This file parses the DDL statements on relations. The words of the DDL grammar,
// such as TABLE, COLUMN and KEY, are not in the keyword table, because most of
// them are ordinary names elsewhere. See phrase.go for the helpers.

func (p *parser) isWord(s string) bool {
	t := &p.toks[p.pos]
	return (t.Type == TokenIdent || t.Type == TokenKeyword) && wordEqual(p.text(t), s)
}

// wordEqual reports whether v is the lowercase ASCII word, in any letter case.
func wordEqual(v, word string) bool {
	if len(v) != len(word) {
		return false
	}
	for i := range len(v) {
		if lowerByte(v[i]) != word[i] {
			return false
		}
	}
	return true
}

// lowerByte returns c in lower case when it is an ASCII letter.
func lowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		c += 'a' - 'A'
	}
	return c
}

func (p *parser) acceptWord(s string) bool {
	if p.isWord(s) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) expectWord(s string) error {
	if !p.acceptWord(s) {
		return p.errf(p.cur(), "expected %q", s)
	}
	return nil
}

// ---------------------------------------------------------------------------
// CREATE
// ---------------------------------------------------------------------------

// createWords holds the words between CREATE and the object type.
type createWords struct {
	orReplace bool
	temporary bool
	unlogged  bool
}

// create parses CREATE.
func (p *parser) create() Stmt {
	p.want("CREATE")
	w := createWords{orReplace: p.eat("OR REPLACE")}
	switch p.eatAny("TEMPORARY", "TEMP", "LOCAL TEMPORARY", "LOCAL TEMP", "GLOBAL TEMPORARY",
		"GLOBAL TEMP", "UNLOGGED") {
	case "":
	case "UNLOGGED":
		w.unlogged = true
	default:
		w.temporary = true
	}
	if s := p.createRelation(w); s != nil {
		return s
	}
	if w.temporary || w.unlogged {
		p.fail()
		return nil
	}
	if s := p.createReplaceable(w.orReplace); s != nil {
		return s
	}
	if w.orReplace {
		p.fail()
		return nil
	}
	return p.createObject()
}

// createRelation parses the rest of CREATE for a table, a view, an index or a
// sequence. It returns nil when another object type is next.
func (p *parser) createRelation(w createWords) Stmt {
	kind := p.eatAny("TABLE", "INDEX", "UNIQUE INDEX", "VIEW", "RECURSIVE VIEW", "MATERIALIZED VIEW",
		"SEQUENCE", "FOREIGN TABLE")
	if kind == "" {
		return nil
	}
	isView := kind == sqlView || kind == "RECURSIVE VIEW"
	if w.orReplace && !isView {
		p.fail()
	}
	switch kind {
	case sqlTable:
		return p.createTable(w)
	case sqlForeignTable:
		return p.createForeignTable()
	case sqlMaterializedView:
		s := &CreateTableAsStmt{Materialized: true, Unlogged: w.unlogged, IfNotExists: p.eat("IF NOT EXISTS")}
		s.Table = p.relation()
		return p.createTableAs(s)
	case sqlSequence:
		return p.createSequence(&CreateSequenceStmt{Temporary: w.temporary, Unlogged: w.unlogged})
	case sqlIndex, "UNIQUE INDEX":
		return p.createIndex(&CreateIndexStmt{Unique: kind == "UNIQUE INDEX"})
	}
	return p.createView(&CreateViewStmt{
		OrReplace: w.orReplace, Temporary: w.temporary, Recursive: kind == "RECURSIVE VIEW",
	})
}

// createReplaceable parses the rest of CREATE for an object type that allows OR
// REPLACE. It returns nil when another object type is next.
func (p *parser) createReplaceable(orReplace bool) Stmt {
	switch kind := p.eatAny("FUNCTION", "PROCEDURE", "TRIGGER", "CONSTRAINT TRIGGER", "RULE", "AGGREGATE",
		"TRANSFORM", "LANGUAGE", "PROCEDURAL LANGUAGE", "TRUSTED LANGUAGE",
		"TRUSTED PROCEDURAL LANGUAGE"); kind {
	case "":
		return nil
	case sqlFunction, sqlProcedure:
		return p.createFunction(&CreateFunctionStmt{OrReplace: orReplace, Procedure: kind == sqlProcedure})
	case sqlTrigger, "CONSTRAINT TRIGGER":
		return p.createTrigger(&CreateTriggerStmt{OrReplace: orReplace, Constraint: kind == "CONSTRAINT TRIGGER"})
	case sqlRule:
		return p.createRule(&CreateRuleStmt{OrReplace: orReplace})
	case sqlAggregate:
		return p.define(&DefineStmt{Kind: kind, OrReplace: orReplace})
	case sqlTransform:
		return p.createTransform(&CreateTransformStmt{OrReplace: orReplace})
	default:
		return p.createLanguage(&CreateLanguageStmt{
			OrReplace: orReplace, Trusted: strings.HasPrefix(kind, "TRUSTED"),
		})
	}
}

// createObject parses the rest of CREATE for the other object types.
func (p *parser) createObject() Stmt {
	switch kind := p.wantAny("TYPE", "SCHEMA", "DOMAIN", "EXTENSION", "ROLE", "USER MAPPING", "USER",
		"GROUP", "POLICY", "OPERATOR CLASS", "OPERATOR FAMILY", "OPERATOR", "CAST", "STATISTICS",
		"COLLATION", "DATABASE", "TABLESPACE", "PUBLICATION", "SUBSCRIPTION", "SERVER",
		"FOREIGN DATA WRAPPER", "EVENT TRIGGER", "ACCESS METHOD", "CONVERSION", "DEFAULT CONVERSION",
		"TEXT SEARCH PARSER", "TEXT SEARCH DICTIONARY", "TEXT SEARCH TEMPLATE",
		"TEXT SEARCH CONFIGURATION"); kind {
	case sqlType:
		return p.createType()
	case sqlSchema:
		return p.createSchema()
	case sqlDomain:
		return p.createDomain()
	case sqlExtension:
		return p.createExtension()
	case sqlRole, sqlUser, sqlGroup:
		return p.createRole(kind)
	case sqlUserMapping:
		return p.userMapping(&UserMappingStmt{})
	case sqlPolicy:
		return p.createPolicy()
	case sqlOperatorClass:
		return p.createOperatorClass()
	case sqlOperatorFamily:
		o := p.objectOf(kind)
		return &CreateOperatorFamilyStmt{Name: o.Name, Using: o.Using}
	case sqlCast:
		return p.createCast()
	case sqlStatistics:
		return p.createStatistics()
	case sqlDatabase:
		return p.createDatabase()
	case sqlTablespace:
		return p.createTablespace()
	case sqlPublication:
		return p.createPublication()
	case sqlSubscription:
		return p.createSubscription()
	case sqlServer:
		return p.createServer()
	case sqlForeignDataWrapper:
		return p.foreignDataWrapper(&ForeignDataWrapperStmt{})
	case sqlEventTrigger:
		return p.createEventTrigger()
	case "ACCESS METHOD":
		return p.createAccessMethod()
	case "CONVERSION", "DEFAULT CONVERSION":
		return p.createConversion(&CreateConversionStmt{Default: kind == "DEFAULT CONVERSION"})
	default: // OPERATOR, COLLATION and TEXT SEARCH
		return p.define(&DefineStmt{Kind: kind})
	}
}

// createTable parses the rest of CREATE TABLE.
func (p *parser) createTable(w createWords) Stmt {
	s := &CreateTableStmt{Temporary: w.temporary, Unlogged: w.unlogged, IfNotExists: p.eat("IF NOT EXISTS")}
	s.Table = p.relation()
	switch {
	case p.eat("OF"):
		s.OfType = p.path()
		p.typedElements(s)
	case p.eat("PARTITION OF"):
		p.partitionOf(s)
	case p.atTableAs():
		return p.createTableAs(&CreateTableAsStmt{
			Table: s.Table, Temporary: s.Temporary, Unlogged: s.Unlogged, IfNotExists: s.IfNotExists,
		})
	default:
		p.tableElements(s)
	}
	if p.eat("PARTITION BY") {
		s.PartitionBy = &PartitionScheme{Strategy: p.name()}
		s.PartitionBy.Keys = p.indexElems()
	}
	st := p.tableStorage()
	s.AccessMethod, s.Options, s.OnCommit, s.Tablespace = st.method, st.options, st.onCommit, st.tablespace
	return s
}

func (p *parser) createForeignTable() Stmt {
	s := &CreateTableStmt{IfNotExists: p.eat("IF NOT EXISTS")}
	s.Table = p.relation()
	if p.eat("PARTITION OF") {
		p.partitionOf(s)
	} else {
		p.tableElements(s)
	}
	p.want("SERVER")
	s.Server = p.name()
	s.ForeignOptions = p.foreignOptions()
	return s
}

// partitionOf parses the parent of a partition, its columns and its values.
func (p *parser) partitionOf(s *CreateTableStmt) {
	s.PartitionOf = p.relation()
	p.typedElements(s)
	s.Bound = p.partitionBound()
}

// atTableAs reports whether the rest of CREATE TABLE is a list of names or a clause
// in front of AS, and not a table definition.
func (p *parser) atTableAs() bool {
	if !p.atTok(TokenLParen) {
		return true
	}
	next := p.toks[min(p.pos+2, len(p.toks)-1)].Type
	return isName(p.peek()) && (next == TokenComma || next == TokenRParen)
}

// createTableAs parses the rest of CREATE TABLE AS or CREATE MATERIALIZED VIEW into
// s, after the name.
func (p *parser) createTableAs(s *CreateTableAsStmt) Stmt {
	s.Columns = p.optParenNames()
	st := p.tableStorage()
	s.AccessMethod, s.Options, s.OnCommit, s.Tablespace = st.method, st.options, st.onCommit, st.tablespace
	p.want("AS")
	if !s.Materialized && p.eat("EXECUTE") {
		s.Query = p.executeStmt()
	} else {
		s.Query = p.query()
	}
	s.NoData = p.noData()
	return s
}

// tableStorage holds the clauses at the end of CREATE TABLE.
type tableStorage struct {
	method     string
	options    []Option
	onCommit   string
	tablespace string
}

func (p *parser) tableStorage() tableStorage {
	var st tableStorage
	if p.eat("USING") {
		st.method = p.name()
	}
	st.options = p.withOptions()
	p.eat("WITHOUT OIDS")
	if p.eat("ON COMMIT") {
		st.onCommit = p.wantAny("DROP", "DELETE ROWS", "PRESERVE ROWS")
	}
	if p.eat("TABLESPACE") {
		st.tablespace = p.name()
	}
	return st
}

// tableElements parses (columns and constraints) [INHERITS (tables)] into s.
func (p *parser) tableElements(s *CreateTableStmt) {
	p.optList(func() {
		switch {
		case p.eat("LIKE"):
			like := TableLike{Table: p.relation(), After: len(s.Columns)}
			for p.at("INCLUDING") || p.at("EXCLUDING") {
				word := p.eatAny("INCLUDING", "EXCLUDING")
				like.Options = append(like.Options, word+" "+p.wantAny("ALL", "COMMENTS", "COMPRESSION",
					"CONSTRAINTS", "DEFAULTS", "IDENTITY", "GENERATED", "INDEXES", "STATISTICS", "STORAGE"))
			}
			s.Likes = append(s.Likes, like)
		case p.atTableConstraint():
			s.Constraints = append(s.Constraints, p.tableConstraint())
		default:
			s.Columns = append(s.Columns, p.columnDef())
		}
	})
	if p.eat("INHERITS") {
		p.parens(func() { s.Inherits = append(s.Inherits, p.relation()) })
	}
}

// typedElements parses the optional list of a typed table or a partition. Its
// columns have no type.
func (p *parser) typedElements(s *CreateTableStmt) {
	if !p.atTok(TokenLParen) {
		return
	}
	p.parens(func() {
		if p.atTableConstraint() {
			s.Constraints = append(s.Constraints, p.tableConstraint())
			return
		}
		col := ColumnDef{Name: p.name()}
		p.eat("WITH OPTIONS")
		p.columnQualifiers(&col)
		s.Columns = append(s.Columns, col)
	})
}

// partitionBound parses the values of a partition.
func (p *parser) partitionBound() *PartitionBound {
	b := &PartitionBound{}
	switch p.wantAny("DEFAULT", "FOR VALUES IN", "FOR VALUES FROM", "FOR VALUES WITH") {
	case sqlDefault:
		b.Default = true
	case "FOR VALUES IN":
		b.In = p.parenValues()
	case "FOR VALUES FROM":
		b.From = p.parenValues()
		p.want("TO")
		b.To = p.parenValues()
	case "FOR VALUES WITH":
		p.parens(func() {
			if p.wantAny("MODULUS", "REMAINDER") == "MODULUS" {
				b.Modulus = p.number()
			} else {
				b.Remainder = p.number()
			}
		})
		if b.Modulus == "" || b.Remainder == "" {
			p.fail()
		}
	}
	return b
}

// columnDef parses name type with its qualifiers.
func (p *parser) columnDef() ColumnDef {
	col := ColumnDef{Name: p.name(), Type: p.typeName()}
	p.columnQualifiers(&col)
	return col
}

// columnQualifiers parses the options and the constraints after the type of a
// column into col.
func (p *parser) columnQualifiers(col *ColumnDef) {
	for {
		attribute := p.constraintAttribute()
		switch {
		case attribute != "":
			if len(col.Constraints) == 0 {
				p.fail()
				return
			}
			last := &col.Constraints[len(col.Constraints)-1]
			last.Attributes = append(last.Attributes, attribute)
		case p.eat("STORAGE"):
			col.Storage = p.nameOrDefault()
		case p.eat("COMPRESSION"):
			col.Compression = p.nameOrDefault()
		case p.at("OPTIONS") && p.peek().Type == TokenLParen:
			col.ForeignOptions = p.foreignOptions()
		case p.at("COLLATE"):
			col.Collation = p.optCollation()
		case p.atColumnConstraint():
			col.Constraints = append(col.Constraints, p.columnConstraint(col))
		default:
			return
		}
	}
}

// nameOrDefault parses a name, or the word DEFAULT.
func (p *parser) nameOrDefault() string {
	if p.eat("DEFAULT") {
		return sqlDefault
	}
	return p.name()
}

// optCollation parses COLLATE collation, or returns "".
func (p *parser) optCollation() string {
	if !p.eat("COLLATE") {
		return ""
	}
	name, err := p.parseCollationName()
	p.check(err)
	return name
}

func (p *parser) atColumnConstraint() bool {
	return slices.ContainsFunc([]string{
		sqlConstraint, sqlNotNull, sqlNull, sqlPrimaryKey, sqlUnique, sqlDefault, sqlCheck, "REFERENCES", "GENERATED",
	}, p.at)
}

// columnConstraint parses a constraint of the column col.
func (p *parser) columnConstraint(col *ColumnDef) ColumnConstraint {
	var c ColumnConstraint
	if p.eat("CONSTRAINT") {
		c.Name = p.name()
	}
	switch p.wantAny("NOT NULL", "NULL", "PRIMARY KEY", sqlUnique, "DEFAULT", "CHECK", "REFERENCES", "GENERATED") {
	case sqlNotNull:
		c.Kind = ColConstraintNotNull
	case sqlNull:
		c.Kind = ColConstraintNull
	case sqlPrimaryKey:
		c.Kind = ColConstraintPrimaryKey
		c.IndexOptions, c.IndexTablespace = p.keyIndex()
	case sqlUnique:
		c.Kind = ColConstraintUnique
		c.NullsNotDistinct = p.nullsNotDistinct()
		c.IndexOptions, c.IndexTablespace = p.keyIndex()
	case sqlDefault:
		c.Kind, c.Default = ColConstraintDefault, p.value()
		if x, ok := c.Default.(*CollateExpr); ok {
			// COLLATE after a default belongs to the column.
			c.Default, col.Collation = x.Expr, x.Collation
		}
	case sqlCheck:
		c.Kind, c.Check = ColConstraintCheck, p.parenValue()
	case "REFERENCES":
		c.Kind = ColConstraintReferences
		c.RefTable = p.relation()
		c.RefColumns = p.optParenNames()
		c.References = p.referenceRules()
	case "GENERATED":
		p.generated(&c)
	}
	return c
}

// generated parses the rest of a GENERATED constraint into c.
func (p *parser) generated(c *ColumnConstraint) {
	c.Generated = p.wantAny("ALWAYS", "BY DEFAULT")
	p.want("AS")
	if p.eat("IDENTITY") {
		c.Kind, c.Sequence = ColConstraintIdentity, p.parenSequenceOptions()
		return
	}
	c.Kind, c.Expression = ColConstraintGenerated, p.parenValue()
	c.Storage = p.eatAny("STORED", "VIRTUAL")
}

// parenSequenceOptions parses optional sequence options in parentheses.
func (p *parser) parenSequenceOptions() []SequenceOption {
	if !p.eatTok(TokenLParen) {
		return nil
	}
	list := p.sequenceOptions()
	if len(list) == 0 {
		p.fail()
	}
	p.wantTok(TokenRParen)
	return list
}

// nullsNotDistinct parses the optional NULLS [NOT] DISTINCT.
func (p *parser) nullsNotDistinct() bool {
	return p.eatAny("NULLS NOT DISTINCT", "NULLS DISTINCT") == "NULLS NOT DISTINCT"
}

// keyIndex parses the optional clauses for the index of a key.
func (p *parser) keyIndex() (options []Option, tablespace string) {
	options = p.withOptions()
	if p.eat("USING INDEX TABLESPACE") {
		tablespace = p.name()
	}
	return options, tablespace
}

// referenceRules parses the optional MATCH, ON DELETE and ON UPDATE clauses.
func (p *parser) referenceRules() ReferenceRules {
	var r ReferenceRules
	if p.eat("MATCH") {
		r.Match = p.wantAny("FULL", "PARTIAL", "SIMPLE")
	}
	for {
		switch p.eatAny("ON DELETE", "ON UPDATE") {
		case "ON DELETE":
			r.OnDelete = p.referenceAction()
			if r.OnDelete == "SET NULL" || r.OnDelete == sqlSetDefault {
				r.OnDeleteColumns = p.optParenNames()
			}
		case "ON UPDATE":
			r.OnUpdate = p.referenceAction()
		default:
			return r
		}
	}
}

func (p *parser) referenceAction() string {
	return p.wantAny("NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT")
}

// constraintAttribute parses one attribute of a constraint, or returns "".
func (p *parser) constraintAttribute() string {
	return p.eatAny("DEFERRABLE", "NOT DEFERRABLE", "INITIALLY DEFERRED", "INITIALLY IMMEDIATE",
		"NOT VALID", "NO INHERIT", "NOT ENFORCED", "ENFORCED")
}

func (p *parser) constraintAttributes() []string {
	var out []string
	for {
		a := p.constraintAttribute()
		if a == "" {
			return out
		}
		out = append(out, a)
	}
}

func (p *parser) atTableConstraint() bool {
	if p.at("EXCLUDE") {
		return p.peek().Type == TokenLParen || p.isWordAt(1, "using")
	}
	return slices.ContainsFunc(
		[]string{sqlConstraint, sqlPrimaryKey, sqlUnique, sqlCheck, "FOREIGN KEY", sqlNotNull}, p.at)
}

func (p *parser) tableConstraint() TableConstraint {
	var c TableConstraint
	if p.eat("CONSTRAINT") {
		c.Name = p.name()
	}
	switch kind := p.wantAny("PRIMARY KEY", sqlUnique, "CHECK", "FOREIGN KEY", "NOT NULL", "EXCLUDE"); kind {
	case sqlPrimaryKey, sqlUnique:
		c.Kind = TableConstraintPrimaryKey
		if kind == sqlUnique {
			c.Kind = TableConstraintUnique
			c.NullsNotDistinct = p.nullsNotDistinct()
		}
		p.keyColumns(&c)
	case sqlCheck:
		c.Kind, c.Check = TableConstraintCheck, p.parenValue()
	case "FOREIGN KEY":
		c.Kind = TableConstraintForeignKey
		c.Columns, c.Period = p.periodColumns()
		p.want("REFERENCES")
		c.RefTable = p.relation()
		if p.atTok(TokenLParen) {
			c.RefColumns, c.RefPeriod = p.periodColumns()
		}
		c.References = p.referenceRules()
	case sqlNotNull:
		c.Kind, c.Columns = TableConstraintNotNull, []string{p.name()}
	case "EXCLUDE":
		p.exclude(&c)
	}
	c.Attributes = p.constraintAttributes()
	return c
}

// keyColumns parses the columns of PRIMARY KEY or UNIQUE into c, or the index that
// the constraint uses.
func (p *parser) keyColumns(c *TableConstraint) {
	if p.eat("USING INDEX") {
		c.Index = p.name()
		return
	}
	p.wantTok(TokenLParen)
	c.Columns = p.names()
	c.WithoutOverlaps = p.eat("WITHOUT OVERLAPS")
	p.wantTok(TokenRParen)
	p.include(c)
}

// include parses the clauses for the index of a table constraint.
func (p *parser) include(c *TableConstraint) {
	if p.eat("INCLUDE") {
		c.Include = p.parenNames()
	}
	c.IndexOptions, c.IndexTablespace = p.keyIndex()
}

// periodColumns parses (column [, ...] [, PERIOD column]).
func (p *parser) periodColumns() (columns []string, period bool) {
	p.parens(func() {
		if period {
			p.fail() // PERIOD marks the last column.
		}
		if p.at("PERIOD") && isName(p.peek()) {
			p.advance()
			period = true
		}
		columns = append(columns, p.name())
	})
	return columns, period
}

func (p *parser) exclude(c *TableConstraint) {
	c.Kind = TableConstraintExclude
	if p.eat("USING") {
		c.Using = p.name()
	}
	p.parens(func() {
		x := Exclusion{Elem: p.indexElem()}
		p.want("WITH")
		if p.eat("OPERATOR") {
			p.wantTok(TokenLParen)
			x.Operator = p.operatorPath()
			p.wantTok(TokenRParen)
		} else {
			x.Operator = p.operatorPath()
		}
		c.Exclusions = append(c.Exclusions, x)
	})
	p.include(c)
	if p.eat("WHERE") {
		c.Where = p.parenValue()
	}
}

// createView parses the rest of CREATE VIEW into s.
func (p *parser) createView(s *CreateViewStmt) Stmt {
	s.Name = p.relation()
	s.Columns = p.optParenNames()
	s.Options = p.withOptions()
	p.want("AS")
	s.Select = p.query()
	switch p.eatAny("WITH CHECK OPTION", "WITH CASCADED CHECK OPTION", "WITH LOCAL CHECK OPTION") {
	case "":
	case "WITH LOCAL CHECK OPTION":
		s.CheckOption = "LOCAL"
	default:
		s.CheckOption = "CASCADED"
	}
	return s
}

// createIndex parses the rest of CREATE INDEX into s.
func (p *parser) createIndex(s *CreateIndexStmt) Stmt {
	s.Concurrently = p.eat("CONCURRENTLY")
	s.IfNotExists = p.eat("IF NOT EXISTS")
	if !p.at("ON") {
		s.Name = p.name()
	}
	p.want("ON")
	s.Table = p.inheritedRelation()
	if p.eat("USING") {
		s.Using = p.name()
	}
	s.Columns = p.indexElems()
	if p.eat("INCLUDE") {
		s.Include = p.indexElems()
	}
	s.NullsNotDistinct = p.nullsNotDistinct()
	s.Options = p.withOptions()
	if p.eat("TABLESPACE") {
		s.Tablespace = p.name()
	}
	if p.eat("WHERE") {
		s.Where = p.value()
	}
	return s
}

// indexElems parses (element [, element]*).
func (p *parser) indexElems() []IndexElem {
	var out []IndexElem
	p.parens(func() { out = append(out, p.indexElem()) })
	return out
}

// indexElem parses expression [class [(options)]] [ASC | DESC] [NULLS {FIRST | LAST}].
func (p *parser) indexElem() IndexElem {
	el := IndexElem{Expr: p.value()}
	if !p.failed && isName(&p.toks[p.pos]) && !p.at("NULLS") {
		el.Class = &IndexClass{Name: p.path()}
		if p.atTok(TokenLParen) {
			el.Class.Options = p.options()
		}
	}
	el.Desc = p.eatAny("ASC", "DESC") == "DESC"
	if w := p.eatAny("NULLS FIRST", "NULLS LAST"); w != "" {
		el.NullsSet, el.NullsFirst = true, w == "NULLS FIRST"
	}
	return el
}

// ---------------------------------------------------------------------------
// DROP
// ---------------------------------------------------------------------------

// drop parses DROP.
func (p *parser) drop() Stmt {
	p.want("DROP")
	if p.eat("OWNED BY") {
		return &DropOwnedStmt{Roles: p.roles(), Cascade: p.cascade()}
	}
	if kind := p.eatAny("TABLE", "VIEW", "INDEX", "SEQUENCE", "MATERIALIZED VIEW", "FOREIGN TABLE"); kind != "" {
		s := &DropStmt{Object: kind}
		s.Concurrently = kind == sqlIndex && p.eat("CONCURRENTLY")
		s.IfExists = p.eat("IF EXISTS")
		s.Names = p.relations()
		s.Cascade = p.cascade()
		return s
	}
	kind := p.eatAny("USER MAPPING", "USER", "GROUP")
	if kind == "" {
		kind = p.objectKind()
	}
	s := &DropStmt{Object: kind, IfExists: p.eat("IF EXISTS")}
	switch kind {
	case sqlColumn, sqlConstraint, sqlLargeObject:
		p.fail()
	case sqlUserMapping:
		s.Objects = []*ObjectRef{p.userMappingRef()}
	case sqlUser, sqlGroup:
		s.Object = sqlRole
		kind = sqlRole
		fallthrough
	default:
		p.commas(func() { s.Objects = append(s.Objects, p.objectOf(kind)) })
	}
	if kind == sqlDatabase {
		p.dropDatabaseOptions(s)
		return s
	}
	s.Cascade = p.cascade()
	return s
}

func (p *parser) userMappingRef() *ObjectRef {
	p.want("FOR")
	o := &ObjectRef{Kind: sqlUserMapping, Role: p.mappedRole()}
	p.want("SERVER")
	o.Server = p.name()
	return o
}

// dropDatabaseOptions parses the optional [WITH] (FORCE).
func (p *parser) dropDatabaseOptions(s *DropStmt) {
	p.eat("WITH")
	if p.atTok(TokenLParen) {
		p.parens(func() { p.want("FORCE") })
		s.Force = true
	}
}

// ---------------------------------------------------------------------------
// ALTER
// ---------------------------------------------------------------------------

// alter parses ALTER.
func (p *parser) alter() Stmt {
	p.want("ALTER")
	switch kind := p.eatAny("TABLE", "INDEX", "VIEW", "SEQUENCE", "MATERIALIZED VIEW", "FOREIGN TABLE",
		"TYPE", "DOMAIN", "FUNCTION", "PROCEDURE", "ROUTINE", "ROLE", "USER MAPPING", "USER", "GROUP",
		"DEFAULT PRIVILEGES", "OPERATOR", "EXTENSION", "PUBLICATION", "SUBSCRIPTION", "SERVER",
		"FOREIGN DATA WRAPPER", "DATABASE", "TABLESPACE", "SYSTEM", "POLICY", "STATISTICS",
		"EVENT TRIGGER", "TEXT SEARCH"); kind {
	case "":
		return p.alterObject(p.object())
	case sqlTable, sqlIndex, sqlView, sqlSequence, sqlMaterializedView, sqlForeignTable:
		return p.alterRelation(kind)
	case sqlType:
		return p.alterType()
	case sqlDomain:
		return p.alterDomain()
	case sqlFunction, sqlProcedure, sqlRoutine:
		return p.alterFunction(kind)
	case sqlRole, sqlUser, sqlGroup:
		return p.alterRole(kind)
	case sqlUserMapping:
		return p.userMapping(&UserMappingStmt{Alter: true})
	case "DEFAULT PRIVILEGES":
		return p.alterDefaultPrivileges()
	case sqlOperator:
		return p.alterOperator()
	case sqlExtension:
		return p.alterExtension()
	case sqlPublication:
		return p.alterPublication()
	case sqlSubscription:
		return p.alterSubscription()
	case sqlServer:
		return p.alterServer()
	case sqlForeignDataWrapper:
		return p.foreignDataWrapper(&ForeignDataWrapperStmt{Alter: true})
	case sqlDatabase:
		return p.alterDatabase()
	case sqlTablespace:
		return p.alterTablespace()
	case "SYSTEM":
		return &AlterSystemStmt{Set: p.setOrReset()}
	case sqlPolicy:
		return p.alterPolicy()
	case sqlStatistics:
		return p.alterStatistics()
	case sqlEventTrigger:
		return p.alterEventTrigger()
	default: // TEXT SEARCH
		return p.alterTextSearch()
	}
}

// alterRelation parses the rest of ALTER for a relation.
func (p *parser) alterRelation(kind string) Stmt {
	if p.eat("ALL IN TABLESPACE") {
		return p.moveTablespace(kind)
	}
	s := &AlterTableStmt{IfExists: p.eat("IF EXISTS")}
	if kind != sqlTable {
		s.Object = kind
	}
	s.Table = p.inheritedRelation()
	if kind == sqlSequence {
		if options := p.sequenceOptions(); len(options) > 0 {
			return &AlterSequenceStmt{Sequence: s.Table, IfExists: s.IfExists, Options: options}
		}
	}
	p.commas(func() { s.Actions = append(s.Actions, p.alterAction()) })
	return s
}

func (p *parser) moveTablespace(kind string) Stmt {
	s := &AlterTablespaceMoveStmt{Object: kind, From: p.name()}
	if p.eat("OWNED BY") {
		s.Owners = p.roles()
	}
	p.want("SET TABLESPACE")
	s.To = p.name()
	s.NoWait = p.eat("NOWAIT")
	return s
}

// alterAction parses one action of ALTER TABLE.
func (p *parser) alterAction() AlterAction {
	switch p.eatAny("ADD", "DROP", "ALTER", "RENAME") {
	case sqlAdd:
		return p.alterAdd()
	case sqlDrop:
		return p.alterDrop()
	case sqlAlter:
		if p.eat("CONSTRAINT") {
			return p.alterConstraint()
		}
		return p.alterColumn()
	case sqlRename:
		return p.alterRename()
	}
	switch w := p.eatAny("OWNER TO", "INHERIT", "NO INHERIT", "OF", "ATTACH PARTITION", "DETACH PARTITION"); w {
	case "OWNER TO":
		r := p.role()
		return AlterAction{Kind: AlterOwner, Owner: &r}
	case "INHERIT", "NO INHERIT":
		return AlterAction{Kind: AlterInherit, Mode: w, Table: p.relation()}
	case "OF":
		return AlterAction{Kind: AlterOfType, Type: p.typeName()}
	case "ATTACH PARTITION":
		a := AlterAction{Kind: AlterAttachPartition, Table: p.relation()}
		if !p.atStmtEnd() { // An index partition has no values.
			a.Bound = p.partitionBound()
		}
		return a
	case "DETACH PARTITION":
		return AlterAction{
			Kind: AlterDetachPartition, Table: p.relation(), Mode: p.eatAny("CONCURRENTLY", "FINALIZE"),
		}
	}
	if p.at("OPTIONS") {
		return AlterAction{Kind: AlterForeignOptions, ForeignOptions: p.foreignOptions()}
	}
	if p.peek().Type == TokenLParen {
		return AlterAction{Kind: AlterOptions, Mode: p.wantAny("SET", "RESET"), Options: p.options()}
	}
	return p.alterSetting()
}

// alterSetting parses the actions of ALTER TABLE that are words with an optional
// name.
func (p *parser) alterSetting() AlterAction {
	a := AlterAction{Kind: AlterSetting}
	a.Mode = p.eatAny("SET LOGGED", "SET UNLOGGED", "SET WITHOUT CLUSTER", "SET WITHOUT OIDS", "NOT OF",
		"ENABLE ROW LEVEL SECURITY", "DISABLE ROW LEVEL SECURITY", "FORCE ROW LEVEL SECURITY",
		"NO FORCE ROW LEVEL SECURITY", "ENABLE TRIGGER ALL", "ENABLE TRIGGER USER",
		"DISABLE TRIGGER ALL", "DISABLE TRIGGER USER", "REPLICA IDENTITY NOTHING",
		"REPLICA IDENTITY FULL", "REPLICA IDENTITY DEFAULT", "SET ACCESS METHOD DEFAULT")
	if a.Mode != "" {
		return a
	}
	a.Mode = p.wantAny("VALIDATE CONSTRAINT", "SET SCHEMA", "SET TABLESPACE", "SET ACCESS METHOD",
		"CLUSTER ON", "ENABLE TRIGGER", "ENABLE ALWAYS TRIGGER", "ENABLE REPLICA TRIGGER",
		"DISABLE TRIGGER", "ENABLE RULE", "ENABLE ALWAYS RULE", "ENABLE REPLICA RULE", "DISABLE RULE",
		"REPLICA IDENTITY USING INDEX", "DEPENDS ON EXTENSION", "NO DEPENDS ON EXTENSION")
	a.Name = p.name()
	return a
}

func (p *parser) alterAdd() AlterAction {
	if p.atTableConstraint() {
		c := p.tableConstraint()
		return AlterAction{Kind: AlterAddConstraint, Constraint: &c}
	}
	p.eatColumn()
	return AlterAction{Kind: AlterAddColumn, IfNotExists: p.eat("IF NOT EXISTS"), Column: p.columnDef()}
}

// eatColumn consumes the optional word COLUMN.
func (p *parser) eatColumn() { p.eat("COLUMN") }

func (p *parser) alterDrop() AlterAction {
	a := AlterAction{Kind: AlterDropColumn}
	if p.eat("CONSTRAINT") {
		a.Kind = AlterDropConstraint
	} else {
		p.eatColumn()
	}
	a.IfExists = p.eat("IF EXISTS")
	a.Name = p.name()
	a.Cascade = p.cascade()
	return a
}

func (p *parser) alterConstraint() AlterAction {
	a := AlterAction{Kind: AlterConstraintAttributes, Name: p.name()}
	if p.eat("INHERIT") {
		a.Attributes = []string{"INHERIT"}
		return a
	}
	a.Attributes = p.constraintAttributes()
	return a
}

func (p *parser) alterRename() AlterAction {
	a := AlterAction{Kind: AlterRenameTable}
	if !p.eat("TO") {
		a.Kind = AlterRenameColumn
		if p.eat("CONSTRAINT") {
			a.Kind = AlterRenameConstraint
		} else {
			p.eatColumn()
		}
		a.Name = p.name()
		p.want("TO")
	}
	a.NewName = p.name()
	return a
}

// alterColumn parses the rest of ALTER [COLUMN].
func (p *parser) alterColumn() AlterAction {
	p.eatColumn()
	var a AlterAction
	if p.atTok(TokenNumber) {
		a.ColumnNumber = p.number()
	} else {
		a.Name = p.name()
	}
	switch p.eatAny("SET DEFAULT", "DROP DEFAULT", "SET NOT NULL", "DROP NOT NULL", "SET DATA TYPE", "TYPE",
		"SET EXPRESSION AS", "DROP EXPRESSION", "ADD GENERATED", "DROP IDENTITY") {
	case sqlSetDefault:
		a.Kind, a.Default = AlterColumnSetDefault, p.value()
	case "DROP DEFAULT":
		a.Kind = AlterColumnDropDefault
	case "SET NOT NULL":
		a.Kind = AlterColumnSetNotNull
	case "DROP NOT NULL":
		a.Kind = AlterColumnDropNotNull
	case "SET DATA TYPE", sqlType:
		a.Kind, a.Type, a.Collation = AlterColumnType, p.typeName(), p.optCollation()
		if p.eat("USING") {
			a.Expression = p.value()
		}
	case "SET EXPRESSION AS":
		a.Kind, a.Expression = AlterColumnSetExpression, p.parenValue()
	case "DROP EXPRESSION":
		a.Kind, a.IfExists = AlterColumnDropExpression, p.eat("IF EXISTS")
	case "DROP IDENTITY":
		a.Kind, a.IfExists = AlterColumnDropIdentity, p.eat("IF EXISTS")
	case "ADD GENERATED":
		a.Kind, a.Mode = AlterColumnAddIdentity, p.wantAny("ALWAYS", "BY DEFAULT")
		p.want("AS IDENTITY")
		a.Sequence = p.parenSequenceOptions()
	default:
		p.alterColumnStorage(&a)
	}
	return a
}

// alterColumnStorage parses the other actions of ALTER COLUMN into a.
func (p *parser) alterColumnStorage(a *AlterAction) {
	switch {
	case p.eat("SET STATISTICS"):
		a.Kind, a.Value = AlterColumnSetStatistics, p.numberOrDefault()
	case p.eat("SET STORAGE"):
		a.Kind, a.Value = AlterColumnSetStorage, p.nameOrDefault()
	case p.eat("SET COMPRESSION"):
		a.Kind, a.Value = AlterColumnSetCompression, p.nameOrDefault()
	case p.at("OPTIONS"):
		a.Kind, a.ForeignOptions = AlterColumnForeignOptions, p.foreignOptions()
	case p.peek().Type == TokenLParen:
		a.Kind, a.Mode = AlterColumnOptions, p.wantAny("SET", "RESET")
		a.Options = p.options()
	default:
		a.Kind, a.Sequence = AlterColumnSetIdentity, p.identityOptions()
	}
}

// identityOptions parses the changes to an identity column: RESTART, SET GENERATED,
// and SET with a sequence option.
func (p *parser) identityOptions() []SequenceOption {
	var out []SequenceOption
	for {
		switch {
		case p.at("RESTART"):
		case p.eat("SET"):
			if mode := p.eatAny("GENERATED ALWAYS", "GENERATED BY DEFAULT"); mode != "" {
				out = append(out, SequenceOption{Kind: mode})
				continue
			}
		default:
			if len(out) == 0 {
				p.fail()
			}
			return out
		}
		options := p.sequenceOptions()
		if len(options) == 0 {
			p.fail()
			return out
		}
		out = append(out, options...)
	}
}

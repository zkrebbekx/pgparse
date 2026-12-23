package pgparse

import (
	"strconv"
	"strings"
)

// This file has the statements for types, domains, operators, collations, text
// search objects, statistics, sequences and schemas, and the ALTER forms that all
// objects share.

// AlterObjectStmt is one of the ALTER actions that many object types share. For a
// table, a view, an index or a sequence, see AlterTableStmt.
type AlterObjectStmt struct {
	Object   *ObjectRef
	IfExists bool

	// Action is "RENAME TO", "OWNER TO", "SET SCHEMA", "DEPENDS ON EXTENSION", "NO
	// DEPENDS ON EXTENSION" or "REFRESH VERSION".
	Action string
	Name   string // the new name, the schema or the extension
	Owner  *Role  // OWNER TO
}

// DefineStmt creates an object from a list of parameters: an AGGREGATE, an
// OPERATOR, a base TYPE, a COLLATION, or a TEXT SEARCH PARSER, DICTIONARY, TEMPLATE
// or CONFIGURATION.
type DefineStmt struct {
	Kind        string
	OrReplace   bool
	IfNotExists bool
	Name        []string
	Signature   *Signature // the arguments of an aggregate, nil in the old form
	Options     []Option   // empty for a shell type
	From        []string   // CREATE COLLATION name FROM other
}

// CreateTypeStmt is CREATE TYPE name AS a composite, an enum or a range type. A
// base type is a DefineStmt.
type CreateTypeStmt struct {
	Name       []string
	Kind       string      // "COMPOSITE", "ENUM" or "RANGE"
	Attributes []ColumnDef // of a composite type
	Values     []string    // of an enum
	Options    []Option    // of a range type
}

// AlterTypeStmt changes the attributes of a composite type, or the parameters of a
// base type.
type AlterTypeStmt struct {
	Type    string
	Actions []AlterTypeAction
	Options []Option // SET (...)
}

// AlterTypeAction is one action of ALTER TYPE on an attribute.
type AlterTypeAction struct {
	Kind      string // "ADD", "DROP", "ALTER" or "RENAME"
	IfExists  bool   // DROP ATTRIBUTE IF EXISTS
	Attribute ColumnDef
	NewName   string // RENAME ATTRIBUTE ... TO
	Cascade   bool
}

// AlterEnumStmt is ALTER TYPE name {ADD | RENAME | DROP} VALUE.
type AlterEnumStmt struct {
	Type        string
	Action      string // "ADD", "RENAME" or "DROP"
	IfNotExists bool
	Value       string
	NewValue    string // RENAME VALUE ... TO
	Position    string // "BEFORE" or "AFTER" the value Neighbor, or ""
	Neighbor    string
}

// CreateDomainStmt is CREATE DOMAIN name AS type.
type CreateDomainStmt struct {
	Name        []string
	Type        string
	Collation   string // the collation as written, or ""
	Constraints []ColumnConstraint
}

// AlterDomainStmt is ALTER DOMAIN with one of its own actions.
type AlterDomainStmt struct {
	Domain string

	// Action is "SET DEFAULT", "DROP DEFAULT", "SET NOT NULL", "DROP NOT NULL", "ADD",
	// "DROP CONSTRAINT", "VALIDATE CONSTRAINT" or "RENAME CONSTRAINT".
	Action     string
	Default    Expr             // SET DEFAULT
	Constraint *TableConstraint // ADD
	Name       string           // the constraint
	NewName    string           // RENAME CONSTRAINT ... TO
	IfExists   bool             // DROP CONSTRAINT IF EXISTS
	Cascade    bool
}

// AlterOperatorStmt is ALTER OPERATOR operator SET (options).
type AlterOperatorStmt struct {
	Operator *ObjectRef
	Options  []Option
}

// CreateOperatorClassStmt is CREATE OPERATOR CLASS.
type CreateOperatorClassStmt struct {
	Name    []string
	Default bool
	Type    string
	Using   string // the index method
	Family  []string
	Items   []OperatorClassItem
}

// OperatorClassItem is one element of an operator class or an operator family.
type OperatorClassItem struct {
	Kind   string     // "OPERATOR", "FUNCTION" or "STORAGE"
	Number string     // the strategy or the support number
	Object *ObjectRef // the operator or the function

	// Types holds the operand types in parentheses: FUNCTION 1 (int4, int4) f(...),
	// and each item of ALTER OPERATOR FAMILY ... DROP.
	Types     []string
	ForSearch bool
	OrderBy   []string // the sort family of FOR ORDER BY
	Storage   string   // the type of STORAGE
}

// CreateOperatorFamilyStmt is CREATE OPERATOR FAMILY name USING method.
type CreateOperatorFamilyStmt struct {
	Name  []string
	Using string
}

// AlterOperatorFamilyStmt is ALTER OPERATOR FAMILY name USING method {ADD | DROP}.
type AlterOperatorFamilyStmt struct {
	Name  []string
	Using string
	Drop  bool
	Items []OperatorClassItem
}

// CreateConversionStmt is CREATE [DEFAULT] CONVERSION.
type CreateConversionStmt struct {
	Default  bool
	Name     []string
	From     string // the source encoding
	To       string // the target encoding
	Function []string
}

// AlterTextSearchDictionaryStmt is ALTER TEXT SEARCH DICTIONARY name (options).
type AlterTextSearchDictionaryStmt struct {
	Name    []string
	Options []Option
}

// AlterTextSearchConfigurationStmt is ALTER TEXT SEARCH CONFIGURATION name with a
// MAPPING action.
type AlterTextSearchConfigurationStmt struct {
	Name         []string
	Action       string // "ADD", "ALTER" or "DROP"
	IfExists     bool
	Tokens       []string
	Replace      []string   // ALTER MAPPING ... REPLACE old
	Dictionaries [][]string // the dictionaries after WITH
}

// CreateStatisticsStmt is CREATE STATISTICS name [(kinds)] ON expressions FROM table.
type CreateStatisticsStmt struct {
	Name        []string
	IfNotExists bool
	Kinds       []string
	Exprs       []Expr
	From        []TableExpr
}

// AlterStatisticsStmt is ALTER STATISTICS name SET STATISTICS target.
type AlterStatisticsStmt struct {
	Name     []string
	IfExists bool
	Target   string // a number or "DEFAULT"
}

// CreateAccessMethodStmt is CREATE ACCESS METHOD name TYPE type HANDLER function.
type CreateAccessMethodStmt struct {
	Name    string
	Type    string // "INDEX" or "TABLE"
	Handler []string
}

// CreateSequenceStmt is CREATE SEQUENCE.
type CreateSequenceStmt struct {
	Sequence    *TableName
	Temporary   bool
	Unlogged    bool
	IfNotExists bool
	Options     []SequenceOption
}

// AlterSequenceStmt is ALTER SEQUENCE name options. The other forms are an
// AlterTableStmt.
type AlterSequenceStmt struct {
	Sequence *TableName
	IfExists bool
	Options  []SequenceOption
}

// SequenceOption is an option of a sequence or an identity column.
type SequenceOption struct {
	// Kind is "AS", "INCREMENT", "MINVALUE", "NO MINVALUE", "MAXVALUE", "NO MAXVALUE",
	// "START", "RESTART", "CACHE", "CYCLE", "NO CYCLE", "OWNED BY", "SEQUENCE NAME",
	// "LOGGED" or "UNLOGGED".
	Kind  string
	Value string   // the number, or the type of AS
	Name  []string // OWNED BY and SEQUENCE NAME
}

// CreateSchemaStmt is CREATE SCHEMA, with the objects to create in it.
type CreateSchemaStmt struct {
	Name        string // "" with an owner only
	IfNotExists bool
	Owner       *Role
	Elements    []Stmt
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

// atObjectAction reports whether an action of AlterObjectStmt is next.
func (p *parser) atObjectAction() bool {
	return p.at("RENAME TO") || p.at("OWNER TO") || p.at("SET SCHEMA") ||
		p.at("DEPENDS ON EXTENSION") || p.at("NO DEPENDS ON EXTENSION") || p.at("REFRESH VERSION")
}

// alterObject parses an action that many object types share.
func (p *parser) alterObject(o *ObjectRef) *AlterObjectStmt {
	s := &AlterObjectStmt{Object: o}
	s.Action = p.wantAny("RENAME TO", "OWNER TO", "SET SCHEMA", "DEPENDS ON EXTENSION",
		"NO DEPENDS ON EXTENSION", "REFRESH VERSION")
	switch s.Action {
	case "OWNER TO":
		r := p.role()
		s.Owner = &r
	case "REFRESH VERSION":
	default:
		s.Name = p.name()
	}
	return s
}

// define parses the rest of CREATE for an object with a parameter list into s.
func (p *parser) define(s *DefineStmt) Stmt {
	s.IfNotExists = p.eat("IF NOT EXISTS")
	switch s.Kind {
	case sqlOperator:
		s.Name = p.operatorPath()
	case sqlAggregate:
		s.Name = p.funcPath()
		if !p.atOldAggregate() {
			s.Signature = p.signature()
		}
	default:
		s.Name = p.path()
	}
	if s.Kind == "COLLATION" && p.eat("FROM") {
		s.From = p.path()
		return s
	}
	s.Options = p.options()
	return s
}

// atOldAggregate reports whether the old form of CREATE AGGREGATE is next, which
// has parameters but no argument list: (BASETYPE = ...).
func (p *parser) atOldAggregate() bool {
	i := p.pos + 2
	return i < len(p.toks) && p.atTok(TokenLParen) && p.toks[i].Type == TokenEq
}

func (p *parser) createType() Stmt {
	name := p.path()
	if p.atStmtEnd() {
		return &DefineStmt{Kind: sqlType, Name: name}
	}
	if !p.eat("AS") {
		return &DefineStmt{Kind: sqlType, Name: name, Options: p.options()}
	}
	s := &CreateTypeStmt{Name: name, Kind: "COMPOSITE"}
	switch {
	case p.eat("ENUM"):
		s.Kind = "ENUM"
		p.optList(func() { s.Values = append(s.Values, p.str()) })
	case p.eat("RANGE"):
		s.Kind = sqlRange
		s.Options = p.options()
	default:
		p.optList(func() { s.Attributes = append(s.Attributes, p.attribute()) })
	}
	return s
}

// optList parses a list in parentheses that can be empty.
func (p *parser) optList(item func()) {
	p.wantTok(TokenLParen)
	if !p.atTok(TokenRParen) {
		p.commas(item)
	}
	p.wantTok(TokenRParen)
}

// attribute parses name type [COLLATE collation].
func (p *parser) attribute() ColumnDef {
	return ColumnDef{Name: p.name(), Type: p.typeName(), Collation: p.optCollation()}
}

// optPath parses keyword and a qualified name, or returns nil when keyword is not
// next.
func (p *parser) optPath(keyword string) []string {
	if !p.eat(keyword) {
		return nil
	}
	return p.path()
}

func (p *parser) alterType() Stmt {
	typ := p.typeName()
	switch {
	case p.atObjectAction():
		return p.alterObject(&ObjectRef{Kind: sqlType, Type: typ})
	case p.at("ADD VALUE"), p.at("RENAME VALUE"), p.at("DROP VALUE"):
		return p.alterEnum(&AlterEnumStmt{Type: typ})
	case p.eat("SET"):
		return &AlterTypeStmt{Type: typ, Options: p.options()}
	}
	s := &AlterTypeStmt{Type: typ}
	p.commas(func() { s.Actions = append(s.Actions, p.alterAttribute()) })
	return s
}

func (p *parser) alterEnum(s *AlterEnumStmt) Stmt {
	s.Action = p.wantAny("ADD", "RENAME", "DROP")
	p.want("VALUE")
	s.IfNotExists = p.eat("IF NOT EXISTS")
	s.Value = p.str()
	switch s.Action {
	case sqlRename:
		p.want("TO")
		s.NewValue = p.str()
	case sqlAdd:
		s.Position = p.eatAny("BEFORE", "AFTER")
		if s.Position != "" {
			s.Neighbor = p.str()
		}
	}
	return s
}

func (p *parser) alterAttribute() AlterTypeAction {
	a := AlterTypeAction{Kind: p.wantAny("ADD", "DROP", "ALTER", "RENAME")}
	p.want("ATTRIBUTE")
	switch a.Kind {
	case sqlAdd:
		a.Attribute = p.attribute()
	case sqlDrop:
		a.IfExists = p.eat("IF EXISTS")
		a.Attribute.Name = p.name()
	case sqlAlter:
		a.Attribute.Name = p.name()
		p.eat("SET DATA")
		p.want("TYPE")
		a.Attribute.Type = p.typeName()
		a.Attribute.Collation = p.optCollation()
	default:
		a.Attribute.Name = p.name()
		p.want("TO")
		a.NewName = p.name()
	}
	a.Cascade = p.cascade()
	return a
}

func (p *parser) createDomain() Stmt {
	s := &CreateDomainStmt{Name: p.path()}
	p.eat("AS")
	col := ColumnDef{Type: p.typeName()}
	p.columnQualifiers(&col)
	s.Type, s.Collation, s.Constraints = col.Type, col.Collation, col.Constraints
	return s
}

func (p *parser) alterDomain() Stmt {
	s := &AlterDomainStmt{Domain: p.typeName()}
	if p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlDomain, Type: s.Domain})
	}
	s.Action = p.wantAny("SET DEFAULT", "DROP DEFAULT", "SET NOT NULL", "DROP NOT NULL", "ADD",
		"DROP CONSTRAINT", "VALIDATE CONSTRAINT", "RENAME CONSTRAINT")
	switch s.Action {
	case sqlSetDefault:
		s.Default = p.value()
	case sqlAdd:
		c := p.domainConstraint()
		s.Constraint = &c
	case "DROP CONSTRAINT":
		s.IfExists = p.eat("IF EXISTS")
		s.Name = p.name()
		s.Cascade = p.cascade()
	case "VALIDATE CONSTRAINT":
		s.Name = p.name()
	case "RENAME CONSTRAINT":
		s.Name = p.name()
		p.want("TO")
		s.NewName = p.name()
	}
	return s
}

// domainConstraint parses [CONSTRAINT name] {CHECK (expression) | NOT NULL}.
func (p *parser) domainConstraint() TableConstraint {
	var c TableConstraint
	if p.eat("CONSTRAINT") {
		c.Name = p.name()
	}
	if p.eat("NOT NULL") {
		c.Kind = TableConstraintNotNull
	} else {
		p.want("CHECK")
		c.Kind, c.Check = TableConstraintCheck, p.parenValue()
	}
	c.Attributes = p.constraintAttributes()
	return c
}

func (p *parser) alterOperator() Stmt {
	kind := sqlOperator
	if w := p.eatAny("CLASS", "FAMILY"); w != "" {
		kind += " " + w
	}
	o := p.objectOf(kind)
	switch {
	case p.atObjectAction():
		return p.alterObject(o)
	case kind == sqlOperatorFamily:
		s := &AlterOperatorFamilyStmt{Name: o.Name, Using: o.Using}
		s.Drop = p.wantAny("ADD", "DROP") == sqlDrop
		s.Items = p.classItems()
		return s
	case kind == sqlOperator:
		p.want("SET")
		return &AlterOperatorStmt{Operator: o, Options: p.options()}
	}
	p.fail()
	return nil
}

func (p *parser) createOperatorClass() Stmt {
	s := &CreateOperatorClassStmt{Name: p.path(), Default: p.eat("DEFAULT")}
	p.want("FOR TYPE")
	s.Type = p.typeName()
	p.want("USING")
	s.Using = p.name()
	s.Family = p.optPath("FAMILY")
	p.want("AS")
	s.Items = p.classItems()
	return s
}

func (p *parser) classItems() []OperatorClassItem {
	var out []OperatorClassItem
	p.commas(func() { out = append(out, p.classItem()) })
	return out
}

func (p *parser) classItem() OperatorClassItem {
	it := OperatorClassItem{Kind: p.wantAny("OPERATOR", "FUNCTION", "STORAGE")}
	if it.Kind == "STORAGE" {
		it.Storage = p.typeName()
		return it
	}
	it.Number = p.number()
	if p.atTok(TokenLParen) {
		it.Types = p.typeNames()
	}
	switch {
	case it.Kind == sqlFunction && !p.atStmtEnd() && !p.atTok(TokenComma):
		it.Object = p.function("FUNCTION")
	case it.Kind == sqlOperator && it.Types == nil:
		it.Object = &ObjectRef{Kind: sqlOperator, Name: p.operatorPath()}
		if p.atTok(TokenLParen) {
			it.Object.Signature = p.operatorSignature()
		}
		it.ForSearch = p.eat("FOR SEARCH")
		it.OrderBy = p.optPath("FOR ORDER BY")
	}
	return it
}

// createConversion parses the rest of CREATE CONVERSION into s.
func (p *parser) createConversion(s *CreateConversionStmt) Stmt {
	s.Name = p.path()
	p.want("FOR")
	s.From = p.str()
	p.want("TO")
	s.To = p.str()
	p.want("FROM")
	s.Function = p.path()
	return s
}

// alterTextSearch parses the rest of ALTER TEXT SEARCH.
func (p *parser) alterTextSearch() Stmt {
	o := &ObjectRef{Kind: "TEXT SEARCH " + p.wantAny("PARSER", "DICTIONARY", "TEMPLATE", "CONFIGURATION")}
	o.Name = p.path()
	switch {
	case p.atObjectAction():
		return p.alterObject(o)
	case p.atTok(TokenLParen):
		if o.Kind != "TEXT SEARCH DICTIONARY" {
			p.fail()
		}
		return &AlterTextSearchDictionaryStmt{Name: o.Name, Options: p.options()}
	}
	s := &AlterTextSearchConfigurationStmt{Name: o.Name, Action: p.wantAny("ADD", "ALTER", "DROP")}
	p.want("MAPPING")
	s.IfExists = p.eat("IF EXISTS")
	if p.eat("FOR") {
		s.Tokens = p.names()
	}
	if s.Action == sqlDrop {
		return s
	}
	s.Replace = p.optPath("REPLACE")
	p.want("WITH")
	s.Dictionaries = p.paths()
	return s
}

func (p *parser) createStatistics() Stmt {
	s := &CreateStatisticsStmt{IfNotExists: p.eat("IF NOT EXISTS")}
	if !p.at("ON") && !p.atTok(TokenLParen) {
		s.Name = p.path()
	}
	s.Kinds = p.optParenNames()
	p.want("ON")
	p.commas(func() { s.Exprs = append(s.Exprs, p.value()) })
	p.want("FROM")
	if p.failed {
		return s
	}
	from, err := p.parseFromList()
	p.check(err)
	s.From = from
	return s
}

func (p *parser) alterStatistics() Stmt {
	s := &AlterStatisticsStmt{IfExists: p.eat("IF EXISTS"), Name: p.path()}
	if !s.IfExists && p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlStatistics, Name: s.Name})
	}
	p.want("SET STATISTICS")
	s.Target = p.numberOrDefault()
	return s
}

func (p *parser) numberOrDefault() string {
	if p.eat("DEFAULT") {
		return sqlDefault
	}
	return p.number()
}

func (p *parser) createAccessMethod() Stmt {
	s := &CreateAccessMethodStmt{Name: p.name()}
	p.want("TYPE")
	s.Type = p.wantAny("INDEX", "TABLE")
	p.want("HANDLER")
	s.Handler = p.path()
	return s
}

// createSequence parses the rest of CREATE SEQUENCE into s.
func (p *parser) createSequence(s *CreateSequenceStmt) Stmt {
	s.IfNotExists = p.eat("IF NOT EXISTS")
	s.Sequence = p.relation()
	s.Options = p.sequenceOptions()
	return s
}

// sequenceOptions parses the sequence options that are next.
func (p *parser) sequenceOptions() []SequenceOption {
	var out []SequenceOption
	for {
		o := SequenceOption{Kind: p.eatAny("AS", "INCREMENT", "MINVALUE", "NO MINVALUE", "MAXVALUE",
			"NO MAXVALUE", "START", "RESTART", "CACHE", "CYCLE", "NO CYCLE", "OWNED BY", "SEQUENCE NAME",
			"LOGGED", "UNLOGGED")}
		switch o.Kind {
		case "":
			return out
		case "AS":
			o.Value = p.typeName()
		case "INCREMENT":
			p.eat("BY")
			o.Value = p.number()
		case "START":
			p.eat("WITH")
			o.Value = p.number()
		case "RESTART":
			if p.eat("WITH") || p.atNumber() {
				o.Value = p.number()
			}
		case "MINVALUE", "MAXVALUE", "CACHE":
			o.Value = p.number()
		case "OWNED BY", "SEQUENCE NAME":
			o.Name = p.path()
		}
		out = append(out, o)
	}
}

func (p *parser) createSchema() Stmt {
	s := &CreateSchemaStmt{IfNotExists: p.eat("IF NOT EXISTS")}
	if !p.at("AUTHORIZATION") {
		s.Name = p.name()
	}
	s.Owner = p.optRole("AUTHORIZATION")
	for !p.failed && !p.atStmtEnd() {
		s.Elements = append(s.Elements, p.schemaElement())
	}
	return s
}

// schemaElement parses one object of CREATE SCHEMA. No semicolon separates them,
// so a RawStmt cannot stand for one.
func (p *parser) schemaElement() Stmt {
	if p.eat("GRANT") {
		return p.grantStmt()
	}
	p.check(p.enter()) // A schema element can start with CREATE SCHEMA, which fails below.
	if p.failed {
		return nil
	}
	s := p.create()
	p.leave()
	if !isStmt[*CreateTableStmt](s) && !isStmt[*CreateIndexStmt](s) && !isStmt[*CreateSequenceStmt](s) &&
		!isStmt[*CreateTriggerStmt](s) && !isStmt[*CreateViewStmt](s) {
		p.fail()
	}
	return s
}

// decimal returns the decimal form of the integer literal text, or text when it
// does not fit in 32 bits.
func decimal(text string) string {
	digits := strings.ReplaceAll(text, "_", "")
	if len(digits) > 1 && digits[0] == '0' && isDigit(digits[1]) {
		digits = strings.TrimLeft(digits[:len(digits)-1], "0") + digits[len(digits)-1:]
	}
	v, err := strconv.ParseInt(digits, 0, 32)
	if err != nil {
		return text
	}
	return strconv.FormatInt(v, 10)
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (s *AlterObjectStmt) deparse(d *deparser) {
	d.ws("ALTER ")
	if s.IfExists {
		d.ws(s.Object.Kind + " IF EXISTS ")
		d.objectName(s.Object)
	} else {
		d.object(s.Object)
	}
	d.ws(" " + s.Action)
	d.optRole(" ", s.Owner)
	d.optIdent(" ", s.Name)
}

func (s *DefineStmt) deparse(d *deparser) {
	d.create(s.OrReplace)
	d.ws(s.Kind + " ")
	d.ifNotExists(s.IfNotExists)
	switch s.Kind {
	case sqlOperator:
		d.operatorPath(s.Name)
	case sqlAggregate:
		d.funcPath(s.Name)
	default:
		d.path(s.Name)
	}
	if s.Signature != nil {
		d.char(' ')
		d.signature(s.Signature)
	}
	d.optPath(sqlFromClause, s.From)
	d.options(" ", s.Options)
}

func (s *CreateTypeStmt) deparse(d *deparser) {
	d.ws("CREATE TYPE ")
	d.path(s.Name)
	d.ws(" AS ")
	switch s.Kind {
	case sqlRange:
		d.options("RANGE ", s.Options)
	case "ENUM":
		d.ws("ENUM (")
		d.list(len(s.Values), func(i int) { d.str(s.Values[i]) })
		d.char(')')
	default:
		d.char('(')
		d.list(len(s.Attributes), func(i int) { d.columnDef(&s.Attributes[i]) })
		d.char(')')
	}
}

func (s *AlterTypeStmt) deparse(d *deparser) {
	d.ws("ALTER TYPE " + s.Type + " ")
	d.options("SET ", s.Options)
	d.list(len(s.Actions), func(i int) {
		a := &s.Actions[i]
		d.ws(a.Kind + " ATTRIBUTE ")
		d.ifExists(a.IfExists)
		d.ws(quoteIdent(a.Attribute.Name))
		d.flags(flag{a.Kind == sqlAlter, " TYPE"})
		if a.Attribute.Type != "" {
			d.ws(" " + a.Attribute.Type)
		}
		d.collation(a.Attribute.Collation)
		d.optIdent(sqlToClause, a.NewName)
		d.cascade(a.Cascade)
	})
}

func (s *AlterEnumStmt) deparse(d *deparser) {
	d.ws("ALTER TYPE " + s.Type + " " + s.Action + " VALUE ")
	d.ifNotExists(s.IfNotExists)
	d.str(s.Value)
	if s.Action == sqlRename {
		d.ws(sqlToClause)
		d.str(s.NewValue)
	}
	if s.Position != "" {
		d.ws(" " + s.Position + " ")
		d.str(s.Neighbor)
	}
}

func (s *CreateDomainStmt) deparse(d *deparser) {
	d.ws("CREATE DOMAIN ")
	d.path(s.Name)
	d.ws(" AS " + s.Type)
	d.collation(s.Collation)
	d.columnConstraints(s.Constraints)
}

func (s *AlterDomainStmt) deparse(d *deparser) {
	d.ws("ALTER DOMAIN " + s.Domain + " " + s.Action)
	d.optIfExists(s.IfExists)
	d.clause(" ", s.Default)
	if s.Constraint != nil {
		d.char(' ')
		d.tableConstraint(s.Constraint)
	}
	d.optIdent(" ", s.Name)
	d.optIdent(sqlToClause, s.NewName)
	d.cascade(s.Cascade)
}

func (s *AlterOperatorStmt) deparse(d *deparser) {
	d.ws("ALTER ")
	d.object(s.Operator)
	d.options(" SET ", s.Options)
}

func (s *CreateOperatorClassStmt) deparse(d *deparser) {
	d.ws("CREATE OPERATOR CLASS ")
	d.path(s.Name)
	d.flags(flag{s.Default, " DEFAULT"})
	d.ws(" FOR TYPE " + s.Type)
	d.optIdent(" USING ", s.Using)
	d.optPath(" FAMILY ", s.Family)
	d.ws(" AS ")
	d.classItems(s.Items)
}

func (d *deparser) classItems(items []OperatorClassItem) {
	d.list(len(items), func(i int) {
		it := &items[i]
		d.ws(it.Kind + " " + it.Number + it.Storage)
		if len(it.Types) > 0 {
			d.ws(" (" + strings.Join(it.Types, ", ") + ")")
		}
		if it.Object != nil {
			d.char(' ')
			d.objectName(it.Object)
		}
		d.flags(flag{it.ForSearch, " FOR SEARCH"})
		d.optPath(" FOR ORDER BY ", it.OrderBy)
	})
}

func (s *CreateOperatorFamilyStmt) deparse(d *deparser) {
	d.ws("CREATE OPERATOR FAMILY ")
	d.path(s.Name)
	d.optIdent(" USING ", s.Using)
}

func (s *AlterOperatorFamilyStmt) deparse(d *deparser) {
	d.ws("ALTER OPERATOR FAMILY ")
	d.path(s.Name)
	d.optIdent(" USING ", s.Using)
	d.flags(flag{s.Drop, " DROP "}, flag{!s.Drop, " ADD "})
	d.classItems(s.Items)
}

func (s *CreateConversionStmt) deparse(d *deparser) {
	d.ws("CREATE ")
	d.flags(flag{s.Default, "DEFAULT "})
	d.ws("CONVERSION ")
	d.path(s.Name)
	d.ws(" FOR ")
	d.str(s.From)
	d.ws(sqlToClause)
	d.str(s.To)
	d.optPath(sqlFromClause, s.Function)
}

func (s *AlterTextSearchDictionaryStmt) deparse(d *deparser) {
	d.ws("ALTER TEXT SEARCH DICTIONARY ")
	d.path(s.Name)
	d.options(" ", s.Options)
}

func (s *AlterTextSearchConfigurationStmt) deparse(d *deparser) {
	d.ws("ALTER TEXT SEARCH CONFIGURATION ")
	d.path(s.Name)
	d.ws(" " + s.Action + " MAPPING")
	d.optIfExists(s.IfExists)
	if len(s.Tokens) > 0 {
		d.ws(" FOR ")
		d.identList(s.Tokens)
	}
	d.optPath(" REPLACE ", s.Replace)
	if len(s.Dictionaries) > 0 {
		d.ws(" WITH ")
		d.paths(s.Dictionaries)
	}
}

func (s *CreateStatisticsStmt) deparse(d *deparser) {
	d.ws("CREATE STATISTICS")
	d.flags(flag{s.IfNotExists, " IF NOT EXISTS"})
	d.optPath(" ", s.Name)
	d.optNames(s.Kinds)
	d.ws(" ON ")
	d.exprList(s.Exprs)
	d.tableList(sqlFromClause, s.From)
}

func (s *AlterStatisticsStmt) deparse(d *deparser) {
	d.ws("ALTER STATISTICS ")
	d.ifExists(s.IfExists)
	d.path(s.Name)
	d.ws(" SET STATISTICS " + s.Target)
}

func (s *CreateAccessMethodStmt) deparse(d *deparser) {
	d.ws("CREATE ACCESS METHOD " + quoteIdent(s.Name) + " TYPE " + s.Type)
	d.optPath(" HANDLER ", s.Handler)
}

func (s *CreateSequenceStmt) deparse(d *deparser) {
	d.ws("CREATE ")
	d.persistence(s.Temporary, s.Unlogged)
	d.ws("SEQUENCE ")
	d.ifNotExists(s.IfNotExists)
	d.tableName(s.Sequence)
	d.sequenceOptions(" ", s.Options)
}

func (s *AlterSequenceStmt) deparse(d *deparser) {
	d.ws("ALTER SEQUENCE ")
	d.ifExists(s.IfExists)
	d.tableName(s.Sequence)
	d.sequenceOptions(" ", s.Options)
}

// sequenceOptions renders the options with the text space in front of each one.
func (d *deparser) sequenceOptions(space string, list []SequenceOption) {
	for i := range list {
		o := &list[i]
		d.ws(space + o.Kind)
		if o.Value != "" {
			d.ws(" " + o.Value)
		}
		d.optPath(" ", o.Name)
	}
}

func (s *CreateSchemaStmt) deparse(d *deparser) {
	d.ws("CREATE SCHEMA")
	d.flags(flag{s.IfNotExists, " IF NOT EXISTS"})
	d.optIdent(" ", s.Name)
	d.optRole(" AUTHORIZATION ", s.Owner)
	for _, e := range s.Elements {
		d.char(' ')
		d.node(e)
	}
}

package pgparse

import "strings"

// Role names a role in a statement.
type Role struct {
	Name string

	// Keyword is true when Name is one of the words CURRENT_USER, CURRENT_ROLE
	// and SESSION_USER, and not the name of a role. PUBLIC is the name "public".
	Keyword bool
}

// ObjectRef names a database object in a statement such as DROP, COMMENT or
// GRANT. The Kind decides which of the other fields apply.
type ObjectRef struct {
	// Kind is the object type in upper case: "FUNCTION", "SCHEMA", "TEXT SEARCH
	// PARSER".
	Kind string

	// Name holds the parts of the name. For a COLUMN, it is the column only. For
	// an OPERATOR, the last part is the operator. For a LARGE OBJECT, it is the
	// number.
	Name []string

	// Table is the relation for a table, a view, an index or a sequence, and the
	// table of a COLUMN, a CONSTRAINT, a POLICY, a RULE or a TRIGGER.
	Table *TableName

	// Signature holds the argument types of a function, a procedure, a routine,
	// an aggregate or an operator. It is nil when the statement gives none.
	Signature *Signature

	// Type is the type of a TYPE, a DOMAIN or a TRANSFORM, the source type of a
	// CAST, and the domain of a CONSTRAINT on a domain.
	Type string

	Target string // the target type of a CAST
	Using  string // the index method of an OPERATOR CLASS or OPERATOR FAMILY, or the language of a TRANSFORM
	Role   *Role  // the role of a ROLE or a USER MAPPING
	Server string // the server of a USER MAPPING
}

// Signature is the list of argument types that identifies a function, an
// aggregate or an operator.
type Signature struct {
	Args    []FuncArg
	OrderBy []FuncArg // the ORDER BY arguments of an ordered-set aggregate
	Star    bool      // the aggregate takes any row: count(*)
}

// FuncArg is an argument of a function, or a column of RETURNS TABLE. For a
// missing side of an operator, Type is "none".
type FuncArg struct {
	Mode    string // "IN", "OUT", "INOUT", "VARIADIC", or "" when not given
	Name    string // "" when not given
	Type    string
	Default Expr // nil when absent
}

// Option is one element of an option list, such as WITH (fillfactor = 70).
type Option struct {
	Namespace string // "toast" in toast.autovacuum_enabled, or ""
	Name      string
	Value     *OptionValue // nil when the option has no value
}

// OptionValue is the value of an Option.
type OptionValue struct {
	Kind OptionKind
	Text string   // the value, except for OptionList; a string is decoded
	List []string // the names of an OptionList
}

// OptionKind classifies an OptionValue.
type OptionKind uint8

// The kinds of option value.
const (
	OptionWord     OptionKind = iota // a keyword, a name or a type, quoted where necessary
	OptionString                     // 'text'
	OptionNumber                     // a number, possibly negative
	OptionOperator                   // an operator, possibly OPERATOR(schema.op)
	OptionStar                       // *
	OptionList                       // (a, b)
)

// ForeignOption is one element of OPTIONS (...) for a foreign object.
type ForeignOption struct {
	Action string // "ADD", "SET" or "DROP" in ALTER, or ""
	Name   string
	Value  string // "" for DROP
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

// role parses the name of a role, or a keyword that stands for one.
func (p *parser) role() Role {
	if w := p.eatAny("CURRENT_USER", "CURRENT_ROLE", "SESSION_USER"); w != "" {
		return Role{Name: w, Keyword: true}
	}
	return Role{Name: p.name()}
}

// optRole parses keyword and a role, or returns nil when keyword is not next.
func (p *parser) optRole(keyword string) *Role {
	if !p.eat(keyword) {
		return nil
	}
	r := p.role()
	return &r
}

// roles parses role [, role]*.
func (p *parser) roles() []Role {
	var out []Role
	p.commas(func() { out = append(out, p.role()) })
	return out
}

// mappedRole parses the role of a user mapping, where USER is the current user.
func (p *parser) mappedRole() *Role {
	if p.eat("USER") {
		return &Role{Name: "CURRENT_USER", Keyword: true}
	}
	r := p.role()
	return &r
}

// operatorPath parses [schema.]operator.
func (p *parser) operatorPath() []string {
	var out []string
	for !p.failed && isName(&p.toks[p.pos]) {
		out = append(out, p.name())
		p.wantTok(TokenDot)
	}
	return append(out, p.operator())
}

// operator parses one operator symbol.
func (p *parser) operator() string {
	t := p.toks[p.pos]
	if p.failed || !isSymbol(p.text(&t)) {
		p.fail()
		return ""
	}
	p.advance()
	return p.text(&t)
}

// isSymbol reports whether v has the characters of an operator only.
func isSymbol(v string) bool {
	return v != "" && strings.Trim(v, "+-*/<>=~!@#%^&|`?") == ""
}

// signature parses the argument list of a function or an aggregate.
func (p *parser) signature() *Signature {
	s := &Signature{}
	p.wantTok(TokenLParen)
	switch {
	case p.eatTok(TokenStar):
		s.Star = true
	case p.atTok(TokenRParen):
	case p.at("ORDER BY"):
	default:
		s.Args = p.funcArgs()
	}
	if p.eat("ORDER BY") {
		s.OrderBy = p.funcArgs()
	}
	p.wantTok(TokenRParen)
	return s
}

// operatorSignature parses (left, right), where NONE stands for a missing side.
func (p *parser) operatorSignature() *Signature {
	s := &Signature{}
	p.parens(func() { s.Args = append(s.Args, FuncArg{Type: p.typeName()}) })
	return s
}

func (p *parser) funcArgs() []FuncArg {
	var out []FuncArg
	p.commas(func() { out = append(out, p.funcArg()) })
	return out
}

// argMode parses the optional mode of an argument.
func (p *parser) argMode() string {
	if p.eat("IN OUT") {
		return "INOUT"
	}
	return p.eatAny("INOUT", "IN", "OUT", "VARIADIC")
}

// funcArg parses [mode] [name] type or name mode type, and an optional default.
func (p *parser) funcArg() FuncArg {
	a := FuncArg{Mode: p.argMode()}
	start := p.pos
	a.Type = p.typeName()
	if !p.failed && !p.endsArg() {
		// The first word was the name of the argument, not its type.
		p.pos = start
		a.Name = p.label()
		if a.Mode == "" {
			a.Mode = p.argMode()
		}
		a.Type = p.typeName()
	}
	if p.eat("DEFAULT") || p.eatTok(TokenEq) {
		a.Default = p.value()
	}
	return a
}

// endsArg reports whether the current token can follow the type of an argument.
func (p *parser) endsArg() bool {
	switch p.tokType() {
	case TokenComma, TokenRParen, TokenEq:
		return true
	}
	return p.at("DEFAULT") || p.at("ORDER BY")
}

// function parses a function name with an optional argument list.
func (p *parser) function(kind string) *ObjectRef {
	o := &ObjectRef{Kind: kind, Name: p.funcPath()}
	if p.atTok(TokenLParen) {
		o.Signature = p.signature()
	}
	return o
}

// funcPath parses the name of a function. PostgreSQL allows some reserved words
// there, such as left.
func (p *parser) funcPath() []string {
	if !p.failed && funcKeyword(p.toks[p.pos].kw) {
		return []string{p.label()}
	}
	return p.path()
}

// relationKinds returns the object types that are relations. A phrase comes
// before a phrase that it starts with.
func relationKinds() []string {
	return []string{sqlTable, sqlSequence, sqlMaterializedView, sqlView, sqlIndex, sqlForeignTable}
}

// pathKinds returns the object types with a qualified name.
func pathKinds() []string {
	return []string{
		"COLLATION", "CONVERSION", sqlStatistics, "TEXT SEARCH PARSER",
		"TEXT SEARCH DICTIONARY", "TEXT SEARCH TEMPLATE", "TEXT SEARCH CONFIGURATION",
	}
}

// nameKinds returns the object types with an unqualified name.
func nameKinds() []string {
	return []string{
		"ACCESS METHOD", sqlEventTrigger, sqlExtension, sqlForeignDataWrapper,
		"PROCEDURAL LANGUAGE", sqlLanguage, sqlPublication, sqlSchema, sqlServer, sqlDatabase,
		sqlSubscription, sqlTablespace,
	}
}

// object parses the type and the name of an object.
func (p *parser) object() *ObjectRef { return p.objectOf(p.objectKind()) }

// objectKind parses an object type.
func (p *parser) objectKind() string {
	for _, kinds := range [][]string{
		relationKinds(), pathKinds(), nameKinds(),
		{
			sqlColumn, sqlType, sqlDomain, sqlAggregate, sqlFunction, sqlProcedure, sqlRoutine,
			sqlOperatorClass, sqlOperatorFamily, sqlOperator, sqlConstraint, sqlPolicy, sqlRule,
			sqlTrigger, sqlTransform, sqlLargeObject, sqlCast, sqlRole,
		},
	} {
		if kind := p.eatAny(kinds...); kind != "" {
			return strings.TrimPrefix(kind, "PROCEDURAL ")
		}
	}
	p.fail()
	return ""
}

// objectOf parses the name of an object of the given type.
func (p *parser) objectOf(kind string) *ObjectRef {
	o := &ObjectRef{Kind: kind}
	switch kind {
	case sqlTable, sqlSequence, sqlMaterializedView, sqlView, sqlIndex, sqlForeignTable:
		o.Table = p.relation()
	case sqlColumn:
		p.column(o)
	case sqlType, sqlDomain:
		o.Type = p.typeName()
	case sqlFunction, sqlProcedure, sqlRoutine, sqlAggregate:
		return p.function(kind)
	case sqlOperator:
		o.Name = p.operatorPath()
		o.Signature = p.operatorSignature()
	case sqlOperatorClass, sqlOperatorFamily:
		o.Name = p.path()
		p.want("USING")
		o.Using = p.name()
	case sqlConstraint, sqlPolicy, sqlRule, sqlTrigger:
		o.Name = []string{p.name()}
		p.want("ON")
		if kind == sqlConstraint && p.at("DOMAIN") && isName(p.peek()) && !p.isWordAt(1, "is") {
			p.advance()
			o.Type = p.typeName()
		} else {
			o.Table = p.relation()
		}
	case sqlTransform:
		p.want("FOR")
		o.Type = p.typeName()
		p.want("LANGUAGE")
		o.Using = p.name()
	case sqlCast:
		p.wantTok(TokenLParen)
		o.Type = p.typeName()
		p.want("AS")
		o.Target = p.typeName()
		p.wantTok(TokenRParen)
	case sqlLargeObject:
		o.Name = []string{p.number()}
	case sqlRole:
		r := p.role()
		o.Role = &r
	default:
		o.Name = p.path()
	}
	return o
}

// column parses table.column into o. PostgreSQL rejects a column without a table
// only after the parse.
func (p *parser) column(o *ObjectRef) {
	parts := p.path()
	last := len(parts) - 1
	o.Name = parts[last:]
	if last > 0 {
		o.Table = &TableName{}
		p.check(p.setTableName(o.Table, parts[:last]))
	}
}

// options parses (name [= value] [, ...]).
func (p *parser) options() []Option {
	var out []Option
	p.parens(func() {
		o := Option{Name: p.label()}
		if p.eatTok(TokenDot) {
			o.Namespace, o.Name = o.Name, p.label()
		}
		if p.eatTok(TokenEq) {
			o.Value = p.optionValue()
		}
		out = append(out, o)
	})
	return out
}

// withOptions parses WITH and an option list, or returns nil when WITH and a
// parenthesis are not next.
func (p *parser) withOptions() []Option {
	if !p.at("WITH") || p.peek().Type != TokenLParen {
		return nil
	}
	p.advance()
	return p.options()
}

// optionValue parses the value after an equals sign.
func (p *parser) optionValue() *OptionValue {
	switch {
	case p.atTok(TokenString):
		return &OptionValue{Kind: OptionString, Text: p.str()}
	case p.atNumber():
		return &OptionValue{Kind: OptionNumber, Text: p.number()}
	case p.at("OPERATOR") && p.peek().Type == TokenLParen:
		p.advance()
		p.advance()
		path := p.operatorPath()
		p.wantTok(TokenRParen)
		var d deparser
		d.operatorPath(path)
		return &OptionValue{Kind: OptionOperator, Text: "OPERATOR(" + string(d.b) + ")"}
	case p.atTok(TokenIdent), p.atTok(TokenKeyword):
		return &OptionValue{Kind: OptionWord, Text: p.typeName()}
	}
	return &OptionValue{Kind: OptionOperator, Text: p.operator()}
}

// utilityOptions parses (name [value] [, ...]), the options of a utility
// statement.
func (p *parser) utilityOptions() []Option {
	var out []Option
	p.parens(func() { out = append(out, Option{Name: p.label(), Value: p.utilityValue()}) })
	return out
}

// utilityValue parses the optional value of an option without an equals sign.
func (p *parser) utilityValue() *OptionValue {
	switch {
	case p.atTok(TokenComma), p.atTok(TokenRParen):
		return nil
	case p.atTok(TokenString):
		return &OptionValue{Kind: OptionString, Text: p.str()}
	case p.atNumber():
		return &OptionValue{Kind: OptionNumber, Text: p.number()}
	case p.eatTok(TokenStar):
		return &OptionValue{Kind: OptionStar, Text: "*"}
	case p.atTok(TokenLParen):
		v := &OptionValue{Kind: OptionList}
		p.parens(func() { v.List = append(v.List, p.nameOrStr()) })
		return v
	case !p.toks[p.pos].quoted:
		return &OptionValue{Kind: OptionWord, Text: p.label()}
	}
	return &OptionValue{Kind: OptionWord, Text: quoteIdent(p.label())}
}

// foreignOptions parses the optional OPTIONS ([ADD|SET|DROP] name 'value', ...).
func (p *parser) foreignOptions() []ForeignOption {
	if !p.at("OPTIONS") || p.peek().Type != TokenLParen {
		return nil
	}
	p.advance()
	var out []ForeignOption
	p.parens(func() {
		var o ForeignOption
		if p.peek().Type != TokenString { // Else the word is the name.
			o.Action = p.eatAny("ADD", "SET", "DROP")
		}
		o.Name = p.label()
		if o.Action != sqlDrop {
			o.Value = p.str()
		}
		out = append(out, o)
	})
	return out
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (d *deparser) role(r Role) {
	if r.Keyword {
		d.ws(r.Name)
		return
	}
	d.ws(quoteIdent(r.Name))
}

func (d *deparser) roles(list []Role) {
	d.list(len(list), func(i int) { d.role(list[i]) })
}

// optRole renders keyword and the role, or nothing when r is nil.
func (d *deparser) optRole(keyword string, r *Role) {
	if r != nil {
		d.ws(keyword)
		d.role(*r)
	}
}

// funcPath renders the name of a function. The name of a type or a special
// function has quotes: "substring".
func (d *deparser) funcPath(parts []string) {
	if len(parts) == 1 && typeWord(parts[0]) {
		d.ws(`"` + parts[0] + `"`)
		return
	}
	d.path(parts)
}

// operatorPath renders [schema.]operator.
func (d *deparser) operatorPath(parts []string) {
	last := len(parts) - 1
	if last < 0 {
		return
	}
	for _, s := range parts[:last] {
		d.ws(quoteIdent(s))
		d.char('.')
	}
	d.ws(parts[last])
}

func (d *deparser) funcArgs(args []FuncArg) {
	d.list(len(args), func(i int) {
		a := &args[i]
		if a.Mode != "" {
			d.ws(a.Mode)
			d.char(' ')
		}
		if a.Name != "" {
			d.funcPath([]string{a.Name})
			d.char(' ')
		}
		d.ws(a.Type)
		d.clause(" DEFAULT ", a.Default)
	})
}

func (d *deparser) signature(s *Signature) {
	if s == nil {
		return
	}
	d.char('(')
	if s.Star {
		d.char('*')
	}
	d.funcArgs(s.Args)
	if len(s.OrderBy) > 0 {
		if len(s.Args) > 0 {
			d.char(' ')
		}
		d.ws("ORDER BY ")
		d.funcArgs(s.OrderBy)
	}
	d.char(')')
}

// object renders the type and the name of an object.
func (d *deparser) object(o *ObjectRef) {
	d.ws(o.Kind)
	d.char(' ')
	d.objectName(o)
}

// objectName renders the name of an object without its type.
func (d *deparser) objectName(o *ObjectRef) {
	switch o.Kind {
	case sqlColumn:
		if o.Table != nil {
			d.tableName(o.Table)
			d.char('.')
		}
		d.path(o.Name)
	case sqlOperator:
		d.operatorPath(o.Name)
		d.signature(o.Signature)
	case sqlType, sqlDomain:
		d.ws(o.Type)
	case sqlTransform:
		d.ws("FOR ")
		d.ws(o.Type)
		d.optIdent(" LANGUAGE ", o.Using)
	case sqlCast:
		d.ws("(" + o.Type + " AS " + o.Target + ")")
	case sqlLargeObject:
		d.ws(strings.Join(o.Name, ""))
	case sqlUserMapping:
		d.optRole("FOR ", o.Role)
		d.optIdent(" SERVER ", o.Server)
	default:
		d.plainObject(o)
	}
}

// plainObject renders the parts of a name that most object types share.
func (d *deparser) plainObject(o *ObjectRef) {
	switch o.Kind {
	case sqlFunction, sqlProcedure, sqlRoutine, sqlAggregate:
		d.funcPath(o.Name)
	default:
		d.path(o.Name)
	}
	d.optRole("", o.Role)
	d.signature(o.Signature)
	d.optIdent(" USING ", o.Using)
	switch {
	case o.Table != nil && len(o.Name) > 0:
		d.ws(" ON ")
		d.tableName(o.Table)
	case o.Table != nil:
		d.relation(o.Table)
	case o.Type != "":
		d.ws(" ON DOMAIN " + o.Type)
	}
}

// optionName renders the name of an option. PostgreSQL allows every keyword
// there without quotes.
func (d *deparser) optionName(name string) {
	if plainWord(name) {
		d.ws(name)
		return
	}
	d.ws(quoteIdent(name))
}

// plainWord reports whether s is a word in lower case.
func plainWord(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < 'a' || c > 'z') && c != '_' && (i == 0 || !isDigit(c)) {
			return false
		}
	}
	return s != ""
}

func (d *deparser) optionValue(v *OptionValue) {
	switch v.Kind {
	case OptionString:
		d.str(v.Text)
	case OptionList:
		d.char('(')
		d.identList(v.List)
		d.char(')')
	case OptionWord, OptionNumber, OptionOperator, OptionStar:
		d.ws(v.Text)
	}
}

// options renders keyword and (name = value, ...), or nothing for an empty list.
func (d *deparser) options(keyword string, list []Option) { d.optionList(keyword, " = ", list) }

// utilityOptions renders (name value, ...) and a space, or nothing for an empty
// list.
func (d *deparser) utilityOptions(list []Option) {
	d.optionList("", " ", list)
	if len(list) > 0 {
		d.char(' ')
	}
}

func (d *deparser) optionList(keyword, equals string, list []Option) {
	if len(list) == 0 {
		return
	}
	d.ws(keyword)
	d.char('(')
	d.list(len(list), func(i int) {
		o := &list[i]
		if o.Namespace != "" {
			d.optionName(o.Namespace)
			d.char('.')
		}
		d.optionName(o.Name)
		if o.Value != nil {
			d.ws(equals)
			d.optionValue(o.Value)
		}
	})
	d.char(')')
}

// foreignOptions renders " OPTIONS (...)", or nothing for an empty list.
func (d *deparser) foreignOptions(list []ForeignOption) {
	if len(list) == 0 {
		return
	}
	d.ws(" OPTIONS (")
	d.list(len(list), func(i int) {
		o := &list[i]
		if o.Action != "" {
			d.ws(o.Action)
			d.char(' ')
		}
		d.optionName(o.Name)
		if o.Action != sqlDrop {
			d.char(' ')
			d.str(o.Value)
		}
	})
	d.char(')')
}

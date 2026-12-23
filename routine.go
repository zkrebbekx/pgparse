package pgparse

import "strings"

// This file has the statements for functions, procedures, triggers, rules,
// policies, casts, transforms and languages.

// CreateFunctionStmt is CREATE [OR REPLACE] {FUNCTION | PROCEDURE}.
type CreateFunctionStmt struct {
	Procedure bool
	OrReplace bool
	Name      []string
	Args      []FuncArg

	Returns      string    // the return type, or "" when not given
	ReturnsTable []FuncArg // the columns of RETURNS TABLE
	Options      []FunctionOption

	Return Expr   // the body RETURN expression, nil when absent
	Atomic bool   // the body is BEGIN ATOMIC ... END
	Body   []Stmt // the statements of BEGIN ATOMIC
}

// FunctionOption is an option of CREATE FUNCTION or ALTER FUNCTION.
type FunctionOption struct {
	// Kind is "LANGUAGE", "AS", "IMMUTABLE", "STABLE", "VOLATILE", "STRICT", "CALLED
	// ON NULL INPUT", "SECURITY DEFINER", "SECURITY INVOKER", "LEAKPROOF", "NOT
	// LEAKPROOF", "WINDOW", "COST", "ROWS", "PARALLEL", "SUPPORT", "TRANSFORM" or
	// "SET".
	Kind    string
	Value   string   // the language, the cost, the rows or the parallel mode
	Text    []string // AS 'source', or AS 'object file', 'symbol'
	Support []string // the name of the support function
	Types   []string // TRANSFORM FOR TYPE
	Set     Stmt     // *SetStmt or *ResetStmt
}

// ReturnStmt is RETURN expression in the body of an SQL function.
type ReturnStmt struct{ Expr Expr }

// AlterFunctionStmt changes the options of a function, a procedure or a routine.
type AlterFunctionStmt struct {
	Function *ObjectRef
	Options  []FunctionOption
}

// CreateTriggerStmt is CREATE [OR REPLACE] [CONSTRAINT] TRIGGER.
type CreateTriggerStmt struct {
	OrReplace   bool
	Constraint  bool
	Name        string
	Timing      string // "BEFORE", "AFTER" or "INSTEAD OF"
	Events      []TriggerEvent
	Table       *TableName
	From        *TableName          // the other table of a constraint trigger
	Attributes  []string            // "DEFERRABLE", "INITIALLY DEFERRED", ...
	Referencing []TriggerTransition // REFERENCING OLD TABLE AS name ...
	ForEachRow  bool
	When        Expr
	Function    []string
	Args        []string
}

// TriggerEvent is an event that fires a trigger.
type TriggerEvent struct {
	Kind    string // "INSERT", "UPDATE", "DELETE" or "TRUNCATE"
	Columns []string
}

// TriggerTransition names the old or the new rows for a trigger.
type TriggerTransition struct {
	New   bool // NEW, not OLD
	Table bool // TABLE, not ROW
	Name  string
}

// CreateEventTriggerStmt is CREATE EVENT TRIGGER.
type CreateEventTriggerStmt struct {
	Name     string
	Event    string
	When     []EventTriggerFilter
	Function []string
}

// EventTriggerFilter is variable IN ('value', ...).
type EventTriggerFilter struct {
	Variable string
	Values   []string
}

// AlterEventTriggerStmt is ALTER EVENT TRIGGER name {ENABLE [REPLICA | ALWAYS] | DISABLE}.
type AlterEventTriggerStmt struct {
	Name string
	Mode string // "ENABLE", "ENABLE REPLICA", "ENABLE ALWAYS" or "DISABLE"
}

// CreateRuleStmt is CREATE [OR REPLACE] RULE.
type CreateRuleStmt struct {
	OrReplace bool
	Name      string
	Event     string // "SELECT", "INSERT", "UPDATE" or "DELETE"
	Table     *TableName
	Where     Expr
	Instead   bool
	Actions   []Stmt // empty for NOTHING
}

// CreatePolicyStmt is CREATE POLICY.
type CreatePolicyStmt struct {
	Name        string
	Table       *TableName
	Restrictive bool
	Command     string // "SELECT", "INSERT", "UPDATE" or "DELETE", or "" for ALL
	Roles       []Role // empty for PUBLIC
	Using       Expr
	Check       Expr
}

// AlterPolicyStmt is ALTER POLICY.
type AlterPolicyStmt struct {
	Name  string
	Table *TableName
	Roles []Role
	Using Expr
	Check Expr
}

// CreateCastStmt is CREATE CAST (source AS target).
type CreateCastStmt struct {
	Source   string
	Target   string
	Function *ObjectRef // nil for WITHOUT FUNCTION and WITH INOUT
	InOut    bool       // WITH INOUT
	Context  string     // "IMPLICIT", "ASSIGNMENT" or ""
}

// CreateTransformStmt is CREATE [OR REPLACE] TRANSFORM.
type CreateTransformStmt struct {
	OrReplace bool
	Type      string
	Language  string
	FromSQL   *ObjectRef // nil when absent
	ToSQL     *ObjectRef // nil when absent
}

// CreateLanguageStmt is CREATE [OR REPLACE] [TRUSTED] LANGUAGE.
type CreateLanguageStmt struct {
	OrReplace bool
	Trusted   bool
	Name      string
	Handler   []string
	Inline    []string
	Validator []string
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

// createFunction parses the rest of CREATE FUNCTION or CREATE PROCEDURE into s.
func (p *parser) createFunction(s *CreateFunctionStmt) Stmt {
	s.Name = p.funcPath()
	p.wantTok(TokenLParen)
	if !p.atTok(TokenRParen) {
		s.Args = p.funcArgs()
	}
	p.wantTok(TokenRParen)
	switch {
	case p.eat("RETURNS TABLE"):
		p.parens(func() {
			s.ReturnsTable = append(s.ReturnsTable, FuncArg{Name: p.label(), Type: p.typeName()})
		})
	case p.at("RETURNS") && !p.at("RETURNS NULL"):
		p.advance()
		s.Returns = p.typeName()
	}
	s.Options = p.functionOptions()
	switch {
	case p.eat("RETURN"):
		s.Return = p.value()
	case p.eat("BEGIN ATOMIC"):
		s.Atomic = true
		s.Body = p.atomicBody()
	}
	return s
}

// atomicBody parses the statements of BEGIN ATOMIC ... END.
func (p *parser) atomicBody() []Stmt {
	var out []Stmt
	for !p.failed && !p.eat("END") {
		if p.eatTok(TokenSemicolon) {
			continue
		}
		if p.eat("RETURN") {
			out = append(out, &ReturnStmt{Expr: p.value()})
		} else {
			out = append(out, p.statement())
		}
		p.wantTok(TokenSemicolon)
	}
	return out
}

// functionOptions parses the options that are next.
func (p *parser) functionOptions() []FunctionOption {
	var out []FunctionOption
	for !p.failed && !p.atStmtEnd() && !p.at("RETURN") && !p.at("BEGIN") {
		out = append(out, p.functionOption())
	}
	return out
}

func (p *parser) functionOption() FunctionOption {
	if p.at("SET") || p.at("RESET") {
		return FunctionOption{Kind: sqlSet, Set: p.setOrReset()}
	}
	if p.eat("RETURNS NULL ON NULL INPUT") {
		return FunctionOption{Kind: "STRICT"}
	}
	p.eat("EXTERNAL")
	o := FunctionOption{Kind: p.wantAny("LANGUAGE", "AS", "IMMUTABLE", "STABLE", "VOLATILE", "STRICT",
		"CALLED ON NULL INPUT", "SECURITY DEFINER", "SECURITY INVOKER", "LEAKPROOF", "NOT LEAKPROOF",
		"WINDOW", "COST", "ROWS", "PARALLEL", "SUPPORT", "TRANSFORM")}
	switch o.Kind {
	case sqlLanguage:
		o.Value = p.nonEmpty()
	case "AS":
		p.commas(func() { o.Text = append(o.Text, p.str()) })
	case "COST", sqlRows:
		o.Value = p.number()
	case "PARALLEL":
		o.Value = p.name()
	case "SUPPORT":
		o.Support = p.path()
	case sqlTransform:
		p.commas(func() {
			p.want("FOR TYPE")
			o.Types = append(o.Types, p.typeName())
		})
	}
	return o
}

// alterFunction parses the rest of ALTER FUNCTION, PROCEDURE or ROUTINE.
func (p *parser) alterFunction(kind string) Stmt {
	f := p.function(kind)
	if p.atObjectAction() {
		return p.alterObject(f)
	}
	s := &AlterFunctionStmt{Function: f}
	for !p.failed && !p.atStmtEnd() && !p.eat("RESTRICT") {
		s.Options = append(s.Options, p.functionOption())
	}
	if len(s.Options) == 0 {
		p.fail()
	}
	return s
}

// createTrigger parses the rest of CREATE TRIGGER into s.
func (p *parser) createTrigger(s *CreateTriggerStmt) Stmt {
	s.Name = p.name()
	s.Timing = p.wantAny("BEFORE", "AFTER", "INSTEAD OF")
	for {
		e := TriggerEvent{Kind: p.wantAny("INSERT", "UPDATE", "DELETE", "TRUNCATE")}
		if e.Kind == sqlUpdate && p.eat("OF") {
			e.Columns = p.names()
		}
		s.Events = append(s.Events, e)
		if !p.eat("OR") {
			break
		}
	}
	p.want("ON")
	s.Table = p.relation()
	if s.Constraint {
		if p.eat("FROM") {
			s.From = p.relation()
		}
		s.Attributes = p.constraintAttributes()
	}
	if p.eat("REFERENCING") {
		s.Referencing = p.transitions()
	}
	if p.eat("FOR") {
		p.eat("EACH")
		s.ForEachRow = p.wantAny("ROW", "STATEMENT") == "ROW"
	}
	if p.eat("WHEN") {
		s.When = p.parenValue()
	}
	s.Function = p.executeFunction()
	if !p.atTok(TokenRParen) {
		p.commas(func() { s.Args = append(s.Args, p.triggerArg()) })
	}
	p.wantTok(TokenRParen)
	return s
}

// executeFunction parses EXECUTE {FUNCTION | PROCEDURE} name (.
func (p *parser) executeFunction() []string {
	p.want("EXECUTE")
	p.wantAny("FUNCTION", "PROCEDURE")
	name := p.funcPath()
	p.wantTok(TokenLParen)
	return name
}

// triggerArg parses an argument of a trigger function. Each one is a string.
func (p *parser) triggerArg() string {
	if !p.atTok(TokenNumber) {
		return p.nameOrStr()
	}
	text := p.number()
	if numberKind(text) == LitInt {
		// PostgreSQL prints the value of an integer: 007 is '7', and 0x0F is '15'.
		return decimal(text)
	}
	return text
}

func (p *parser) transitions() []TriggerTransition {
	var out []TriggerTransition
	for len(out) == 0 || p.at("OLD") || p.at("NEW") {
		t := TriggerTransition{New: p.wantAny("OLD", "NEW") == "NEW"}
		t.Table = p.wantAny("TABLE", "ROW") == sqlTable
		p.eat("AS")
		t.Name = p.name()
		out = append(out, t)
	}
	return out
}

func (p *parser) createEventTrigger() Stmt {
	s := &CreateEventTriggerStmt{Name: p.name()}
	p.want("ON")
	s.Event = p.label()
	if p.eat("WHEN") {
		for {
			f := EventTriggerFilter{Variable: p.name()}
			p.want("IN")
			p.parens(func() { f.Values = append(f.Values, p.str()) })
			s.When = append(s.When, f)
			if !p.eat("AND") {
				break
			}
		}
	}
	s.Function = p.executeFunction()
	p.wantTok(TokenRParen)
	return s
}

func (p *parser) alterEventTrigger() Stmt {
	name := p.name()
	if p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlEventTrigger, Name: []string{name}})
	}
	return &AlterEventTriggerStmt{
		Name: name,
		Mode: p.wantAny("ENABLE REPLICA", "ENABLE ALWAYS", "ENABLE", "DISABLE"),
	}
}

// createRule parses the rest of CREATE RULE into s.
func (p *parser) createRule(s *CreateRuleStmt) Stmt {
	s.Name = p.name()
	p.want("AS ON")
	s.Event = p.wantAny("SELECT", "INSERT", "UPDATE", "DELETE")
	p.want("TO")
	s.Table = p.relation()
	if p.eat("WHERE") {
		s.Where = p.value()
	}
	p.want("DO")
	s.Instead = p.eatAny("INSTEAD", "ALSO") == "INSTEAD"
	switch {
	case p.eat("NOTHING"):
	case p.atTok(TokenLParen) && !p.parenIsQuery():
		p.advance()
		p.cteDepth++ // The last action ends at the parenthesis.
		for !p.failed && !p.atTok(TokenRParen) {
			if !p.eatTok(TokenSemicolon) {
				s.Actions = append(s.Actions, p.ruleAction())
			}
		}
		p.cteDepth--
		p.wantTok(TokenRParen)
	default:
		s.Actions = []Stmt{p.ruleAction()}
	}
	return s
}

// parenIsQuery reports whether the parenthesis that is next holds one query that
// goes on after it, such as (SELECT 1) UNION (SELECT 2).
func (p *parser) parenIsQuery() bool {
	depth := 0
	for i := p.pos; i < len(p.toks); i++ {
		switch p.toks[i].Type {
		case TokenLParen:
			depth++
		case TokenRParen:
			depth--
		}
		if depth == 0 {
			next := p.toks[min(i+1, len(p.toks)-1)].Type
			return next != TokenEOF && next != TokenSemicolon && next != TokenRParen
		}
	}
	return false
}

func (p *parser) ruleAction() Stmt {
	if p.at("CREATE") { // Do not recurse into a rule in a rule.
		p.fail()
	}
	s := p.statement()
	if !isQueryStmt(s) && !isStmt[*NotifyStmt](s) {
		p.fail()
	}
	return s
}

func (p *parser) createPolicy() Stmt {
	s := &CreatePolicyStmt{Name: p.name()}
	p.want("ON")
	s.Table = p.relation()
	if p.eat("AS") {
		s.Restrictive = p.wantAny("PERMISSIVE", "RESTRICTIVE") == "RESTRICTIVE"
	}
	if p.eat("FOR") {
		s.Command = p.wantAny("ALL", "SELECT", "INSERT", "UPDATE", "DELETE")
		if s.Command == sqlAll {
			s.Command = ""
		}
	}
	s.Roles, s.Using, s.Check = p.policyRules()
	return s
}

// policyRules parses [TO roles] [USING (expression)] [WITH CHECK (expression)].
func (p *parser) policyRules() (roles []Role, using, check Expr) {
	if p.eat("TO") {
		roles = p.roles()
	}
	if p.eat("USING") {
		using = p.parenValue()
	}
	if p.eat("WITH CHECK") {
		check = p.parenValue()
	}
	return roles, using, check
}

func (p *parser) alterPolicy() Stmt {
	ifExists := p.eat("IF EXISTS")
	o := p.objectOf("POLICY")
	if p.at("RENAME TO") {
		s := p.alterObject(o)
		s.IfExists = ifExists
		return s
	}
	if p.failed || ifExists {
		p.fail()
		return nil
	}
	s := &AlterPolicyStmt{Name: o.Name[0], Table: o.Table}
	s.Roles, s.Using, s.Check = p.policyRules()
	return s
}

func (p *parser) createCast() Stmt {
	o := p.objectOf("CAST")
	s := &CreateCastStmt{Source: o.Type, Target: o.Target}
	switch p.wantAny("WITH FUNCTION", "WITHOUT FUNCTION", "WITH INOUT") {
	case "WITH FUNCTION":
		s.Function = p.function("FUNCTION")
	case "WITH INOUT":
		s.InOut = true
	}
	if p.eat("AS") {
		s.Context = p.wantAny("IMPLICIT", "ASSIGNMENT")
	}
	return s
}

// createTransform parses the rest of CREATE TRANSFORM into s.
func (p *parser) createTransform(s *CreateTransformStmt) Stmt {
	o := p.objectOf("TRANSFORM")
	s.Type, s.Language = o.Type, o.Using
	p.parens(func() {
		switch p.wantAny("FROM SQL WITH FUNCTION", "TO SQL WITH FUNCTION") {
		case "FROM SQL WITH FUNCTION":
			s.FromSQL = p.function("FUNCTION")
		case "TO SQL WITH FUNCTION":
			s.ToSQL = p.function("FUNCTION")
		}
	})
	return s
}

// createLanguage parses the rest of CREATE LANGUAGE into s.
func (p *parser) createLanguage(s *CreateLanguageStmt) Stmt {
	s.Name = p.name()
	if !p.eat("HANDLER") {
		return s
	}
	s.Handler = p.path()
	if p.eat("INLINE") {
		s.Inline = p.path()
	}
	if p.eat("VALIDATOR") {
		s.Validator = p.path()
	} else {
		p.eat("NO VALIDATOR")
	}
	return s
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (s *CreateFunctionStmt) deparse(d *deparser) {
	d.create(s.OrReplace)
	d.flags(flag{s.Procedure, "PROCEDURE "}, flag{!s.Procedure, "FUNCTION "})
	d.funcPath(s.Name)
	d.char('(')
	d.funcArgs(s.Args)
	d.char(')')
	if s.Returns != "" {
		d.ws(" RETURNS " + s.Returns)
	}
	if len(s.ReturnsTable) > 0 {
		d.ws(" RETURNS TABLE (")
		d.funcArgs(s.ReturnsTable)
		d.char(')')
	}
	d.functionOptions(s.Options)
	d.clause(" RETURN ", s.Return)
	if !s.Atomic {
		return
	}
	d.ws(" BEGIN ATOMIC ")
	for _, stmt := range s.Body {
		d.node(stmt)
		d.ws("; ")
	}
	d.ws("END")
}

func (d *deparser) functionOptions(list []FunctionOption) {
	for i := range list {
		d.char(' ')
		d.functionOption(&list[i])
	}
}

func (d *deparser) functionOption(o *FunctionOption) {
	if o.Set != nil {
		d.node(o.Set)
		return
	}
	d.ws(o.Kind)
	switch o.Kind {
	case sqlLanguage, "PARALLEL":
		d.char(' ')
		d.ws(quoteIdent(o.Value))
	case "COST", sqlRows:
		d.char(' ')
		d.ws(o.Value)
	case "SUPPORT":
		d.char(' ')
		d.path(o.Support)
	case "AS":
		d.char(' ')
		d.list(len(o.Text), func(i int) { d.body(o.Text[i]) })
	case sqlTransform:
		d.ws(" FOR TYPE ")
		d.ws(strings.Join(o.Types, ", FOR TYPE "))
	}
}

func (s *ReturnStmt) deparse(d *deparser) {
	d.ws("RETURN ")
	d.expr(s.Expr)
}

func (s *AlterFunctionStmt) deparse(d *deparser) {
	d.ws("ALTER ")
	d.object(s.Function)
	d.functionOptions(s.Options)
}

func (s *CreateTriggerStmt) deparse(d *deparser) {
	d.create(s.OrReplace)
	d.flags(flag{s.Constraint, "CONSTRAINT "})
	d.ws("TRIGGER " + quoteIdent(s.Name) + " " + s.Timing + " ")
	for i := range s.Events {
		if i > 0 {
			d.ws(" OR ")
		}
		d.ws(s.Events[i].Kind)
		if len(s.Events[i].Columns) > 0 {
			d.ws(" OF ")
			d.identList(s.Events[i].Columns)
		}
	}
	d.ws(" ON ")
	d.tableName(s.Table)
	if s.From != nil {
		d.ws(sqlFromClause)
		d.tableName(s.From)
	}
	d.attributes(s.Attributes)
	if len(s.Referencing) > 0 {
		d.ws(" REFERENCING")
	}
	for _, t := range s.Referencing {
		d.flags(flag{t.New, " NEW"}, flag{!t.New, " OLD"}, flag{t.Table, " TABLE"}, flag{!t.Table, " ROW"})
		d.optIdent(" AS ", t.Name)
	}
	d.flags(flag{s.ForEachRow, " FOR EACH ROW"})
	d.parenClause(" WHEN ", s.When)
	d.ws(" EXECUTE FUNCTION ")
	d.funcPath(s.Function)
	d.char('(')
	d.list(len(s.Args), func(i int) { d.str(s.Args[i]) })
	d.char(')')
}

// attributes renders a space in front of each word group.
func (d *deparser) attributes(list []string) {
	for _, a := range list {
		d.char(' ')
		d.ws(a)
	}
}

func (s *CreateEventTriggerStmt) deparse(d *deparser) {
	d.ws("CREATE EVENT TRIGGER " + quoteIdent(s.Name) + " ON " + quoteIdent(s.Event))
	keyword := " WHEN "
	for i := range s.When {
		f := &s.When[i]
		d.ws(keyword + quoteIdent(f.Variable) + " IN (")
		d.list(len(f.Values), func(i int) { d.str(f.Values[i]) })
		d.char(')')
		keyword = " AND "
	}
	d.ws(" EXECUTE FUNCTION ")
	d.funcPath(s.Function)
	d.ws("()")
}

func (s *AlterEventTriggerStmt) deparse(d *deparser) {
	d.ws("ALTER EVENT TRIGGER " + quoteIdent(s.Name) + " " + s.Mode)
}

func (s *CreateRuleStmt) deparse(d *deparser) {
	d.create(s.OrReplace)
	d.ws("RULE " + quoteIdent(s.Name) + " AS ON " + s.Event + sqlToClause)
	d.tableName(s.Table)
	d.clause(" WHERE ", s.Where)
	d.ws(" DO ")
	d.flags(flag{s.Instead, "INSTEAD "}, flag{len(s.Actions) == 0, "NOTHING"})
	if len(s.Actions) == 0 {
		return
	}
	d.char('(')
	for i, a := range s.Actions {
		if i > 0 {
			d.ws("; ")
		}
		d.node(a)
	}
	d.char(')')
}

func (s *CreatePolicyStmt) deparse(d *deparser) {
	d.ws("CREATE POLICY " + quoteIdent(s.Name) + " ON ")
	d.tableName(s.Table)
	d.flags(flag{s.Restrictive, " AS RESTRICTIVE"}, flag{s.Command != "", " FOR " + s.Command})
	d.policyRules(s.Roles, s.Using, s.Check)
}

func (d *deparser) policyRules(roles []Role, using, check Expr) {
	if len(roles) > 0 {
		d.ws(sqlToClause)
		d.roles(roles)
	}
	d.parenClause(" USING ", using)
	d.parenClause(" WITH CHECK ", check)
}

func (s *AlterPolicyStmt) deparse(d *deparser) {
	d.ws("ALTER POLICY " + quoteIdent(s.Name) + " ON ")
	d.tableName(s.Table)
	d.policyRules(s.Roles, s.Using, s.Check)
}

func (s *CreateCastStmt) deparse(d *deparser) {
	d.ws("CREATE CAST (" + s.Source + " AS " + s.Target + ")")
	switch {
	case s.Function != nil:
		d.ws(" WITH FUNCTION ")
		d.objectName(s.Function)
	case s.InOut:
		d.ws(" WITH INOUT")
	default:
		d.ws(" WITHOUT FUNCTION")
	}
	d.flags(flag{s.Context != "", " AS " + s.Context})
}

func (s *CreateTransformStmt) deparse(d *deparser) {
	d.create(s.OrReplace)
	d.ws("TRANSFORM FOR " + s.Type + " LANGUAGE " + quoteIdent(s.Language) + " (")
	if s.FromSQL != nil {
		d.ws("FROM SQL WITH FUNCTION ")
		d.objectName(s.FromSQL)
	}
	d.flags(flag{s.FromSQL != nil && s.ToSQL != nil, ", "})
	if s.ToSQL != nil {
		d.ws("TO SQL WITH FUNCTION ")
		d.objectName(s.ToSQL)
	}
	d.char(')')
}

func (s *CreateLanguageStmt) deparse(d *deparser) {
	d.create(s.OrReplace)
	d.flags(flag{s.Trusted, "TRUSTED "})
	d.ws("LANGUAGE " + quoteIdent(s.Name))
	d.optPath(" HANDLER ", s.Handler)
	d.optPath(" INLINE ", s.Inline)
	d.optPath(" VALIDATOR ", s.Validator)
}

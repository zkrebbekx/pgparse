package pgparse

import (
	"slices"
	"strings"
)

// This file has the statements that control a session: transactions, settings,
// prepared statements, cursors and notifications.

// TransactionStmt controls a transaction.
type TransactionStmt struct {
	// Kind is "BEGIN", "START TRANSACTION", "COMMIT", "ROLLBACK", "SAVEPOINT",
	// "RELEASE", "ROLLBACK TO", "PREPARE TRANSACTION", "COMMIT PREPARED" or
	// "ROLLBACK PREPARED". END is a COMMIT, and ABORT is a ROLLBACK.
	Kind string

	// Name is the savepoint, or the identifier of a prepared transaction.
	Name  string
	Modes []string // "ISOLATION LEVEL SERIALIZABLE", "READ ONLY", "NOT DEFERRABLE", ...
	Chain bool     // AND CHAIN
}

// SetStmt changes a run-time setting. It is also the SET clause of ALTER ROLE,
// ALTER DATABASE, ALTER SYSTEM and CREATE FUNCTION.
//
// The special forms have the name of their setting: TIME ZONE is "timezone",
// SCHEMA is "search_path", NAMES is "client_encoding", ROLE is "role", SESSION
// AUTHORIZATION is "session_authorization" and XML OPTION is "xmloption".
type SetStmt struct {
	Scope string // "SESSION", "LOCAL" or ""

	// Name is the setting, or "TRANSACTION", "SESSION CHARACTERISTICS" or
	// "TRANSACTION SNAPSHOT".
	Name string

	// Values holds a *Literal for each value. A word is a string. SET TIME ZONE
	// can have an interval, which is a *CastExpr.
	Values      []Expr
	Default     bool     // TO DEFAULT
	FromCurrent bool     // FROM CURRENT
	Modes       []string // the modes of TRANSACTION and SESSION CHARACTERISTICS
}

// ResetStmt is RESET name or RESET ALL.
type ResetStmt struct {
	Name string // as in SetStmt; "transaction_isolation" for TRANSACTION ISOLATION LEVEL
	All  bool
}

// ShowStmt is SHOW name or SHOW ALL.
type ShowStmt struct {
	Name string // as in ResetStmt
	All  bool
}

// SetConstraintsStmt is SET CONSTRAINTS {ALL | name [, ...]} {DEFERRED | IMMEDIATE}.
type SetConstraintsStmt struct {
	Names    [][]string // the qualified names; empty for ALL
	Deferred bool
}

// AlterSystemStmt is ALTER SYSTEM {SET ... | RESET ...}.
type AlterSystemStmt struct {
	Set Stmt // *SetStmt or *ResetStmt
}

// PrepareStmt is PREPARE name [(types)] AS statement.
type PrepareStmt struct {
	Name  string
	Types []string
	Stmt  Stmt
}

// ExecuteStmt is EXECUTE name [(arguments)].
type ExecuteStmt struct {
	Name string
	Args []Expr
}

// DeallocateStmt is DEALLOCATE {name | ALL}.
type DeallocateStmt struct {
	Name string
	All  bool
}

// DeclareCursorStmt is DECLARE name [options] CURSOR [WITH HOLD] FOR query.
type DeclareCursorStmt struct {
	Name    string
	Options []string // "BINARY", "INSENSITIVE", "ASENSITIVE", "SCROLL", "NO SCROLL"
	Hold    bool
	Query   *SelectStmt
}

// FetchStmt is FETCH or MOVE.
type FetchStmt struct {
	Move bool // MOVE, not FETCH

	// Direction is "NEXT", "PRIOR", "FIRST", "LAST", "ABSOLUTE", "RELATIVE",
	// "FORWARD" or "BACKWARD", or "" when not given.
	Direction string
	Count     string // a number, "ALL", or "" when not given
	Cursor    string
}

// CloseStmt is CLOSE {cursor | ALL}.
type CloseStmt struct {
	Cursor string
	All    bool
}

// ListenStmt is LISTEN channel.
type ListenStmt struct{ Channel string }

// UnlistenStmt is UNLISTEN {channel | *}.
type UnlistenStmt struct {
	Channel string
	All     bool
}

// NotifyStmt is NOTIFY channel [, 'payload'].
type NotifyStmt struct {
	Channel string
	Payload string
}

// LoadStmt is LOAD 'file'.
type LoadStmt struct{ File string }

// DiscardStmt is DISCARD {ALL | PLANS | SEQUENCES | TEMPORARY}.
type DiscardStmt struct{ Target string }

// CheckpointStmt is CHECKPOINT.
type CheckpointStmt struct{}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

// transaction parses a transaction statement after its first word, which is
// kind.
func (p *parser) transaction(kind string) Stmt {
	s := &TransactionStmt{Kind: kind}
	switch kind {
	case "BEGIN":
		p.eatAny("WORK", "TRANSACTION")
		s.Modes = p.optTransactionModes()
	case "START TRANSACTION":
		s.Modes = p.optTransactionModes()
	case "SAVEPOINT", "RELEASE":
		if kind == "RELEASE" && p.peek().Type != TokenEOF && p.peek().Type != TokenSemicolon {
			p.eat("SAVEPOINT")
		}
		s.Name = p.name()
	case "PREPARE TRANSACTION":
		s.Name = p.str()
	default: // COMMIT and ROLLBACK
		p.endTransaction(s)
	}
	return s
}

// endTransaction parses the rest of COMMIT or ROLLBACK.
func (p *parser) endTransaction(s *TransactionStmt) {
	if p.eat("PREPARED") {
		s.Kind += " PREPARED"
		s.Name = p.str()
		return
	}
	p.eatAny("WORK", "TRANSACTION")
	switch {
	case s.Kind == "ROLLBACK" && p.eat("TO"):
		s.Kind = "ROLLBACK TO"
		if p.peek().Type != TokenEOF && p.peek().Type != TokenSemicolon {
			p.eat("SAVEPOINT")
		}
		s.Name = p.name()
	case p.eat("AND NO CHAIN"):
	default:
		s.Chain = p.eat("AND CHAIN")
	}
}

func (p *parser) optTransactionModes() []string {
	if p.atStmtEnd() {
		return nil
	}
	return p.transactionModes()
}

// transactionModes parses one or more modes. The comma between two modes is
// optional.
func (p *parser) transactionModes() []string {
	var out []string
	for {
		out = append(out, p.wantAny(
			"ISOLATION LEVEL READ UNCOMMITTED", "ISOLATION LEVEL READ COMMITTED",
			"ISOLATION LEVEL REPEATABLE READ", "ISOLATION LEVEL SERIALIZABLE",
			"READ ONLY", "READ WRITE", "DEFERRABLE", "NOT DEFERRABLE"))
		if !p.eatTok(TokenComma) && (p.failed || p.atStmtEnd()) {
			return out
		}
	}
}

// setStmt parses the rest of SET, as a statement.
func (p *parser) setStmt() Stmt {
	if p.eat("CONSTRAINTS") {
		s := &SetConstraintsStmt{}
		if !p.eat("ALL") {
			s.Names = p.paths()
		}
		s.Deferred = p.wantAny("DEFERRED", "IMMEDIATE") == "DEFERRED"
		return s
	}
	scope := ""
	if p.at("LOCAL") || (p.at("SESSION") && !p.at("SESSION AUTHORIZATION") && !p.at("SESSION CHARACTERISTICS")) {
		scope = p.eatAny("LOCAL", "SESSION")
	}
	s := p.setClause()
	s.Scope = scope
	return s
}

// setClause parses the rest of SET, without LOCAL or SESSION.
func (p *parser) setClause() *SetStmt {
	s := &SetStmt{}
	switch {
	case p.eat("TRANSACTION SNAPSHOT"):
		s.Name = "TRANSACTION SNAPSHOT"
		s.Values = []Expr{p.setString(p.str())}
	case p.eat("TRANSACTION"):
		s.Name, s.Modes = "TRANSACTION", p.transactionModes()
	case p.eat("SESSION CHARACTERISTICS AS TRANSACTION"):
		s.Name, s.Modes = "SESSION CHARACTERISTICS", p.transactionModes()
	case p.eat("TIME ZONE"):
		s.Name = wordTimezone
		if p.eat("LOCAL") {
			s.Default = true
		} else {
			p.setValues(s)
		}
	case p.eat("NAMES"):
		s.Name = "client_encoding"
		if p.atStmtEnd() {
			s.Default = true
		} else {
			p.setValues(s)
		}
	case p.eat("SESSION AUTHORIZATION"):
		s.Name = "session_authorization"
		p.setValues(s)
	case p.eat("XML OPTION"):
		s.Name = "xmloption"
		s.Values = []Expr{p.setString(p.wantAny("DOCUMENT", "CONTENT"))}
	default:
		p.setGeneric(s)
	}
	return s
}

// setGeneric parses name {TO | =} values, name FROM CURRENT, SCHEMA 'name' and
// ROLE name.
func (p *parser) setGeneric(s *SetStmt) {
	schema, role := p.at("SCHEMA"), p.at("ROLE")
	s.Name = strings.Join(p.path(), ".")
	switch {
	case p.eat("FROM CURRENT"):
		s.FromCurrent = true
	case p.eat("TO"), p.eatTok(TokenEq):
		p.setValues(s)
	case schema:
		s.Name = "search_path"
		s.Values = []Expr{p.setString(p.str())}
	case role:
		s.Values = []Expr{p.setString(p.nameOrStr())}
	default:
		p.fail()
	}
}

// setValues parses DEFAULT or value [, value]* into s.
func (p *parser) setValues(s *SetStmt) {
	if p.eat("DEFAULT") {
		s.Default = true
		return
	}
	p.commas(func() { s.Values = append(s.Values, p.setValue()) })
}

func (p *parser) setValue() Expr {
	switch {
	case p.atNumber():
		text := p.number()
		return p.newLiteral(numberKind(strings.TrimPrefix(text, "-")), text)
	case p.at("INTERVAL") && (p.peek().Type == TokenString || p.peek().Type == TokenLParen):
		e, err := p.parseInterval()
		p.check(err)
		if c, ok := e.(*CastExpr); !ok || !isPlainString(c.Expr) {
			p.fail()
		}
		return e
	}
	return p.setString(p.nameOrStr())
}

func isPlainString(e Expr) bool {
	l, ok := e.(*Literal)
	return ok && l.Kind == LitString
}

func (p *parser) setString(s string) Expr { return p.newLiteral(LitString, s) }

// settingName parses the name after RESET or SHOW. all reports the word ALL.
func (p *parser) settingName() (name string, all bool) {
	switch {
	case p.eat("ALL"):
		return "", true
	case p.eat("TIME ZONE"):
		return wordTimezone, false
	case p.eat("TRANSACTION ISOLATION LEVEL"):
		return "transaction_isolation", false
	case p.eat("SESSION AUTHORIZATION"):
		return "session_authorization", false
	}
	return strings.Join(p.path(), "."), false
}

func (p *parser) resetStmt() Stmt {
	name, all := p.settingName()
	return &ResetStmt{Name: name, All: all}
}

func (p *parser) showStmt() Stmt {
	name, all := p.settingName()
	return &ShowStmt{Name: name, All: all}
}

// setOrReset parses a SET or RESET clause.
func (p *parser) setOrReset() Stmt {
	if p.eat("RESET") {
		return p.resetStmt()
	}
	p.want("SET")
	return p.setClause()
}

func (p *parser) prepareStmt() Stmt {
	if p.at("TRANSACTION") && p.peek().Type == TokenString {
		p.advance()
		return p.transaction("PREPARE TRANSACTION")
	}
	s := &PrepareStmt{Name: p.name()}
	if p.atTok(TokenLParen) {
		s.Types = p.typeNames()
	}
	p.want("AS")
	s.Stmt = p.preparable()
	return s
}

// preparable parses a query or a data-modifying statement.
func (p *parser) preparable() Stmt {
	s := p.statement()
	if !isPreparable(s) {
		p.fail()
	}
	return s
}

func (p *parser) executeStmt() *ExecuteStmt {
	s := &ExecuteStmt{Name: p.name()}
	if p.atTok(TokenLParen) {
		s.Args = p.parenValues()
	}
	return s
}

func (p *parser) deallocateStmt() Stmt {
	if p.at("PREPARE") && p.peek().Type != TokenEOF && p.peek().Type != TokenSemicolon {
		p.advance()
	}
	if p.eat("ALL") {
		return &DeallocateStmt{All: true}
	}
	return &DeallocateStmt{Name: p.name()}
}

func (p *parser) declareStmt() Stmt {
	s := &DeclareCursorStmt{Name: p.name()}
	for !p.failed && !p.eat("CURSOR") {
		s.Options = append(s.Options,
			p.wantAny("BINARY", "INSENSITIVE", "ASENSITIVE", "SCROLL", "NO SCROLL"))
	}
	s.Hold = p.eatAny("WITH HOLD", "WITHOUT HOLD") == "WITH HOLD"
	p.want("FOR")
	s.Query = p.query()
	return s
}

// fetchStmt parses the rest of FETCH or MOVE into s.
func (p *parser) fetchStmt(s *FetchStmt) Stmt {
	if next := p.peek().Type; next != TokenEOF && next != TokenSemicolon {
		s.Direction = p.eatAny("NEXT", "PRIOR", "FIRST", "LAST", "ABSOLUTE", "RELATIVE", "FORWARD", "BACKWARD")
	}
	switch s.Direction {
	case "NEXT", "PRIOR", "FIRST", "LAST":
	case "ABSOLUTE", "RELATIVE":
		s.Count = p.number()
	default:
		if p.eat("ALL") {
			s.Count = sqlAll
		} else if p.atNumber() {
			s.Count = p.number()
		}
	}
	p.eatAny("FROM", "IN")
	s.Cursor = p.name()
	return s
}

func (p *parser) notifyStmt() Stmt {
	s := &NotifyStmt{Channel: p.name()}
	if p.eatTok(TokenComma) {
		s.Payload = p.str()
	}
	return s
}

func (p *parser) discardStmt() Stmt {
	if p.eat("TEMP") {
		return &DiscardStmt{Target: "TEMPORARY"}
	}
	return &DiscardStmt{Target: p.wantAny("ALL", "PLANS", "SEQUENCES", "TEMPORARY")}
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (s *TransactionStmt) deparse(d *deparser) {
	d.ws(s.Kind)
	switch s.Kind {
	case "PREPARE TRANSACTION", "COMMIT PREPARED", "ROLLBACK PREPARED":
		d.char(' ')
		d.str(s.Name)
	default:
		d.optIdent(" ", s.Name)
	}
	d.modes(s.Modes)
	d.flags(flag{s.Chain, " AND CHAIN"})
}

func (d *deparser) modes(modes []string) {
	if len(modes) > 0 {
		d.char(' ')
		d.ws(strings.Join(modes, ", "))
	}
}

func (s *SetStmt) deparse(d *deparser) {
	d.ws("SET ")
	if s.Scope != "" {
		d.ws(s.Scope)
		d.char(' ')
	}
	switch s.Name {
	case "TRANSACTION":
		d.ws(s.Name)
		d.modes(s.Modes)
		return
	case "SESSION CHARACTERISTICS":
		d.ws("SESSION CHARACTERISTICS AS TRANSACTION")
		d.modes(s.Modes)
		return
	case "TRANSACTION SNAPSHOT":
		d.ws("TRANSACTION SNAPSHOT ")
		d.exprList(s.Values)
		return
	case wordTimezone:
		if s.FromCurrent {
			d.ws("timezone FROM CURRENT")
			return
		}
		d.ws("TIME ZONE ")
	default:
		d.setting(s.Name)
		if s.FromCurrent {
			d.ws(" FROM CURRENT")
			return
		}
		d.ws(sqlToClause)
	}
	d.flags(flag{s.Default, sqlDefault})
	d.settingValues(s.Values)
}

// setting renders the name of a setting.
func (d *deparser) setting(name string) {
	parts := strings.Split(name, ".")
	if slices.Contains(parts, "") { // The quoted name "a." is one part.
		parts = []string{name}
	}
	d.path(parts)
}

// settingValues renders the values of SET. A string that is a plain word needs
// no quotes.
func (d *deparser) settingValues(values []Expr) {
	d.list(len(values), func(i int) {
		if l, ok := values[i].(*Literal); ok && l.Kind == LitString &&
			l.Val != "local" && plainWord(l.Val) && bareIdent(l.Val) {
			d.ws(l.Val)
			return
		}
		if c, ok := values[i].(*CastExpr); ok && strings.HasPrefix(c.Type, "interval") {
			d.interval(c)
			return
		}
		d.expr(values[i])
	})
}

// interval renders INTERVAL 'value' fields or INTERVAL(precision) 'value'. SET does
// not accept another form of cast.
func (d *deparser) interval(c *CastExpr) {
	d.ws("INTERVAL")
	fields := strings.TrimPrefix(c.Type, "interval")
	if strings.HasPrefix(fields, "(") {
		d.ws(fields)
		fields = ""
	}
	d.char(' ')
	d.expr(c.Expr)
	d.ws(fields)
}

func (s *ResetStmt) deparse(d *deparser) {
	d.ws("RESET ")
	d.settingOrAll(s.Name)
}

func (s *ShowStmt) deparse(d *deparser) {
	d.ws("SHOW ")
	d.settingOrAll(s.Name)
}

// settingOrAll renders a setting, or ALL for an empty name.
func (d *deparser) settingOrAll(name string) {
	if name == "" {
		d.ws("ALL")
		return
	}
	d.setting(name)
}

func (s *SetConstraintsStmt) deparse(d *deparser) {
	d.ws("SET CONSTRAINTS ")
	d.flags(flag{len(s.Names) == 0, sqlAll})
	d.paths(s.Names)
	d.flags(flag{s.Deferred, " DEFERRED"}, flag{!s.Deferred, " IMMEDIATE"})
}

func (d *deparser) paths(list [][]string) {
	d.list(len(list), func(i int) { d.path(list[i]) })
}

func (s *AlterSystemStmt) deparse(d *deparser) {
	d.ws("ALTER SYSTEM ")
	// Only the general form of SET is valid here.
	if set, ok := s.Set.(*SetStmt); ok && set.Name == wordTimezone {
		d.ws("SET timezone TO ")
		d.flags(flag{set.Default, sqlDefault})
		d.settingValues(set.Values)
		return
	}
	d.node(s.Set)
}

func (s *PrepareStmt) deparse(d *deparser) {
	d.ws("PREPARE ")
	d.ws(quoteIdent(s.Name))
	if len(s.Types) > 0 {
		d.ws(" (")
		d.ws(strings.Join(s.Types, ", "))
		d.char(')')
	}
	d.ws(" AS ")
	d.node(s.Stmt)
}

func (s *ExecuteStmt) deparse(d *deparser) {
	d.ws("EXECUTE ")
	d.ws(quoteIdent(s.Name))
	if len(s.Args) > 0 {
		d.char('(')
		d.exprList(s.Args)
		d.char(')')
	}
}

func (s *DeallocateStmt) deparse(d *deparser) {
	d.ws("DEALLOCATE ")
	d.nameOrAll(s.Name)
}

// nameOrAll renders a name, or ALL for an empty name.
func (d *deparser) nameOrAll(name string) {
	if name == "" {
		d.ws("ALL")
		return
	}
	d.ws(quoteIdent(name))
}

func (s *DeclareCursorStmt) deparse(d *deparser) {
	d.ws("DECLARE ")
	d.ws(quoteIdent(s.Name))
	for _, o := range s.Options {
		d.char(' ')
		d.ws(o)
	}
	d.ws(" CURSOR")
	d.flags(flag{s.Hold, " WITH HOLD"})
	d.ws(" FOR ")
	d.selectStmt(s.Query)
}

func (s *FetchStmt) deparse(d *deparser) {
	d.flags(flag{s.Move, "MOVE "}, flag{!s.Move, "FETCH "})
	for _, w := range []string{s.Direction, s.Count} {
		if w != "" {
			d.ws(w)
			d.char(' ')
		}
	}
	d.ws("FROM ")
	d.ws(quoteIdent(s.Cursor))
}

func (s *CloseStmt) deparse(d *deparser) {
	d.ws("CLOSE ")
	d.nameOrAll(s.Cursor)
}

func (s *ListenStmt) deparse(d *deparser) {
	d.ws("LISTEN ")
	d.ws(quoteIdent(s.Channel))
}

func (s *UnlistenStmt) deparse(d *deparser) {
	d.ws("UNLISTEN ")
	if s.All {
		d.char('*')
		return
	}
	d.ws(quoteIdent(s.Channel))
}

func (s *NotifyStmt) deparse(d *deparser) {
	d.ws("NOTIFY ")
	d.ws(quoteIdent(s.Channel))
	if s.Payload != "" {
		d.ws(", ")
		d.str(s.Payload)
	}
}

func (s *LoadStmt) deparse(d *deparser) {
	d.ws("LOAD ")
	d.str(s.File)
}

func (s *DiscardStmt) deparse(d *deparser) {
	d.ws("DISCARD ")
	d.ws(s.Target)
}

func (*CheckpointStmt) deparse(d *deparser) { d.ws("CHECKPOINT") }

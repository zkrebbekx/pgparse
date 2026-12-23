package pgparse

// This file has the statements that run, inspect or maintain other objects:
// EXPLAIN, COPY, MERGE, TRUNCATE, LOCK, VACUUM, CALL and similar.

// ExplainStmt is EXPLAIN [(options)] statement. The old forms EXPLAIN ANALYZE and
// EXPLAIN VERBOSE become options.
type ExplainStmt struct {
	Options []Option
	Stmt    Stmt
}

// CopyStmt is COPY {table [(columns)] | (query)} {FROM | TO} file.
type CopyStmt struct {
	Table   *TableName
	Columns []string
	Query   Stmt // the source of COPY (query) TO, else nil
	From    bool // COPY FROM, not COPY TO
	Program bool // File is a command
	File    string
	Std     bool // STDIN or STDOUT; File is then ""
	Options []Option
	Where   Expr // the filter of COPY FROM, nil when absent
}

// MergeStmt is MERGE INTO target USING source ON condition WHEN ....
type MergeStmt struct {
	With      []*CTE
	Table     *TableName
	Using     TableExpr
	On        Expr
	Whens     []MergeWhen
	Returning []SelectItem

	ReturningAliases ReturningAliases
}

// MergeWhen is one WHEN clause of MERGE.
type MergeWhen struct {
	Match string // "MATCHED", "NOT MATCHED" or "NOT MATCHED BY SOURCE"
	Cond  Expr   // the AND condition, nil when absent

	Action        string       // "UPDATE", "DELETE", "INSERT" or "DO NOTHING"
	Set           []Assignment // UPDATE SET
	Columns       []string     // the target columns of INSERT
	Overriding    string       // "USER" or "SYSTEM" of INSERT ... OVERRIDING, or ""
	Values        []Expr       // INSERT ... VALUES
	DefaultValues bool         // INSERT DEFAULT VALUES
}

// TruncateStmt is TRUNCATE table [, ...].
type TruncateStmt struct {
	Tables          []*TableName
	RestartIdentity bool
	Cascade         bool
}

// LockStmt is LOCK table [, ...] [IN mode MODE] [NOWAIT].
type LockStmt struct {
	Tables []*TableName
	Mode   string // "ACCESS SHARE", ..., or "" when not given
	NoWait bool
}

// VacuumStmt is VACUUM or ANALYZE. The old form VACUUM FULL FREEZE VERBOSE ANALYZE
// becomes options.
type VacuumStmt struct {
	Analyze bool // the statement is ANALYZE
	Options []Option
	Tables  []VacuumTable // empty for all tables
}

// VacuumTable is a table with optional columns in VACUUM or ANALYZE.
type VacuumTable struct {
	Table   *TableName
	Columns []string
}

// ClusterStmt is CLUSTER [(options)] [table [USING index]].
type ClusterStmt struct {
	Options []Option
	Table   *TableName // nil for all tables
	Index   string
}

// ReindexStmt is REINDEX [(options)] kind [CONCURRENTLY] name.
type ReindexStmt struct {
	Options      []Option
	Kind         string // "INDEX", "TABLE", "SCHEMA", "DATABASE" or "SYSTEM"
	Concurrently bool
	Table        *TableName // the index or the table
	Name         string     // the schema or the database; "" for the current database
}

// RefreshMatViewStmt is REFRESH MATERIALIZED VIEW view.
type RefreshMatViewStmt struct {
	View         *TableName
	Concurrently bool
	NoData       bool // WITH NO DATA
}

// CallStmt is CALL procedure(arguments).
type CallStmt struct{ Call *FuncCall }

// DoStmt is DO [LANGUAGE language] 'body'.
type DoStmt struct {
	Language string // "" when not given
	Body     string
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

// explainStmt parses the rest of EXPLAIN.
func (p *parser) explainStmt() Stmt {
	s := &ExplainStmt{}
	if p.atTok(TokenLParen) && !p.isQueryAt(p.pos+1) {
		s.Options = p.utilityOptions()
	} else {
		if p.eatAny("ANALYZE", "ANALYSE") != "" {
			s.Options = append(s.Options, Option{Name: wordAnalyze})
		}
		if p.eat("VERBOSE") {
			s.Options = append(s.Options, Option{Name: "verbose"})
		}
	}
	s.Stmt = p.statement()
	if !isPreparable(s.Stmt) && !isStmt[*DeclareCursorStmt](s.Stmt) && !isStmt[*CreateTableAsStmt](s.Stmt) &&
		!isStmt[*RefreshMatViewStmt](s.Stmt) && !isStmt[*ExecuteStmt](s.Stmt) {
		p.fail()
	}
	return s
}

// isQueryAt reports whether the token i, possibly after more parentheses, starts
// a query.
func (p *parser) isQueryAt(i int) bool {
	for i < len(p.toks)-1 && p.toks[i].Type == TokenLParen {
		i++
	}
	t := &p.toks[min(i, len(p.toks)-1)]
	switch t.kw {
	case kwSelect, kwValues, kwWith:
		return true
	}
	return t.Type == TokenIdent && wordEqual(p.text(t), wordTable)
}

// copyStmt parses the rest of COPY.
func (p *parser) copyStmt() Stmt {
	s := &CopyStmt{}
	if p.eatTok(TokenLParen) {
		p.cteDepth++ // The query ends at the parenthesis.
		s.Query = p.preparable()
		p.cteDepth--
		p.wantTok(TokenRParen)
	} else {
		if p.at("BINARY") && isName(p.peek()) && !p.isWordAt(1, "from") && !p.isWordAt(1, "to") {
			p.advance()
			s.Options = []Option{wordOption("format", "binary")}
		}
		s.Table = p.relation()
		s.Columns = p.optParenNames()
	}
	s.From = p.wantAny("FROM", "TO") == sqlFrom
	if p.at("PROGRAM") {
		p.advance()
		s.Program = true
	}
	if !s.Program && p.eatAny("STDIN", "STDOUT") != "" {
		s.Std = true
	} else {
		s.File = p.str()
	}
	p.copyOptions(s)
	if s.From && p.eat("WHERE") {
		s.Where = p.value()
	}
	return s
}

func wordOption(name, word string) Option {
	return Option{Name: name, Value: &OptionValue{Kind: OptionWord, Text: word}}
}

// copyOptions parses the options of COPY, in the list form or in the old form.
func (p *parser) copyOptions(s *CopyStmt) {
	if p.eatAny("USING DELIMITERS", "DELIMITERS") != "" {
		s.Options = append(s.Options, p.stringOption("delimiter"))
	}
	p.eat("WITH")
	if p.atTok(TokenLParen) {
		s.Options = append(s.Options, p.utilityOptions()...)
		return
	}
	for !p.failed && !p.atStmtEnd() && !p.at("WHERE") {
		s.Options = append(s.Options, p.copyOption())
	}
}

// copyOption parses one option of the old form, and returns the option of the
// list form with the same meaning.
func (p *parser) copyOption() Option {
	switch w := p.wantAny("BINARY", "CSV", "FREEZE", "HEADER", "DELIMITER", "NULL", "QUOTE",
		"ESCAPE", "ENCODING", "FORCE QUOTE", "FORCE NOT NULL", "FORCE NULL"); w {
	case "BINARY":
		return wordOption("format", "binary")
	case "CSV":
		return wordOption("format", "csv")
	case "FREEZE":
		return wordOption("freeze", "true")
	case "HEADER":
		return wordOption("header", "true")
	case "DELIMITER":
		return p.stringOption("delimiter")
	case sqlNull:
		return p.stringOption("null")
	case "QUOTE":
		return p.stringOption("quote")
	case "ESCAPE":
		return p.stringOption("escape")
	case "ENCODING":
		return p.stringOption("encoding")
	case "FORCE QUOTE":
		return p.columnsOption("force_quote")
	case "FORCE NOT NULL":
		return p.columnsOption("force_not_null")
	}
	return p.columnsOption("force_null")
}

// stringOption parses [AS] 'text' as the value of the option name.
func (p *parser) stringOption(name string) Option {
	p.eat("AS")
	return Option{Name: name, Value: &OptionValue{Kind: OptionString, Text: p.str()}}
}

// columnsOption parses * or a list of columns as the value of the option name.
func (p *parser) columnsOption(name string) Option {
	if p.eatTok(TokenStar) {
		return Option{Name: name, Value: &OptionValue{Kind: OptionStar, Text: "*"}}
	}
	return Option{Name: name, Value: &OptionValue{Kind: OptionList, List: p.names()}}
}

// mergeStmt parses MERGE.
func (p *parser) mergeStmt(with []*CTE) Stmt {
	p.want("MERGE INTO")
	s := &MergeStmt{With: with, Table: p.inheritedRelation()}
	if p.failed {
		return s
	}
	var err error
	if !p.at("USING") {
		s.Table.Alias, _, err = p.parseTableAlias()
		p.check(err)
	}
	p.want("USING")
	if p.failed {
		return s
	}
	s.Using, err = p.parseTableExpr()
	p.check(err)
	p.want("ON")
	s.On = p.value()
	for p.at("WHEN") || len(s.Whens) == 0 {
		s.Whens = append(s.Whens, p.mergeWhen())
		if p.failed {
			return s
		}
	}
	s.Returning, s.ReturningAliases, err = p.parseReturning()
	p.check(err)
	return s
}

// mergeWhen parses one WHEN clause.
func (p *parser) mergeWhen() MergeWhen {
	p.want("WHEN")
	w := MergeWhen{Match: p.wantAny("MATCHED", "NOT MATCHED BY SOURCE", "NOT MATCHED")}
	if w.Match == "NOT MATCHED" {
		p.eat("BY TARGET")
	}
	if p.eat("AND") {
		w.Cond = p.value()
	}
	p.want("THEN")
	w.Action = p.wantAny("UPDATE", "DELETE", "INSERT", "DO NOTHING")
	if p.failed || (w.Match == "NOT MATCHED") != (w.Action == sqlInsert) && w.Action != "DO NOTHING" {
		p.fail()
		return w
	}
	switch w.Action {
	case sqlUpdate:
		p.want("SET")
		if !p.failed {
			set, err := p.parseAssignments()
			p.check(err)
			w.Set = set
		}
	case sqlInsert:
		p.mergeInsert(&w)
	}
	return w
}

// mergeInsert parses the rest of an INSERT action.
func (p *parser) mergeInsert(w *MergeWhen) {
	if p.eat("DEFAULT VALUES") {
		w.DefaultValues = true
		return
	}
	var err error
	if p.atTok(TokenLParen) {
		w.Columns, err = p.parseColumnTargets()
		p.check(err)
	}
	if p.eat("OVERRIDING") {
		w.Overriding = p.wantAny("USER", "SYSTEM")
		p.want("VALUE")
	}
	p.want("VALUES")
	p.wantTok(TokenLParen)
	if !p.failed {
		w.Values, err = p.parseValueList(nil)
		p.check(err)
	}
	p.wantTok(TokenRParen)
}

func (p *parser) truncateStmt() Stmt {
	p.eat("TABLE")
	s := &TruncateStmt{Tables: p.inheritedRelations()}
	s.RestartIdentity = p.eatAny("RESTART IDENTITY", "CONTINUE IDENTITY") == "RESTART IDENTITY"
	s.Cascade = p.cascade()
	return s
}

// inheritedRelations parses [ONLY] name [*] [, ...].
func (p *parser) inheritedRelations() []*TableName {
	var out []*TableName
	p.commas(func() { out = append(out, p.inheritedRelation()) })
	return out
}

func (p *parser) lockStmt() Stmt {
	p.eat("TABLE")
	s := &LockStmt{Tables: p.inheritedRelations()}
	if p.eat("IN") {
		s.Mode = p.wantAny("ACCESS SHARE", "ROW SHARE", "ROW EXCLUSIVE", "SHARE UPDATE EXCLUSIVE",
			"SHARE ROW EXCLUSIVE", "SHARE", "EXCLUSIVE", "ACCESS EXCLUSIVE")
		p.want("MODE")
	}
	s.NoWait = p.eat("NOWAIT")
	return s
}

// vacuumStmt parses the rest of VACUUM or ANALYZE into s.
func (p *parser) vacuumStmt(s *VacuumStmt) Stmt {
	if p.atTok(TokenLParen) {
		s.Options = p.utilityOptions()
	} else {
		words := []string{"FULL", "FREEZE", sqlVerbose, "ANALYZE", "ANALYSE"}
		if s.Analyze {
			words = []string{sqlVerbose}
		}
		s.Options = p.wordOptions(words)
	}
	if p.atStmtEnd() {
		return s
	}
	p.commas(func() {
		s.Tables = append(s.Tables, VacuumTable{Table: p.inheritedRelation(), Columns: p.optParenNames()})
	})
	return s
}

// wordOptions parses the words that are next, in the order of the list, as
// options.
func (p *parser) wordOptions(words []string) []Option {
	var out []Option
	for _, w := range words {
		if p.eat(w) {
			name := foldIdent(w)
			if name == wordAnalyse {
				name = wordAnalyze
			}
			out = append(out, Option{Name: name})
		}
	}
	return out
}

func (p *parser) clusterStmt() Stmt {
	s := &ClusterStmt{}
	if p.atTok(TokenLParen) {
		s.Options = p.utilityOptions()
	} else {
		s.Options = p.wordOptions([]string{sqlVerbose})
	}
	if p.atStmtEnd() {
		return s
	}
	s.Table = p.relation()
	switch {
	case p.eat("USING"):
		s.Index = p.name()
	case p.eat("ON"): // the old form: CLUSTER index ON table
		if !p.failed {
			s.Index = s.Table.Name
		}
		s.Table = p.relation()
	}
	return s
}

func (p *parser) reindexStmt() Stmt {
	s := &ReindexStmt{}
	if p.atTok(TokenLParen) {
		s.Options = p.utilityOptions()
	}
	s.Kind = p.wantAny("INDEX", "TABLE", "SCHEMA", "DATABASE", "SYSTEM")
	s.Concurrently = p.eat("CONCURRENTLY")
	switch s.Kind {
	case sqlIndex, sqlTable:
		s.Table = p.relation()
	case sqlSchema:
		s.Name = p.name()
	default:
		if !p.atStmtEnd() {
			s.Name = p.name()
		}
	}
	return s
}

func (p *parser) refreshStmt() Stmt {
	p.want("MATERIALIZED VIEW")
	s := &RefreshMatViewStmt{Concurrently: p.eat("CONCURRENTLY"), View: p.relation()}
	s.NoData = p.noData()
	return s
}

// noData parses the optional WITH [NO] DATA, and reports WITH NO DATA.
func (p *parser) noData() bool {
	return p.eatAny("WITH NO DATA", "WITH DATA") == "WITH NO DATA"
}

func (p *parser) callStmt() Stmt {
	call, ok := p.value().(*FuncCall)
	if !ok {
		p.fail()
	}
	return &CallStmt{Call: call}
}

func (p *parser) doStmt() Stmt {
	s := &DoStmt{}
	seen := false
	for !p.failed && !p.atStmtEnd() {
		switch {
		case s.Language == "" && p.eat("LANGUAGE"):
			s.Language = p.nonEmpty()
		case !seen:
			s.Body, seen = p.str(), true
		default:
			p.fail()
		}
	}
	if !seen {
		p.fail()
	}
	return s
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (s *ExplainStmt) deparse(d *deparser) {
	d.ws("EXPLAIN ")
	d.utilityOptions(s.Options)
	d.node(s.Stmt)
}

func (s *CopyStmt) deparse(d *deparser) {
	d.ws("COPY ")
	if s.Query != nil {
		d.char('(')
		d.node(s.Query)
		d.char(')')
	} else {
		d.tableName(s.Table)
		d.optNames(s.Columns)
	}
	d.flags(flag{s.From, sqlFromClause}, flag{!s.From, sqlToClause}, flag{s.Program, "PROGRAM "})
	if s.Std {
		d.flags(flag{s.From, "STDIN"}, flag{!s.From, "STDOUT"})
	} else {
		d.str(s.File)
	}
	d.optionList(" WITH ", " ", s.Options)
	d.clause(" WHERE ", s.Where)
}

func (s *MergeStmt) deparse(d *deparser) {
	d.with(s.With)
	d.ws("MERGE INTO ")
	d.target(s.Table)
	d.ws(" USING ")
	d.table(s.Using)
	d.ws(" ON ")
	d.expr(s.On)
	for i := range s.Whens {
		d.mergeWhen(&s.Whens[i])
	}
	d.returning(s.Returning, s.ReturningAliases)
}

func (d *deparser) mergeWhen(w *MergeWhen) {
	d.ws(" WHEN ")
	d.ws(w.Match)
	d.clause(" AND ", w.Cond)
	d.ws(" THEN ")
	d.ws(w.Action)
	switch {
	case w.DefaultValues:
		d.ws(" DEFAULT VALUES")
	case w.Action == sqlUpdate:
		d.ws(" SET ")
		d.assignments(w.Set)
	case w.Action == sqlInsert:
		if len(w.Columns) > 0 {
			d.ws(" (")
			d.targetList(w.Columns)
			d.char(')')
		}
		if w.Overriding != "" {
			d.ws(" OVERRIDING " + w.Overriding + " VALUE")
		}
		d.ws(" VALUES (")
		d.exprList(w.Values)
		d.char(')')
	}
}

func (s *TruncateStmt) deparse(d *deparser) {
	d.ws("TRUNCATE ")
	d.relations(s.Tables)
	d.flags(flag{s.RestartIdentity, " RESTART IDENTITY"})
	d.cascade(s.Cascade)
}

func (s *LockStmt) deparse(d *deparser) {
	d.ws("LOCK ")
	d.relations(s.Tables)
	if s.Mode != "" {
		d.ws(" IN " + s.Mode + " MODE")
	}
	d.flags(flag{s.NoWait, " NOWAIT"})
}

func (s *VacuumStmt) deparse(d *deparser) {
	d.flags(flag{s.Analyze, "ANALYZE"}, flag{!s.Analyze, "VACUUM"})
	d.optionList(" ", " ", s.Options)
	if len(s.Tables) > 0 {
		d.char(' ')
	}
	d.list(len(s.Tables), func(i int) {
		d.relation(s.Tables[i].Table)
		d.optNames(s.Tables[i].Columns)
	})
}

func (s *ClusterStmt) deparse(d *deparser) {
	d.ws("CLUSTER")
	d.optionList(" ", " ", s.Options)
	if s.Table != nil {
		d.char(' ')
		d.tableName(s.Table)
	}
	d.optIdent(" USING ", s.Index)
}

func (s *ReindexStmt) deparse(d *deparser) {
	d.ws("REINDEX ")
	d.utilityOptions(s.Options)
	d.ws(s.Kind)
	d.flags(flag{s.Concurrently, " CONCURRENTLY"})
	if s.Table != nil {
		d.char(' ')
		d.tableName(s.Table)
	}
	d.optIdent(" ", s.Name)
}

func (s *RefreshMatViewStmt) deparse(d *deparser) {
	d.ws("REFRESH MATERIALIZED VIEW ")
	d.concurrently(s.Concurrently)
	d.tableName(s.View)
	d.flags(flag{s.NoData, " WITH NO DATA"})
}

func (s *CallStmt) deparse(d *deparser) {
	d.ws("CALL ")
	d.expr(s.Call)
}

func (s *DoStmt) deparse(d *deparser) {
	d.ws("DO ")
	if s.Language != "" {
		d.ws("LANGUAGE " + quoteIdent(s.Language) + " ")
	}
	d.body(s.Body)
}

package pgparse

// This file has the statements for extensions, foreign data, publications and
// subscriptions.

// CreateExtensionStmt is CREATE EXTENSION.
type CreateExtensionStmt struct {
	Name        string
	IfNotExists bool
	Schema      string
	Version     string
	Cascade     bool
}

// AlterExtensionStmt is ALTER EXTENSION name {UPDATE [TO version] | ADD object | DROP
// object}.
type AlterExtensionStmt struct {
	Name    string
	Action  string     // "UPDATE", "ADD" or "DROP"
	Version string     // UPDATE TO, or ""
	Object  *ObjectRef // ADD and DROP
}

// ForeignDataWrapperStmt is CREATE or ALTER FOREIGN DATA WRAPPER.
type ForeignDataWrapperStmt struct {
	Alter     bool
	Name      string
	Functions []WrapperFunction
	Options   []ForeignOption
}

// WrapperFunction is a function of a foreign data wrapper.
type WrapperFunction struct {
	Kind string   // "HANDLER" or "VALIDATOR"
	Name []string // empty for NO HANDLER and NO VALIDATOR
}

// CreateServerStmt is CREATE SERVER.
type CreateServerStmt struct {
	Name        string
	IfNotExists bool
	Type        string
	Version     string
	Wrapper     string
	Options     []ForeignOption
}

// AlterServerStmt is ALTER SERVER name [VERSION 'version'] [OPTIONS (...)].
type AlterServerStmt struct {
	Name       string
	SetVersion bool   // VERSION is given
	Version    string // "" for VERSION NULL
	Options    []ForeignOption
}

// UserMappingStmt is CREATE or ALTER USER MAPPING.
type UserMappingStmt struct {
	Alter       bool
	IfNotExists bool
	Role        Role
	Server      string
	Options     []ForeignOption
}

// ImportForeignSchemaStmt is IMPORT FOREIGN SCHEMA.
type ImportForeignSchemaStmt struct {
	Schema  string
	Filter  string // "LIMIT TO", "EXCEPT" or ""
	Tables  []*TableName
	Server  string
	Into    string
	Options []ForeignOption
}

// CreatePublicationStmt is CREATE PUBLICATION.
type CreatePublicationStmt struct {
	Name      string
	AllTables bool
	Objects   []PublicationObject
	Options   []Option
}

// AlterPublicationStmt is ALTER PUBLICATION with objects or options.
type AlterPublicationStmt struct {
	Name    string
	Action  string // "ADD", "SET" or "DROP"
	Objects []PublicationObject
	Options []Option // SET (...)
}

// PublicationObject is a table, or all tables of a schema.
type PublicationObject struct {
	Table         *TableName // nil for a schema
	Columns       []string
	Where         Expr
	Schema        string // TABLES IN SCHEMA name
	CurrentSchema bool   // TABLES IN SCHEMA CURRENT_SCHEMA
}

// CreateSubscriptionStmt is CREATE SUBSCRIPTION.
type CreateSubscriptionStmt struct {
	Name         string
	Connection   string
	Publications []string
	Options      []Option
}

// AlterSubscriptionStmt is ALTER SUBSCRIPTION with one of its own actions.
type AlterSubscriptionStmt struct {
	Name string

	// Action is "SET", "CONNECTION", "REFRESH PUBLICATION", "ADD PUBLICATION", "DROP
	// PUBLICATION", "SET PUBLICATION", "ENABLE", "DISABLE" or "SKIP".
	Action       string
	Connection   string
	Publications []string
	Options      []Option
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

func (p *parser) createExtension() Stmt {
	s := &CreateExtensionStmt{IfNotExists: p.eat("IF NOT EXISTS"), Name: p.name()}
	p.eat("WITH")
	for !p.failed && !p.atStmtEnd() {
		switch p.wantAny("SCHEMA", "VERSION", "CASCADE") {
		case sqlSchema:
			s.Schema = p.name()
		case "VERSION":
			s.Version = p.nonEmpty()
		case "CASCADE":
			s.Cascade = true
		}
	}
	return s
}

func (p *parser) alterExtension() Stmt {
	s := &AlterExtensionStmt{Name: p.name()}
	if p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlExtension, Name: []string{s.Name}})
	}
	s.Action = p.wantAny("UPDATE", "ADD", "DROP")
	if s.Action != sqlUpdate {
		s.Object = p.object()
	} else if p.eat("TO") {
		s.Version = p.nonEmpty()
	}
	return s
}

// foreignDataWrapper parses the rest of CREATE or ALTER FOREIGN DATA WRAPPER into
// s.
func (p *parser) foreignDataWrapper(s *ForeignDataWrapperStmt) Stmt {
	s.Name = p.name()
	if s.Alter && p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlForeignDataWrapper, Name: []string{s.Name}})
	}
	for {
		var f WrapperFunction
		switch w := p.eatAny("HANDLER", "VALIDATOR", "NO HANDLER", "NO VALIDATOR"); w {
		case "":
			s.Options = p.foreignOptions()
			return s
		case "NO HANDLER":
			f.Kind = "HANDLER"
		case "NO VALIDATOR":
			f.Kind = "VALIDATOR"
		default:
			f.Kind, f.Name = w, p.path()
		}
		s.Functions = append(s.Functions, f)
	}
}

func (p *parser) createServer() Stmt {
	s := &CreateServerStmt{IfNotExists: p.eat("IF NOT EXISTS"), Name: p.name()}
	if p.eat("TYPE") {
		s.Type = p.checkName(p.str())
	}
	if p.eat("VERSION") && !p.eat("NULL") {
		s.Version = p.checkName(p.str())
	}
	p.want("FOREIGN DATA WRAPPER")
	s.Wrapper = p.name()
	s.Options = p.foreignOptions()
	return s
}

func (p *parser) alterServer() Stmt {
	s := &AlterServerStmt{Name: p.name()}
	if p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlServer, Name: []string{s.Name}})
	}
	s.SetVersion = p.eat("VERSION")
	if s.SetVersion && !p.eat("NULL") {
		s.Version = p.checkName(p.str())
	}
	s.Options = p.foreignOptions()
	return s
}

// userMapping parses the rest of CREATE or ALTER USER MAPPING into s.
func (p *parser) userMapping(s *UserMappingStmt) Stmt {
	s.IfNotExists = p.eat("IF NOT EXISTS")
	p.want("FOR")
	s.Role = *p.mappedRole()
	p.want("SERVER")
	s.Server = p.name()
	s.Options = p.foreignOptions()
	return s
}

func (p *parser) importStmt() Stmt {
	p.want("FOREIGN SCHEMA")
	s := &ImportForeignSchemaStmt{Schema: p.name(), Filter: p.eatAny("LIMIT TO", "EXCEPT")}
	if s.Filter != "" {
		p.parens(func() { s.Tables = append(s.Tables, p.inheritedRelation()) })
	}
	p.want("FROM SERVER")
	s.Server = p.name()
	p.want("INTO")
	s.Into = p.name()
	s.Options = p.foreignOptions()
	return s
}

func (p *parser) createPublication() Stmt {
	s := &CreatePublicationStmt{Name: p.name()}
	if p.eat("FOR ALL TABLES") {
		s.AllTables = true
	} else if p.eat("FOR") {
		s.Objects = p.publicationObjects()
	}
	s.Options = p.withOptions()
	return s
}

func (p *parser) alterPublication() Stmt {
	s := &AlterPublicationStmt{Name: p.name()}
	if p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlPublication, Name: []string{s.Name}})
	}
	s.Action = p.wantAny("ADD", "SET", "DROP")
	if p.atTok(TokenLParen) {
		if s.Action != sqlSet {
			p.fail()
		}
		s.Options = p.options()
	} else {
		s.Objects = p.publicationObjects()
	}
	return s
}

// publicationObjects parses a list of tables and schemas. An object without a
// keyword has the type of the object before it.
func (p *parser) publicationObjects() []PublicationObject {
	var out []PublicationObject
	kind := ""
	p.commas(func() {
		if w := p.eatAny("TABLES IN SCHEMA", "TABLE"); w != "" {
			kind = w
		}
		var o PublicationObject
		switch {
		case kind == "":
			p.fail()
		case kind == sqlTable:
			o.Table = p.inheritedRelation()
			o.Columns = p.optParenNames()
			if p.eat("WHERE") {
				o.Where = p.parenValue()
			}
		case p.eat("CURRENT_SCHEMA"):
			o.CurrentSchema = true
		default:
			o.Schema = p.name()
		}
		out = append(out, o)
	})
	return out
}

func (p *parser) createSubscription() Stmt {
	s := &CreateSubscriptionStmt{Name: p.name()}
	p.want("CONNECTION")
	s.Connection = p.str()
	p.want("PUBLICATION")
	s.Publications = p.names()
	s.Options = p.withOptions()
	return s
}

func (p *parser) alterSubscription() Stmt {
	s := &AlterSubscriptionStmt{Name: p.name()}
	if p.atObjectAction() {
		return p.alterObject(&ObjectRef{Kind: sqlSubscription, Name: []string{s.Name}})
	}
	s.Action = p.wantAny("CONNECTION", "REFRESH PUBLICATION", "ADD PUBLICATION", "DROP PUBLICATION",
		"SET PUBLICATION", "SET", "ENABLE", "DISABLE", "SKIP")
	switch s.Action {
	case sqlSet, "SKIP":
		s.Options = p.options()
		return s
	case "CONNECTION":
		s.Connection = p.str()
		return s
	case "ADD PUBLICATION", "DROP PUBLICATION", "SET PUBLICATION":
		s.Publications = p.names()
	case "ENABLE", "DISABLE":
		return s
	}
	s.Options = p.withOptions()
	return s
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (s *CreateExtensionStmt) deparse(d *deparser) {
	d.ws("CREATE EXTENSION ")
	d.ifNotExists(s.IfNotExists)
	d.ws(quoteIdent(s.Name))
	d.optIdent(" SCHEMA ", s.Schema)
	if s.Version != "" {
		d.ws(" VERSION ")
		d.str(s.Version)
	}
	d.cascade(s.Cascade)
}

func (s *AlterExtensionStmt) deparse(d *deparser) {
	d.ws("ALTER EXTENSION " + quoteIdent(s.Name) + " " + s.Action)
	if s.Version != "" {
		d.ws(sqlToClause)
		d.str(s.Version)
	}
	if s.Object != nil {
		d.char(' ')
		d.object(s.Object)
	}
}

func (s *ForeignDataWrapperStmt) deparse(d *deparser) {
	d.flags(flag{s.Alter, sqlAlter}, flag{!s.Alter, "CREATE"})
	d.ws(" FOREIGN DATA WRAPPER " + quoteIdent(s.Name))
	for _, f := range s.Functions {
		d.flags(flag{len(f.Name) == 0, " NO"})
		d.ws(" " + f.Kind)
		d.optPath(" ", f.Name)
	}
	d.foreignOptions(s.Options)
}

func (s *CreateServerStmt) deparse(d *deparser) {
	d.ws("CREATE SERVER ")
	d.ifNotExists(s.IfNotExists)
	d.ws(quoteIdent(s.Name))
	if s.Type != "" {
		d.ws(" TYPE ")
		d.str(s.Type)
	}
	if s.Version != "" {
		d.ws(" VERSION ")
		d.str(s.Version)
	}
	d.ws(" FOREIGN DATA WRAPPER " + quoteIdent(s.Wrapper))
	d.foreignOptions(s.Options)
}

func (s *AlterServerStmt) deparse(d *deparser) {
	d.ws("ALTER SERVER " + quoteIdent(s.Name))
	switch {
	case s.Version != "":
		d.ws(" VERSION ")
		d.str(s.Version)
	case s.SetVersion:
		d.ws(" VERSION NULL")
	}
	d.foreignOptions(s.Options)
}

func (s *UserMappingStmt) deparse(d *deparser) {
	d.flags(flag{s.Alter, sqlAlter}, flag{!s.Alter, "CREATE"})
	d.ws(" USER MAPPING ")
	d.ifNotExists(s.IfNotExists)
	d.ws("FOR ")
	d.role(s.Role)
	d.optIdent(" SERVER ", s.Server)
	d.foreignOptions(s.Options)
}

func (s *ImportForeignSchemaStmt) deparse(d *deparser) {
	d.ws("IMPORT FOREIGN SCHEMA " + quoteIdent(s.Schema))
	if s.Filter != "" {
		d.ws(" " + s.Filter + " (")
		d.relations(s.Tables)
		d.char(')')
	}
	d.ws(" FROM SERVER " + quoteIdent(s.Server) + " INTO " + quoteIdent(s.Into))
	d.foreignOptions(s.Options)
}

func (s *CreatePublicationStmt) deparse(d *deparser) {
	d.ws("CREATE PUBLICATION " + quoteIdent(s.Name))
	d.flags(flag{s.AllTables, " FOR ALL TABLES"}, flag{len(s.Objects) > 0, " FOR "})
	d.publicationObjects(s.Objects)
	d.options(" WITH ", s.Options)
}

func (d *deparser) publicationObjects(list []PublicationObject) {
	d.list(len(list), func(i int) {
		o := &list[i]
		if o.Table == nil {
			d.ws("TABLES IN SCHEMA ")
			d.flags(flag{o.CurrentSchema, "CURRENT_SCHEMA"})
			d.optIdent("", o.Schema)
			return
		}
		d.ws("TABLE ")
		d.relation(o.Table)
		d.optNames(o.Columns)
		d.parenClause(" WHERE ", o.Where)
	})
}

func (s *AlterPublicationStmt) deparse(d *deparser) {
	d.ws("ALTER PUBLICATION " + quoteIdent(s.Name) + " " + s.Action + " ")
	d.publicationObjects(s.Objects)
	d.options("", s.Options)
}

func (s *CreateSubscriptionStmt) deparse(d *deparser) {
	d.ws("CREATE SUBSCRIPTION " + quoteIdent(s.Name) + " CONNECTION ")
	d.str(s.Connection)
	d.ws(" PUBLICATION ")
	d.identList(s.Publications)
	d.options(" WITH ", s.Options)
}

func (s *AlterSubscriptionStmt) deparse(d *deparser) {
	d.ws("ALTER SUBSCRIPTION " + quoteIdent(s.Name) + " " + s.Action)
	switch s.Action {
	case "CONNECTION":
		d.char(' ')
		d.str(s.Connection)
	case sqlSet, "SKIP":
		d.options(" ", s.Options)
		return
	}
	if len(s.Publications) > 0 {
		d.char(' ')
		d.identList(s.Publications)
	}
	d.options(" WITH ", s.Options)
}

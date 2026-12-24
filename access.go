package pgparse

import "strings"

// This file has the statements for roles, privileges, ownership, comments,
// databases and tablespaces.

// GrantStmt is GRANT or REVOKE of privileges on objects.
type GrantStmt struct {
	Revoke bool

	// GrantOption is WITH GRANT OPTION, or REVOKE GRANT OPTION FOR.
	GrantOption bool
	Privileges  []Privilege

	// Kind is the object type: "TABLE", "SEQUENCE", "FUNCTION", "SCHEMA", ..., or
	// "ALL TABLES IN SCHEMA" and similar. In ALTER DEFAULT PRIVILEGES, it is
	// "TABLES", "FUNCTIONS" or similar.
	Kind    string
	Tables  []*TableName // the objects, when Kind is TABLE or SEQUENCE
	Objects []*ObjectRef // the objects, for every other Kind

	Grantees  []Role
	GrantedBy *Role // nil when absent
	Cascade   bool  // REVOKE ... CASCADE
}

// Privilege is a privilege, possibly on some columns only.
type Privilege struct {
	Name    string // in upper case: "SELECT", "ALL", "ALTER SYSTEM"
	Columns []string
}

// GrantRoleStmt is GRANT or REVOKE of the membership in roles.
type GrantRoleStmt struct {
	Revoke       bool
	RevokeOption string // "ADMIN", "INHERIT" or "SET" of REVOKE ... OPTION FOR, or ""
	Roles        []string
	Members      []Role
	Options      []RoleGrantOption // WITH ADMIN OPTION, WITH INHERIT FALSE, ...
	GrantedBy    *Role
	Cascade      bool // REVOKE ... CASCADE
}

// RoleGrantOption is an option of GRANT role.
type RoleGrantOption struct {
	Name  string // "admin", "inherit" or "set"
	Value bool   // false for WITH name FALSE
}

// AlterDefaultPrivilegesStmt is ALTER DEFAULT PRIVILEGES.
type AlterDefaultPrivilegesStmt struct {
	Roles   []Role   // FOR ROLE
	Schemas []string // IN SCHEMA
	Grant   *GrantStmt
}

// CreateRoleStmt is CREATE ROLE, CREATE USER or CREATE GROUP.
type CreateRoleStmt struct {
	Kind    string // "ROLE", "USER" or "GROUP"
	Name    string
	Options []RoleOption
}

// RoleOption is an option of CREATE ROLE or ALTER ROLE.
type RoleOption struct {
	// Kind is "SUPERUSER", "NOLOGIN", "PASSWORD", "CONNECTION LIMIT", "VALID UNTIL",
	// "SYSID", "IN ROLE", "ROLE", "ADMIN" or similar.
	Kind  string
	Value string // the password, the time or the number
	Null  bool   // PASSWORD NULL
	Roles []Role // for IN ROLE, ROLE and ADMIN
}

// AlterRoleStmt changes the options of a role, or the members of a group.
type AlterRoleStmt struct {
	Kind    string // "ROLE", "USER" or "GROUP"
	Role    Role
	Options []RoleOption

	Members     []Role // ALTER GROUP ... ADD USER
	DropMembers bool   // ALTER GROUP ... DROP USER
}

// AlterRoleSetStmt is ALTER ROLE {role | ALL} [IN DATABASE name] {SET | RESET} ....
type AlterRoleSetStmt struct {
	Kind     string // "ROLE" or "USER"
	Role     *Role  // nil for ALL
	Database string // "" for all databases
	Set      Stmt   // *SetStmt or *ResetStmt
}

// ReassignOwnedStmt is REASSIGN OWNED BY roles TO role.
type ReassignOwnedStmt struct {
	Roles []Role
	To    Role
}

// DropOwnedStmt is DROP OWNED BY roles.
type DropOwnedStmt struct {
	Roles   []Role
	Cascade bool
}

// CommentStmt is COMMENT ON object IS 'text'.
type CommentStmt struct {
	Object *ObjectRef
	Text   string
	Null   bool // IS NULL, which removes the comment
}

// SecurityLabelStmt is SECURITY LABEL [FOR provider] ON object IS 'label'.
type SecurityLabelStmt struct {
	Provider string
	Object   *ObjectRef
	Label    string
	Null     bool // IS NULL, which removes the label
}

// CreateDatabaseStmt is CREATE DATABASE name [options].
type CreateDatabaseStmt struct {
	Name    string
	Options []Option // the value DEFAULT is the OptionWord "DEFAULT"
}

// AlterDatabaseStmt is ALTER DATABASE name with one of its actions. The rename
// and the change of the owner are an AlterObjectStmt.
type AlterDatabaseStmt struct {
	Name             string
	Options          []Option
	Tablespace       string // SET TABLESPACE
	RefreshCollation bool   // REFRESH COLLATION VERSION
	Set              Stmt   // *SetStmt or *ResetStmt, nil when absent
}

// CreateTablespaceStmt is CREATE TABLESPACE name LOCATION 'directory'.
type CreateTablespaceStmt struct {
	Name     string
	Owner    *Role
	Location string
	Options  []Option
}

// AlterTablespaceStmt is ALTER TABLESPACE name {SET | RESET} (options).
type AlterTablespaceStmt struct {
	Name    string
	Reset   bool
	Options []Option
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

// grantStmt parses the rest of GRANT.
func (p *parser) grantStmt() Stmt {
	privileges := p.privileges()
	if p.eat("ON") {
		s := &GrantStmt{Privileges: privileges}
		p.grantTarget(s)
		p.grantees(s)
		return s
	}
	s := &GrantRoleStmt{Roles: p.privilegeRoles(privileges)}
	p.want("TO")
	s.Members = p.roles()
	if p.eat("WITH") {
		p.commas(func() {
			o := RoleGrantOption{Name: p.label()}
			o.Value = p.wantAny("OPTION", "TRUE", "FALSE") != "FALSE"
			s.Options = append(s.Options, o)
		})
	}
	s.GrantedBy = p.optRole("GRANTED BY")
	return s
}

// revokeStmt parses the rest of REVOKE.
func (p *parser) revokeStmt() Stmt {
	option := ""
	if n := p.pos; p.isWordAt(1, "option") && p.isWordAt(2, "for") {
		option = strings.ToUpper(p.text(&p.toks[n]))
		p.pos += 3
	}
	privileges := p.privileges()
	if p.eat("ON") {
		if option != "" && option != "GRANT" {
			p.fail()
		}
		s := &GrantStmt{Revoke: true, GrantOption: option != "", Privileges: privileges}
		p.grantTarget(s)
		p.grantees(s)
		return s
	}
	s := &GrantRoleStmt{Revoke: true, RevokeOption: option, Roles: p.privilegeRoles(privileges)}
	p.want("FROM")
	s.Members = p.roles()
	s.GrantedBy = p.optRole("GRANTED BY")
	s.Cascade = p.cascade()
	return s
}

// privileges parses a list of privileges. For GRANT role, it is a list of roles.
// The names keep their letter case until the caller knows which one it is.
func (p *parser) privileges() []Privilege {
	var out []Privilege
	p.commas(func() {
		var v Privilege
		switch {
		case p.eat("ALTER SYSTEM"):
			v.Name = sqlAlterSystem
		case p.at("ALL"):
			p.advance()
			p.eat("PRIVILEGES")
			v.Name = "all"
		default:
			v.Name = p.label()
		}
		v.Columns = p.optParenNames()
		out = append(out, v)
	})
	return out
}

// privilegeRoles returns the names of the privileges as roles.
func (p *parser) privilegeRoles(list []Privilege) []string {
	out := make([]string, len(list))
	for i := range list {
		if len(list[i].Columns) > 0 || list[i].Name == sqlAlterSystem {
			p.fail()
		}
		out[i] = list[i].Name
	}
	return out
}

// grantTarget parses the objects of GRANT or REVOKE.
func (p *parser) grantTarget(s *GrantStmt) {
	for i := range s.Privileges {
		name := s.Privileges[i].Name
		if name != sqlAlterSystem && !plainWord(name) {
			p.fail()
		}
		s.Privileges[i].Name = strings.ToUpper(name)
	}
	s.Kind = p.eatAny("TABLE", "SEQUENCE")
	if s.Kind != "" {
		s.Tables = p.relations()
		return
	}
	s.Kind = p.eatAny("ALL TABLES IN SCHEMA", "ALL SEQUENCES IN SCHEMA", "ALL FUNCTIONS IN SCHEMA",
		"ALL PROCEDURES IN SCHEMA", "ALL ROUTINES IN SCHEMA")
	if s.Kind != "" {
		p.commas(func() { s.Objects = append(s.Objects, p.objectOf("SCHEMA")) })
		return
	}
	s.Kind = p.eatAny("FOREIGN DATA WRAPPER", "FOREIGN SERVER", "FUNCTION", "PROCEDURE", "ROUTINE",
		"DATABASE", "DOMAIN", "LANGUAGE", "LARGE OBJECT", "PARAMETER", "SCHEMA", "TABLESPACE", "TYPE")
	if s.Kind != "" {
		p.commas(func() { s.Objects = append(s.Objects, p.objectOf(s.Kind)) })
		return
	}
	s.Kind, s.Tables = sqlTable, p.relations()
}

// grantees parses the part of GRANT or REVOKE after the objects.
func (p *parser) grantees(s *GrantStmt) {
	if s.Revoke {
		p.want("FROM")
	} else {
		p.want("TO")
	}
	p.commas(func() {
		p.eat("GROUP")
		s.Grantees = append(s.Grantees, p.role())
	})
	if !s.Revoke {
		s.GrantOption = p.eat("WITH GRANT OPTION")
	}
	s.GrantedBy = p.optRole("GRANTED BY")
	if s.Revoke {
		s.Cascade = p.cascade()
	}
}

// alterDefaultPrivileges parses the rest of ALTER DEFAULT PRIVILEGES.
func (p *parser) alterDefaultPrivileges() Stmt {
	s := &AlterDefaultPrivilegesStmt{}
	for {
		switch {
		case p.eat("IN SCHEMA"):
			s.Schemas = append(s.Schemas, p.names()...)
			continue
		case p.eatAny("FOR ROLE", "FOR USER") != "":
			s.Roles = append(s.Roles, p.roles()...)
			continue
		}
		break
	}
	g := &GrantStmt{Revoke: p.wantAny("GRANT", "REVOKE") == "REVOKE"}
	if g.Revoke {
		g.GrantOption = p.eat("GRANT OPTION FOR")
	}
	g.Privileges = p.privileges()
	for i := range g.Privileges {
		g.Privileges[i].Name = strings.ToUpper(g.Privileges[i].Name)
	}
	p.want("ON")
	g.Kind = p.wantAny("TABLES", "FUNCTIONS", "ROUTINES", "SEQUENCES", "TYPES", "SCHEMAS", "LARGE OBJECTS")
	p.grantees(g)
	s.Grant = g
	return s
}

// createRole parses the rest of CREATE ROLE, USER or GROUP.
func (p *parser) createRole(kind string) Stmt {
	s := &CreateRoleStmt{Kind: kind, Name: p.name()}
	p.eat("WITH")
	s.Options = p.roleOptions()
	return s
}

func (p *parser) roleOptions() []RoleOption {
	var out []RoleOption
	for !p.failed && !p.atStmtEnd() {
		out = append(out, p.roleOption())
	}
	return out
}

func (p *parser) roleOption() RoleOption {
	if p.eatAny("ENCRYPTED PASSWORD", "PASSWORD") != "" {
		if p.eat("NULL") {
			return RoleOption{Kind: sqlPassword, Null: true}
		}
		return RoleOption{Kind: sqlPassword, Value: p.str()}
	}
	switch kind := p.eatAny("CONNECTION LIMIT", "SYSID", "VALID UNTIL", "IN ROLE", "IN GROUP",
		"ROLE", "USER", "ADMIN"); kind {
	case "CONNECTION LIMIT", "SYSID":
		return RoleOption{Kind: kind, Value: p.number()}
	case "VALID UNTIL":
		return RoleOption{Kind: kind, Value: p.str()}
	case "IN GROUP":
		return RoleOption{Kind: "IN ROLE", Roles: p.roles()}
	case "IN ROLE", sqlRole, sqlUser, "ADMIN":
		return RoleOption{Kind: kind, Roles: p.roles()}
	}
	return RoleOption{Kind: p.wantAny(
		"SUPERUSER", "NOSUPERUSER", "CREATEDB", "NOCREATEDB", "CREATEROLE", "NOCREATEROLE",
		"INHERIT", "NOINHERIT", "LOGIN", "NOLOGIN", "REPLICATION", "NOREPLICATION",
		"BYPASSRLS", "NOBYPASSRLS")}
}

// alterRole parses the rest of ALTER ROLE, USER or GROUP.
func (p *parser) alterRole(kind string) Stmt {
	if p.eat("ALL") {
		s := &AlterRoleSetStmt{Kind: kind}
		p.alterRoleSet(s)
		return s
	}
	r := p.role()
	switch {
	case p.at("RENAME TO"):
		return p.alterObject(&ObjectRef{Kind: kind, Role: &r})
	case kind == sqlGroup:
		s := &AlterRoleStmt{Kind: kind, Role: r}
		s.DropMembers = p.wantAny("ADD USER", "DROP USER") == "DROP USER"
		s.Members = p.roles()
		return s
	case p.at("IN DATABASE"), p.at("SET"), p.at("RESET"):
		s := &AlterRoleSetStmt{Kind: kind, Role: &r}
		p.alterRoleSet(s)
		return s
	}
	p.eat("WITH")
	return &AlterRoleStmt{Kind: kind, Role: r, Options: p.roleOptions()}
}

func (p *parser) alterRoleSet(s *AlterRoleSetStmt) {
	if p.eat("IN DATABASE") {
		s.Database = p.name()
	}
	s.Set = p.setOrReset()
}

func (p *parser) reassignStmt() Stmt {
	p.want("OWNED BY")
	s := &ReassignOwnedStmt{Roles: p.roles()}
	p.want("TO")
	s.To = p.role()
	return s
}

func (p *parser) commentStmt() Stmt {
	p.want("ON")
	s := &CommentStmt{Object: p.object()}
	s.Text, s.Null = p.isText()
	return s
}

// isText parses IS {'text' | NULL}.
func (p *parser) isText() (text string, null bool) {
	p.want("IS")
	if p.eat("NULL") {
		return "", true
	}
	return p.str(), false
}

func (p *parser) securityLabelStmt() Stmt {
	p.want("LABEL")
	s := &SecurityLabelStmt{}
	if p.eat("FOR") {
		s.Provider = p.nonEmpty()
	}
	p.want("ON")
	s.Object = p.object()
	s.Label, s.Null = p.isText()
	return s
}

func (p *parser) createDatabase() Stmt {
	s := &CreateDatabaseStmt{Name: p.name()}
	p.eat("WITH")
	s.Options = p.databaseOptions()
	return s
}

// databaseOptions parses name [=] value for each option of a database.
func (p *parser) databaseOptions() []Option {
	var out []Option
	for !p.failed && !p.atStmtEnd() {
		var o Option
		if p.eat("CONNECTION LIMIT") {
			o.Name = "connection_limit"
		} else {
			o.Name = p.label()
		}
		p.eatTok(TokenEq)
		if p.eat("DEFAULT") {
			o.Value = &OptionValue{Kind: OptionWord, Text: sqlDefault}
		} else {
			o.Value = p.utilityValue()
		}
		out = append(out, o)
	}
	return out
}

func (p *parser) alterDatabase() Stmt {
	s := &AlterDatabaseStmt{Name: p.name()}
	switch {
	case p.at("RENAME TO"), p.at("OWNER TO"):
		return p.alterObject(&ObjectRef{Kind: sqlDatabase, Name: []string{s.Name}})
	case p.eat("SET TABLESPACE"):
		s.Tablespace = p.name()
	case p.eat("REFRESH COLLATION VERSION"):
		s.RefreshCollation = true
	case p.at("SET"), p.at("RESET"):
		s.Set = p.setOrReset()
	default:
		p.eat("WITH")
		s.Options = p.databaseOptions()
	}
	return s
}

func (p *parser) createTablespace() Stmt {
	s := &CreateTablespaceStmt{Name: p.name(), Owner: p.optRole("OWNER")}
	p.want("LOCATION")
	s.Location = p.str()
	s.Options = p.withOptions()
	return s
}

func (p *parser) alterTablespace() Stmt {
	name := p.name()
	if p.at("RENAME") || p.at("OWNER") {
		return p.alterObject(&ObjectRef{Kind: sqlTablespace, Name: []string{name}})
	}
	reset := p.wantAny("SET", "RESET") == "RESET"
	return &AlterTablespaceStmt{Name: name, Reset: reset, Options: p.options()}
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

func (s *GrantStmt) deparse(d *deparser) {
	d.flags(flag{s.Revoke, "REVOKE "}, flag{!s.Revoke, "GRANT "},
		flag{s.Revoke && s.GrantOption, "GRANT OPTION FOR "})
	d.list(len(s.Privileges), func(i int) {
		d.ws(s.Privileges[i].Name)
		d.optNames(s.Privileges[i].Columns)
	})
	d.ws(" ON ")
	d.ws(s.Kind)
	if len(s.Tables)+len(s.Objects) > 0 {
		d.char(' ')
	}
	d.relations(s.Tables)
	d.list(len(s.Objects), func(i int) { d.objectName(s.Objects[i]) })
	d.flags(flag{s.Revoke, sqlFromClause}, flag{!s.Revoke, sqlToClause})
	d.roles(s.Grantees)
	d.flags(flag{!s.Revoke && s.GrantOption, " WITH GRANT OPTION"})
	d.optRole(" GRANTED BY ", s.GrantedBy)
	d.cascade(s.Cascade)
}

func (s *GrantRoleStmt) deparse(d *deparser) {
	d.flags(flag{s.Revoke, "REVOKE "}, flag{!s.Revoke, "GRANT "})
	if s.RevokeOption != "" {
		d.ws(s.RevokeOption + " OPTION FOR ")
	}
	d.identList(s.Roles)
	d.flags(flag{s.Revoke, sqlFromClause}, flag{!s.Revoke, sqlToClause})
	d.roles(s.Members)
	if len(s.Options) > 0 {
		d.ws(" WITH ")
	}
	d.list(len(s.Options), func(i int) {
		o := s.Options[i]
		d.optionName(o.Name)
		d.flags(flag{o.Value, " TRUE"}, flag{!o.Value, " FALSE"})
	})
	d.optRole(" GRANTED BY ", s.GrantedBy)
	d.cascade(s.Cascade)
}

func (s *AlterDefaultPrivilegesStmt) deparse(d *deparser) {
	d.ws("ALTER DEFAULT PRIVILEGES ")
	if len(s.Roles) > 0 {
		d.ws("FOR ROLE ")
		d.roles(s.Roles)
		d.char(' ')
	}
	if len(s.Schemas) > 0 {
		d.ws("IN SCHEMA ")
		d.identList(s.Schemas)
		d.char(' ')
	}
	s.Grant.deparse(d)
}

func (s *CreateRoleStmt) deparse(d *deparser) {
	d.ws("CREATE " + s.Kind + " ")
	d.ws(quoteIdent(s.Name))
	d.roleOptions(s.Options)
}

func (d *deparser) roleOptions(list []RoleOption) {
	for i := range list {
		o := &list[i]
		d.char(' ')
		d.ws(o.Kind)
		switch {
		case o.Null:
			d.ws(" NULL")
		case len(o.Roles) > 0:
			d.char(' ')
			d.roles(o.Roles)
		case o.Kind == sqlPassword, o.Kind == "VALID UNTIL":
			d.char(' ')
			d.str(o.Value)
		case o.Value != "":
			d.char(' ')
			d.ws(o.Value)
		}
	}
}

func (s *AlterRoleStmt) deparse(d *deparser) {
	d.ws("ALTER " + s.Kind + " ")
	d.role(s.Role)
	d.roleOptions(s.Options)
	if len(s.Members) > 0 {
		d.flags(flag{s.DropMembers, " DROP USER "}, flag{!s.DropMembers, " ADD USER "})
		d.roles(s.Members)
	}
}

func (s *AlterRoleSetStmt) deparse(d *deparser) {
	d.ws("ALTER " + s.Kind)
	d.flags(flag{s.Role == nil, " ALL"})
	d.optRole(" ", s.Role)
	d.optIdent(" IN DATABASE ", s.Database)
	d.char(' ')
	d.node(s.Set)
}

func (s *ReassignOwnedStmt) deparse(d *deparser) {
	d.ws("REASSIGN OWNED BY ")
	d.roles(s.Roles)
	d.ws(sqlToClause)
	d.role(s.To)
}

func (s *DropOwnedStmt) deparse(d *deparser) {
	d.ws("DROP OWNED BY ")
	d.roles(s.Roles)
	d.cascade(s.Cascade)
}

func (s *CommentStmt) deparse(d *deparser) {
	d.ws("COMMENT ON ")
	d.object(s.Object)
	d.isText(s.Text, s.Null)
}

func (d *deparser) isText(text string, null bool) {
	d.flags(flag{null, " IS NULL"}, flag{!null, " IS " + quoteString(text)})
}

func (s *SecurityLabelStmt) deparse(d *deparser) {
	d.ws("SECURITY LABEL ")
	if s.Provider != "" {
		d.ws("FOR ")
		d.str(s.Provider)
		d.char(' ')
	}
	d.ws("ON ")
	d.object(s.Object)
	d.isText(s.Label, s.Null)
}

func (s *CreateDatabaseStmt) deparse(d *deparser) {
	d.ws("CREATE DATABASE ")
	d.ws(quoteIdent(s.Name))
	d.databaseOptions(s.Options)
}

func (d *deparser) databaseOptions(list []Option) {
	d.flags(flag{len(list) > 0, " WITH"})
	for i := range list {
		d.char(' ')
		d.optionName(list[i].Name)
		if list[i].Value != nil {
			d.ws(" = ")
			d.optionValue(list[i].Value)
		}
	}
}

func (s *AlterDatabaseStmt) deparse(d *deparser) {
	d.ws("ALTER DATABASE ")
	d.ws(quoteIdent(s.Name))
	d.databaseOptions(s.Options)
	d.optIdent(" SET TABLESPACE ", s.Tablespace)
	d.flags(flag{s.RefreshCollation, " REFRESH COLLATION VERSION"})
	if s.Set != nil {
		d.char(' ')
		d.node(s.Set)
	}
}

func (s *CreateTablespaceStmt) deparse(d *deparser) {
	d.ws("CREATE TABLESPACE ")
	d.ws(quoteIdent(s.Name))
	d.optRole(" OWNER ", s.Owner)
	d.ws(" LOCATION ")
	d.str(s.Location)
	d.options(" WITH ", s.Options)
}

func (s *AlterTablespaceStmt) deparse(d *deparser) {
	d.ws("ALTER TABLESPACE ")
	d.ws(quoteIdent(s.Name))
	d.flags(flag{s.Reset, " RESET "}, flag{!s.Reset, " SET "})
	d.options("", s.Options)
}

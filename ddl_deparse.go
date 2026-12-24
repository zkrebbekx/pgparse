package pgparse

// Deparse rendering for the DDL statements on relations.

func (s *CreateTableStmt) deparse(d *deparser) {
	d.ws("CREATE ")
	d.persistence(s.Temporary, s.Unlogged)
	d.flags(flag{s.Server != "", "FOREIGN "})
	d.ws("TABLE ")
	d.ifNotExists(s.IfNotExists)
	d.tableName(s.Table)
	d.optPath(" OF ", s.OfType)
	if s.PartitionOf != nil {
		d.ws(" PARTITION OF ")
		d.tableName(s.PartitionOf)
	}
	inline := s.OfType == nil && s.PartitionOf == nil
	if inline || len(s.Columns)+len(s.Constraints) > 0 {
		d.ws(" (")
		d.tableElements(s)
		d.char(')')
	}
	if s.Bound != nil {
		d.char(' ')
		d.partitionBound(s.Bound)
	}
	if len(s.Inherits) > 0 {
		d.ws(" INHERITS (")
		d.relations(s.Inherits)
		d.char(')')
	}
	if s.PartitionBy != nil {
		d.ws(" PARTITION BY " + quoteIdent(s.PartitionBy.Strategy) + " (")
		d.indexElems(s.PartitionBy.Keys)
		d.char(')')
	}
	d.tableStorage(tableStorage{s.AccessMethod, s.Options, s.OnCommit, s.Tablespace})
	d.optIdent(" SERVER ", s.Server)
	d.foreignOptions(s.ForeignOptions)
}

// tableElements renders the columns, the LIKE clauses and the constraints.
func (d *deparser) tableElements(s *CreateTableStmt) {
	first := true
	comma := func() {
		if !first {
			d.ws(", ")
		}
		first = false
	}
	likes := s.Likes
	for i := range len(s.Columns) + 1 {
		for len(likes) > 0 && (likes[0].After <= i || i == len(s.Columns)) {
			comma()
			d.ws("LIKE ")
			d.tableName(likes[0].Table)
			d.attributes(likes[0].Options)
			likes = likes[1:]
		}
		if i < len(s.Columns) {
			comma()
			d.columnDef(&s.Columns[i])
		}
	}
	for i := range s.Constraints {
		comma()
		d.tableConstraint(&s.Constraints[i])
	}
}

// tableStorage renders the clauses at the end of CREATE TABLE.
func (d *deparser) tableStorage(st tableStorage) {
	d.optIdent(" USING ", st.method)
	d.options(" WITH ", st.options)
	if st.onCommit != "" {
		d.ws(" ON COMMIT " + st.onCommit)
	}
	d.optIdent(" TABLESPACE ", st.tablespace)
}

func (d *deparser) partitionBound(b *PartitionBound) {
	if b.Default {
		d.ws("DEFAULT")
		return
	}
	d.ws("FOR VALUES ")
	switch {
	case b.Modulus != "":
		d.ws("WITH (modulus " + b.Modulus + ", remainder " + b.Remainder + ")")
	case len(b.In) > 0:
		d.ws("IN (")
		d.exprList(b.In)
		d.char(')')
	default:
		d.ws("FROM (")
		d.exprList(b.From)
		d.ws(") TO (")
		d.exprList(b.To)
		d.char(')')
	}
}

func (s *CreateTableAsStmt) deparse(d *deparser) {
	d.ws("CREATE ")
	d.persistence(s.Temporary, s.Unlogged)
	d.flags(flag{s.Materialized, "MATERIALIZED VIEW "}, flag{!s.Materialized, "TABLE "})
	d.ifNotExists(s.IfNotExists)
	d.tableName(s.Table)
	d.optNames(s.Columns)
	d.tableStorage(tableStorage{s.AccessMethod, s.Options, s.OnCommit, s.Tablespace})
	d.ws(" AS ")
	d.node(s.Query)
	d.flags(flag{s.NoData, " WITH NO DATA"})
}

func (d *deparser) columnDef(c *ColumnDef) {
	d.ws(quoteIdent(c.Name))
	if c.Type != "" {
		d.char(' ')
		d.ws(c.Type)
	}
	d.optNameOrDefault(" STORAGE ", c.Storage)
	d.optNameOrDefault(" COMPRESSION ", c.Compression)
	d.foreignOptions(c.ForeignOptions)
	d.collation(c.Collation)
	d.columnConstraints(c.Constraints)
}

// collation renders " COLLATE name", or nothing for an empty name.
func (d *deparser) collation(name string) {
	if name != "" {
		d.ws(" COLLATE " + name)
	}
}

// optNameOrDefault renders keyword and a name or DEFAULT, or nothing for an empty
// name.
func (d *deparser) optNameOrDefault(keyword, name string) {
	if name == sqlDefault {
		d.ws(keyword + name)
		return
	}
	d.optIdent(keyword, name)
}

func (d *deparser) columnConstraints(list []ColumnConstraint) {
	for i := range list {
		d.char(' ')
		d.columnConstraint(&list[i])
	}
}

func (d *deparser) columnConstraint(c *ColumnConstraint) {
	if c.Name != "" {
		d.ws("CONSTRAINT " + quoteIdent(c.Name) + " ")
	}
	switch c.Kind {
	case ColConstraintNotNull:
		d.ws("NOT NULL")
	case ColConstraintNull:
		d.ws("NULL")
	case ColConstraintPrimaryKey:
		d.ws("PRIMARY KEY")
	case ColConstraintUnique:
		d.ws(sqlUnique)
	case ColConstraintDefault:
		d.ws("DEFAULT ")
		d.expr(c.Default)
	case ColConstraintCheck:
		d.parenClause("CHECK ", c.Check)
	case ColConstraintReferences:
		d.ws("REFERENCES ")
		d.tableName(c.RefTable)
		d.optNames(c.RefColumns)
		d.referenceRules(&c.References)
	case ColConstraintIdentity:
		d.ws("GENERATED " + c.Generated + " AS IDENTITY")
		d.parenSequenceOptions(c.Sequence)
	case ColConstraintGenerated:
		d.ws("GENERATED " + c.Generated + " AS")
		d.parenClause(" ", c.Expression)
		d.flags(flag{c.Storage != "", " " + c.Storage})
	}
	d.nullsNotDistinct(c.NullsNotDistinct)
	d.options(" WITH ", c.IndexOptions)
	d.optIdent(" USING INDEX TABLESPACE ", c.IndexTablespace)
	d.attributes(c.Attributes)
}

// parenSequenceOptions renders the options of an identity column.
func (d *deparser) parenSequenceOptions(list []SequenceOption) {
	if len(list) == 0 {
		return
	}
	d.ws(" (")
	d.sequenceOptions("", list[:1])
	d.sequenceOptions(" ", list[1:])
	d.char(')')
}

func (d *deparser) referenceRules(r *ReferenceRules) {
	if r.Match != "" {
		d.ws(" MATCH " + r.Match)
	}
	if r.OnDelete != "" {
		d.ws(" ON DELETE " + r.OnDelete)
		d.optNames(r.OnDeleteColumns)
	}
	if r.OnUpdate != "" {
		d.ws(" ON UPDATE " + r.OnUpdate)
	}
}

func (d *deparser) tableConstraint(c *TableConstraint) {
	if c.Name != "" {
		d.ws("CONSTRAINT " + quoteIdent(c.Name) + " ")
	}
	switch c.Kind {
	case TableConstraintPrimaryKey:
		d.ws("PRIMARY KEY")
		d.keyColumns(c)
	case TableConstraintUnique:
		d.ws(sqlUnique)
		d.nullsNotDistinct(c.NullsNotDistinct)
		d.keyColumns(c)
	case TableConstraintCheck:
		d.parenClause("CHECK ", c.Check)
	case TableConstraintForeignKey:
		d.ws("FOREIGN KEY")
		d.periodColumns(c.Columns, c.Period)
		d.ws(" REFERENCES ")
		d.tableName(c.RefTable)
		if len(c.RefColumns) > 0 {
			d.periodColumns(c.RefColumns, c.RefPeriod)
		}
		d.referenceRules(&c.References)
	case TableConstraintNotNull:
		d.ws("NOT NULL ")
		d.identList(c.Columns)
	case TableConstraintExclude:
		d.exclude(c)
	}
	d.attributes(c.Attributes)
}

func (d *deparser) keyColumns(c *TableConstraint) {
	d.optIdent(" USING INDEX ", c.Index)
	if len(c.Columns) > 0 {
		d.ws(" (")
		d.identList(c.Columns)
		d.flags(flag{c.WithoutOverlaps, " WITHOUT OVERLAPS"})
		d.char(')')
	}
	d.include(c)
}

func (d *deparser) include(c *TableConstraint) {
	if len(c.Include) > 0 {
		d.ws(" INCLUDE")
		d.optNames(c.Include)
	}
	d.options(" WITH ", c.IndexOptions)
	d.optIdent(" USING INDEX TABLESPACE ", c.IndexTablespace)
}

// periodColumns renders the columns of a foreign key. The last one can have PERIOD.
func (d *deparser) periodColumns(columns []string, period bool) {
	d.ws(" (")
	d.list(len(columns), func(i int) {
		d.flags(flag{period && i == len(columns)-1, "PERIOD "})
		d.ws(quoteIdent(columns[i]))
	})
	d.char(')')
}

func (d *deparser) exclude(c *TableConstraint) {
	d.ws("EXCLUDE")
	d.optIdent(" USING ", c.Using)
	d.ws(" (")
	d.list(len(c.Exclusions), func(i int) {
		x := &c.Exclusions[i]
		d.indexElem(&x.Elem)
		d.ws(" WITH OPERATOR(")
		d.operatorPath(x.Operator)
		d.char(')')
	})
	d.char(')')
	d.include(c)
	d.parenClause(" WHERE ", c.Where)
}

func (s *CreateViewStmt) deparse(d *deparser) {
	d.create(s.OrReplace)
	d.flags(flag{s.Temporary, "TEMPORARY "}, flag{s.Recursive, "RECURSIVE "})
	d.ws("VIEW ")
	d.tableName(s.Name)
	d.optNames(s.Columns)
	d.options(" WITH ", s.Options)
	d.ws(" AS ")
	d.selectStmt(s.Select)
	d.flags(flag{s.CheckOption != "", " WITH " + s.CheckOption + " CHECK OPTION"})
}

func (s *CreateIndexStmt) deparse(d *deparser) {
	d.ws("CREATE ")
	d.flags(flag{s.Unique, "UNIQUE "})
	d.ws("INDEX ")
	d.concurrently(s.Concurrently)
	d.ifNotExists(s.IfNotExists)
	if s.Name != "" {
		d.ws(quoteIdent(s.Name))
		d.char(' ')
	}
	d.ws("ON ")
	d.relation(s.Table)
	d.optIdent(" USING ", s.Using)
	d.ws(" (")
	d.indexElems(s.Columns)
	d.char(')')
	if len(s.Include) > 0 {
		d.ws(" INCLUDE (")
		d.indexElems(s.Include)
		d.char(')')
	}
	d.nullsNotDistinct(s.NullsNotDistinct)
	d.options(" WITH ", s.Options)
	d.optIdent(" TABLESPACE ", s.Tablespace)
	d.clause(" WHERE ", s.Where)
}

func (d *deparser) indexElems(list []IndexElem) {
	d.list(len(list), func(i int) { d.indexElem(&list[i]) })
}

func (d *deparser) indexElem(e *IndexElem) {
	d.expr(e.Expr)
	if e.Class != nil {
		d.optPath(" ", e.Class.Name)
		d.options(" ", e.Class.Options)
	}
	d.flags(flag{e.Desc, " DESC"}, flag{e.NullsSet && e.NullsFirst, " NULLS FIRST"},
		flag{e.NullsSet && !e.NullsFirst, " NULLS LAST"})
}

func (s *DropStmt) deparse(d *deparser) {
	d.ws("DROP " + s.Object + " ")
	d.concurrently(s.Concurrently)
	d.ifExists(s.IfExists)
	d.relations(s.Names)
	d.list(len(s.Objects), func(i int) { d.objectName(s.Objects[i]) })
	d.cascade(s.Cascade)
	d.flags(flag{s.Force, " WITH (FORCE)"})
}

func (s *AlterTablespaceMoveStmt) deparse(d *deparser) {
	d.ws("ALTER " + s.Object + " ALL IN TABLESPACE " + quoteIdent(s.From))
	if len(s.Owners) > 0 {
		d.ws(" OWNED BY ")
		d.roles(s.Owners)
	}
	d.optIdent(" SET TABLESPACE ", s.To)
	d.flags(flag{s.NoWait, " NOWAIT"})
}

func (s *AlterTableStmt) deparse(d *deparser) {
	d.ws("ALTER ")
	d.flags(flag{s.Object == "", sqlTable})
	d.ws(s.Object)
	d.char(' ')
	d.ifExists(s.IfExists)
	d.relation(s.Table)
	d.char(' ')
	d.list(len(s.Actions), func(i int) { d.alterAction(&s.Actions[i]) })
}

func (d *deparser) alterAction(a *AlterAction) {
	switch a.Kind {
	case AlterAddColumn:
		d.ws("ADD COLUMN ")
		d.ifNotExists(a.IfNotExists)
		d.columnDef(&a.Column)
	case AlterDropColumn, AlterDropConstraint:
		d.flags(flag{a.Kind == AlterDropColumn, "DROP COLUMN "}, flag{a.Kind == AlterDropConstraint, "DROP CONSTRAINT "})
		d.ifExists(a.IfExists)
		d.ws(quoteIdent(a.Name))
		d.cascade(a.Cascade)
	case AlterAddConstraint:
		d.ws("ADD ")
		d.tableConstraint(a.Constraint)
	case AlterRenameColumn, AlterRenameConstraint, AlterRenameTable:
		d.ws("RENAME")
		d.flags(flag{a.Kind == AlterRenameColumn, " COLUMN"}, flag{a.Kind == AlterRenameConstraint, " CONSTRAINT"})
		d.optIdent(" ", a.Name)
		d.optIdent(sqlToClause, a.NewName)
	case AlterConstraintAttributes:
		d.ws("ALTER CONSTRAINT " + quoteIdent(a.Name))
		d.attributes(a.Attributes)
	case AlterOwner:
		d.optRole("OWNER TO ", a.Owner)
	case AlterInherit:
		d.ws(a.Mode + " ")
		d.tableName(a.Table)
	case AlterOfType:
		d.ws("OF " + a.Type)
	case AlterOptions:
		d.options(a.Mode+" ", a.Options)
	case AlterForeignOptions:
		d.foreignOptions(a.ForeignOptions)
	case AlterAttachPartition:
		d.ws("ATTACH PARTITION ")
		d.tableName(a.Table)
		if a.Bound != nil {
			d.char(' ')
			d.partitionBound(a.Bound)
		}
	case AlterDetachPartition:
		d.ws("DETACH PARTITION ")
		d.tableName(a.Table)
		d.flags(flag{a.Mode != "", " " + a.Mode})
	case AlterSetting:
		d.ws(a.Mode)
		d.optIdent(" ", a.Name)
	case AlterColumnType, AlterColumnSetDefault, AlterColumnDropDefault, AlterColumnSetNotNull,
		AlterColumnDropNotNull, AlterColumnSetExpression, AlterColumnDropExpression,
		AlterColumnSetStatistics, AlterColumnSetStorage, AlterColumnSetCompression,
		AlterColumnOptions, AlterColumnForeignOptions, AlterColumnAddIdentity,
		AlterColumnSetIdentity, AlterColumnDropIdentity:
		d.ws("ALTER COLUMN " + a.ColumnNumber)
		d.optIdent("", a.Name)
		d.char(' ')
		d.alterColumn(a)
	}
}

// alterColumn renders an action of ALTER COLUMN after the name of the column.
func (d *deparser) alterColumn(a *AlterAction) {
	switch a.Kind {
	case AlterColumnType:
		d.ws("TYPE " + a.Type)
		d.collation(a.Collation)
		d.clause(" USING ", a.Expression)
	case AlterColumnSetDefault:
		d.clause("SET DEFAULT ", a.Default)
	case AlterColumnDropDefault:
		d.ws("DROP DEFAULT")
	case AlterColumnSetNotNull:
		d.ws("SET NOT NULL")
	case AlterColumnDropNotNull:
		d.ws("DROP NOT NULL")
	case AlterColumnSetExpression:
		d.parenClause("SET EXPRESSION AS ", a.Expression)
	case AlterColumnDropExpression:
		d.ws("DROP EXPRESSION")
		d.optIfExists(a.IfExists)
	case AlterColumnDropIdentity:
		d.ws("DROP IDENTITY")
		d.optIfExists(a.IfExists)
	case AlterColumnSetStatistics:
		d.ws("SET STATISTICS " + a.Value)
	case AlterColumnSetStorage:
		d.optNameOrDefault("SET STORAGE ", a.Value)
	case AlterColumnSetCompression:
		d.optNameOrDefault("SET COMPRESSION ", a.Value)
	case AlterColumnOptions:
		d.options(a.Mode+" ", a.Options)
	case AlterColumnForeignOptions:
		d.foreignOptions(a.ForeignOptions)
	case AlterColumnAddIdentity:
		d.ws("ADD GENERATED " + a.Mode + " AS IDENTITY")
		d.parenSequenceOptions(a.Sequence)
	case AlterColumnSetIdentity:
		for i := range a.Sequence {
			d.flags(flag{i > 0, " "}, flag{a.Sequence[i].Kind != "RESTART", "SET "})
			d.sequenceOptions("", a.Sequence[i:i+1])
		}
	case AlterAddColumn, AlterDropColumn, AlterAddConstraint, AlterDropConstraint, AlterRenameColumn,
		AlterRenameTable, AlterRenameConstraint, AlterConstraintAttributes, AlterOwner, AlterInherit,
		AlterOfType, AlterOptions, AlterForeignOptions, AlterAttachPartition, AlterDetachPartition,
		AlterSetting:
		// alterAction renders these.
	}
}

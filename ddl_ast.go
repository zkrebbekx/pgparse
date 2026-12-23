package pgparse

// This file defines the AST for the DDL statements on relations: CREATE TABLE,
// VIEW and INDEX, ALTER TABLE, and DROP. The other DDL statements are next to
// their parsers.

// CreateTableStmt is CREATE [FOREIGN] TABLE name (...).
type CreateTableStmt struct {
	Table       *TableName
	Temporary   bool
	IfNotExists bool
	Columns     []ColumnDef
	Constraints []TableConstraint // table-level constraints

	Unlogged     bool
	Likes        []TableLike      // LIKE table, copies of other tables
	OfType       []string         // CREATE TABLE name OF type
	PartitionOf  *TableName       // the parent of a partition
	Bound        *PartitionBound  // the values of a partition
	Inherits     []*TableName     // INHERITS (...)
	PartitionBy  *PartitionScheme // PARTITION BY ...
	AccessMethod string           // USING method
	Options      []Option         // WITH (...)
	OnCommit     string           // "DROP", "DELETE ROWS", "PRESERVE ROWS" or ""
	Tablespace   string

	Server         string // the server of a foreign table, else ""
	ForeignOptions []ForeignOption
}

// TableLike is LIKE table [INCLUDING ... | EXCLUDING ...] in CREATE TABLE.
type TableLike struct {
	Table   *TableName
	Options []string // "INCLUDING ALL", "EXCLUDING INDEXES", ...
	After   int      // the number of Columns in front of this clause
}

// PartitionScheme is PARTITION BY strategy (keys).
type PartitionScheme struct {
	Strategy string // "range", "list" or "hash"
	Keys     []IndexElem
}

// PartitionBound holds the values that belong to a partition. All the lists are
// empty for DEFAULT.
type PartitionBound struct {
	Default   bool
	In        []Expr // FOR VALUES IN (...)
	From      []Expr // FOR VALUES FROM (...) TO (...)
	To        []Expr
	Modulus   string // FOR VALUES WITH (modulus m, remainder r)
	Remainder string
}

// CreateTableAsStmt is CREATE TABLE ... AS or CREATE MATERIALIZED VIEW.
type CreateTableAsStmt struct {
	Materialized bool // CREATE MATERIALIZED VIEW
	Table        *TableName
	Temporary    bool
	Unlogged     bool
	IfNotExists  bool
	Columns      []string
	AccessMethod string
	Options      []Option
	OnCommit     string // as in CreateTableStmt
	Tablespace   string
	Query        Stmt // *SelectStmt or *ExecuteStmt
	NoData       bool // WITH NO DATA
}

// ColumnDef is one column in a CREATE TABLE / ADD COLUMN.
type ColumnDef struct {
	Name        string
	Type        string // "" for a column of a typed table or a partition
	Constraints []ColumnConstraint

	Collation      string // the collation as written, or ""
	Storage        string // STORAGE, or ""
	Compression    string // COMPRESSION, or ""
	ForeignOptions []ForeignOption
}

// ColumnConstraintKind enumerates per-column constraints.
type ColumnConstraintKind uint8

// The column constraint kinds.
const (
	ColConstraintNotNull ColumnConstraintKind = iota
	ColConstraintNull
	ColConstraintPrimaryKey
	ColConstraintUnique
	ColConstraintDefault
	ColConstraintCheck
	ColConstraintReferences
	ColConstraintIdentity  // GENERATED ... AS IDENTITY
	ColConstraintGenerated // GENERATED ... AS (expression)
)

// ColumnConstraint is a single inline column constraint.
type ColumnConstraint struct {
	Kind       ColumnConstraintKind
	Name       string     // CONSTRAINT name, "" when unnamed
	Default    Expr       // ColConstraintDefault
	Check      Expr       // ColConstraintCheck
	RefTable   *TableName // ColConstraintReferences
	RefColumns []string   // referenced columns

	Generated        string           // "ALWAYS" or "BY DEFAULT"
	Expression       Expr             // ColConstraintGenerated
	Storage          string           // "STORED", "VIRTUAL" or "" of ColConstraintGenerated
	Sequence         []SequenceOption // ColConstraintIdentity
	References       ReferenceRules   // ColConstraintReferences
	NullsNotDistinct bool             // UNIQUE NULLS NOT DISTINCT
	IndexOptions     []Option         // WITH (...) of PRIMARY KEY and UNIQUE
	IndexTablespace  string           // USING INDEX TABLESPACE

	// Attributes holds "DEFERRABLE", "INITIALLY DEFERRED", "NO INHERIT", "NOT
	// ENFORCED" and similar.
	Attributes []string
}

// ReferenceRules holds the rules of a foreign key.
type ReferenceRules struct {
	Match           string   // "FULL", "PARTIAL", "SIMPLE" or ""
	OnDelete        string   // "CASCADE", "SET NULL", "NO ACTION", ..., or ""
	OnDeleteColumns []string // the columns of SET NULL and SET DEFAULT
	OnUpdate        string   // as OnDelete
}

// TableConstraintKind enumerates table-level constraints.
type TableConstraintKind uint8

// The table constraint kinds.
const (
	TableConstraintPrimaryKey TableConstraintKind = iota
	TableConstraintUnique
	TableConstraintForeignKey
	TableConstraintCheck
	TableConstraintNotNull // NOT NULL column
	TableConstraintExclude // EXCLUDE (...)
)

// TableConstraint is a table-level constraint (PRIMARY KEY, UNIQUE, FOREIGN
// KEY, CHECK, EXCLUDE, NOT NULL).
type TableConstraint struct {
	Kind       TableConstraintKind
	Name       string     // CONSTRAINT name, "" when unnamed
	Columns    []string   // local columns for PK/UNIQUE/FK
	Check      Expr       // TableConstraintCheck
	RefTable   *TableName // foreign key target
	RefColumns []string   // foreign key referenced columns

	References       ReferenceRules // foreign key rules
	Period           bool           // the last of Columns has PERIOD, in a foreign key
	RefPeriod        bool           // the last of RefColumns has PERIOD
	WithoutOverlaps  bool           // the last column of a key has WITHOUT OVERLAPS
	NullsNotDistinct bool           // UNIQUE NULLS NOT DISTINCT
	Include          []string       // INCLUDE (columns)
	IndexOptions     []Option       // WITH (...)
	IndexTablespace  string         // USING INDEX TABLESPACE
	Index            string         // USING INDEX name, for a key on an existing index
	Using            string         // the index method of EXCLUDE
	Exclusions       []Exclusion    // the elements of EXCLUDE
	Where            Expr           // the predicate of EXCLUDE
	Attributes       []string       // as in ColumnConstraint, and "NOT VALID"
}

// Exclusion is element WITH operator in EXCLUDE.
type Exclusion struct {
	Elem     IndexElem
	Operator []string // the last part is the operator
}

// CreateViewStmt is CREATE [OR REPLACE] [TEMP] VIEW name [(cols)] AS select.
type CreateViewStmt struct {
	Name      *TableName
	OrReplace bool
	Temporary bool
	Columns   []string
	Select    *SelectStmt

	Recursive   bool     // CREATE RECURSIVE VIEW
	Options     []Option // WITH (...)
	CheckOption string   // "CASCADED" or "LOCAL" of WITH CHECK OPTION, or ""
}

// CreateIndexStmt is CREATE [UNIQUE] INDEX [name] ON table [USING m] (cols)
// [WHERE predicate].
type CreateIndexStmt struct {
	Name        string
	Unique      bool
	IfNotExists bool
	Table       *TableName
	Using       string // access method (btree, gin, ...)
	Columns     []IndexElem
	Where       Expr // partial-index predicate

	Concurrently bool // CREATE INDEX CONCURRENTLY

	Include          []IndexElem // INCLUDE (...)
	NullsNotDistinct bool        // NULLS NOT DISTINCT
	Options          []Option    // WITH (...)
	Tablespace       string
}

// IndexElem is one indexed column or expression.
type IndexElem struct {
	Expr Expr
	Desc bool

	NullsFirst bool
	NullsSet   bool // whether NULLS FIRST or NULLS LAST was explicit
	Class      *IndexClass
}

// IndexClass is the operator class of an indexed column, with its parameters.
type IndexClass struct {
	Name    []string
	Options []Option
}

// DropStmt is DROP object [IF EXISTS] name[, ...] [CASCADE|RESTRICT].
type DropStmt struct {
	Object   string // "TABLE", "VIEW", "INDEX", "FUNCTION", "SCHEMA", ...
	IfExists bool
	Names    []*TableName // the tables, views, indexes or sequences
	Cascade  bool

	Objects      []*ObjectRef // the objects of every other type
	Concurrently bool         // DROP INDEX CONCURRENTLY
	Force        bool         // DROP DATABASE ... WITH (FORCE)
}

// AlterTableStmt is ALTER TABLE [IF EXISTS] name action[, ...]. It is also ALTER
// for the other relations.
type AlterTableStmt struct {
	Table    *TableName
	IfExists bool
	Actions  []AlterAction

	// Object is "INDEX", "VIEW", "MATERIALIZED VIEW", "SEQUENCE" or "FOREIGN TABLE",
	// or "" for a table.
	Object string
}

// AlterTablespaceMoveStmt is ALTER TABLE ALL IN TABLESPACE name SET TABLESPACE
// target, for tables, indexes or materialized views.
type AlterTablespaceMoveStmt struct {
	Object string // "TABLE", "INDEX" or "MATERIALIZED VIEW"
	From   string
	Owners []Role // OWNED BY
	To     string
	NoWait bool
}

// AlterActionKind enumerates ALTER TABLE actions.
type AlterActionKind uint8

// The ALTER TABLE action kinds.
const (
	AlterAddColumn AlterActionKind = iota
	AlterDropColumn
	AlterAddConstraint
	AlterDropConstraint
	AlterColumnType
	AlterColumnSetDefault
	AlterColumnDropDefault
	AlterColumnSetNotNull
	AlterColumnDropNotNull
	AlterRenameColumn
	AlterRenameTable
	AlterRenameConstraint
	AlterColumnSetExpression  // SET EXPRESSION AS (Expression)
	AlterColumnDropExpression // DROP EXPRESSION
	AlterColumnSetStatistics  // SET STATISTICS Value
	AlterColumnSetStorage     // SET STORAGE Value
	AlterColumnSetCompression // SET COMPRESSION Value
	AlterColumnOptions        // Mode ("SET" or "RESET") (Options)
	AlterColumnForeignOptions // OPTIONS (ForeignOptions)
	AlterColumnAddIdentity    // ADD GENERATED Mode AS IDENTITY (Sequence)
	AlterColumnSetIdentity    // SET GENERATED, SET and RESTART, in Sequence
	AlterColumnDropIdentity   // DROP IDENTITY
	AlterConstraintAttributes // ALTER CONSTRAINT Name Attributes
	AlterOwner                // OWNER TO Owner
	AlterInherit              // Mode ("INHERIT" or "NO INHERIT") Table
	AlterOfType               // OF Type
	AlterOptions              // Mode ("SET" or "RESET") (Options)
	AlterForeignOptions       // OPTIONS (ForeignOptions)
	AlterAttachPartition      // ATTACH PARTITION Table Bound
	AlterDetachPartition      // DETACH PARTITION Table Mode ("CONCURRENTLY", "FINALIZE" or "")

	// AlterSetting is every other action. Mode holds its words, and Name the name
	// after them: "ENABLE ROW LEVEL SECURITY", "SET LOGGED", "SET SCHEMA" name,
	// "VALIDATE CONSTRAINT" name, "DISABLE TRIGGER" name, "DISABLE TRIGGER ALL",
	// "CLUSTER ON" name, "REPLICA IDENTITY USING INDEX" name.
	AlterSetting
)

// AlterAction is a single ALTER TABLE action.
type AlterAction struct {
	Kind       AlterActionKind
	Column     ColumnDef        // AddColumn
	Name       string           // target column / constraint / new name
	NewName    string           // rename target
	Constraint *TableConstraint // AddConstraint
	Type       string           // AlterColumnType
	Default    Expr             // AlterColumnSetDefault
	Cascade    bool

	IfExists       bool // DROP ... IF EXISTS
	IfNotExists    bool // ADD COLUMN IF NOT EXISTS
	Mode           string
	Value          string
	ColumnNumber   string // the number of an index column that has no name
	Collation      string // AlterColumnType
	Expression     Expr   // AlterColumnSetExpression, and USING of AlterColumnType
	Options        []Option
	ForeignOptions []ForeignOption
	Sequence       []SequenceOption
	Attributes     []string
	Owner          *Role
	Table          *TableName // the parent or the partition
	Bound          *PartitionBound
}

// RawStmt is a statement that pgparse recognises by its first word, but that does
// not match the grammar it knows. Its extent is validated (balanced delimiters,
// proper termination), and the text is preserved.
type RawStmt struct {
	keyword string // leading keyword, upper-cased (e.g. "ANALYZE", "SET")
	SQL     string // verbatim statement text
}

func (*RawStmt) node()         {}
func (*RawStmt) stmt()         {}
func (*CreateTableStmt) node() {}
func (*CreateViewStmt) node()  {}
func (*CreateIndexStmt) node() {}
func (*DropStmt) node()        {}
func (*AlterTableStmt) node()  {}
func (*CreateTableStmt) stmt() {}
func (*CreateViewStmt) stmt()  {}
func (*CreateIndexStmt) stmt() {}
func (*DropStmt) stmt()        {}
func (*AlterTableStmt) stmt()  {}

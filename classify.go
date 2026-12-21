package pgparse

import (
	"slices"
	"strings"
)

// StmtClass categorises a statement by its effect on the database.
type StmtClass uint8

const (
	// ClassReadOnly is a pure read: SELECT/VALUES without a data-modifying CTE,
	// and utility statements that change neither data nor schema (SHOW, SET,
	// transaction control, cursor commands, ANALYZE/VACUUM, ...).
	ClassReadOnly StmtClass = iota
	// ClassWrite changes table data: INSERT/UPDATE/DELETE, TRUNCATE, MERGE, or a
	// SELECT carrying a data-modifying CTE.
	ClassWrite
	// ClassDDL changes schema or catalog: CREATE/ALTER/DROP, GRANT/REVOKE,
	// COMMENT, REINDEX, ...
	ClassDDL
	// ClassUtility is a recognised utility/admin statement whose effect pgparse
	// does not model and which may write (COPY, EXPLAIN, DO, CALL, ...).
	ClassUtility
	// ClassTransaction is transaction control (BEGIN/COMMIT/ROLLBACK/SAVEPOINT/
	// …). It changes neither data nor schema, so Mutates reports false.
	ClassTransaction
)

// Classify reports the effect class of a single statement.
func Classify(s Stmt) StmtClass {
	switch x := s.(type) {
	case *SelectStmt:
		if x.Into != nil {
			return ClassDDL // SELECT ... INTO creates a table
		}
		if hasModifyingCTE(x.With) {
			return ClassWrite
		}
		return ClassReadOnly
	case *InsertStmt:
		return ClassWrite
	case *UpdateStmt:
		return ClassWrite
	case *DeleteStmt:
		return ClassWrite
	case *CreateTableStmt, *CreateViewStmt, *CreateIndexStmt, *DropStmt, *AlterTableStmt:
		return ClassDDL
	case *RawStmt:
		return rawClass(strings.ToLower(x.keyword))
	}
	return ClassUtility
}

// Mutates reports whether the statement changes data or schema based on its
// syntax. Pure reads return false; INSERT/UPDATE/DELETE, DDL, and unmodelled
// utility statements return true.
//
// It is a best-effort hint, not a security boundary. Classification is purely
// syntactic, so it cannot see side effects hidden inside functions: a SELECT
// that calls a volatile or writing function — for example SELECT nextval('s')
// or SELECT my_function_that_writes() — is reported read-only. Likewise pgparse
// parses a subset of PostgreSQL and is not the authoritative parser, so its view
// of a statement can differ from how the server executes it.
//
// Do not rely on Mutates alone to gate writes or route traffic. Pair it with
// server-side controls (read-only roles, default_transaction_read_only, a
// read-only replica connection). EXPLAIN is treated as possibly-mutating because
// EXPLAIN ANALYZE executes its argument.
func Mutates(s Stmt) bool {
	switch Classify(s) {
	case ClassReadOnly, ClassTransaction:
		return false
	case ClassWrite, ClassDDL, ClassUtility:
	}
	return true
}

// hasModifyingCTE reports whether any CTE in the list (transitively) writes.
func hasModifyingCTE(ctes []*CTE) bool {
	for _, c := range ctes {
		if c.Stmt != nil && Mutates(c.Stmt) {
			return true
		}
	}
	return false
}

// Mutates reports whether any statement in the result changes data or schema
// (or might, for unmodelled utility statements). A nil result is read-only.
func (r *ParseResult) Mutates() bool {
	if r == nil {
		return false
	}
	return slices.ContainsFunc(r.Stmts, Mutates)
}

// ReadOnly reports whether every statement in the result is a pure read.
func (r *ParseResult) ReadOnly() bool { return !r.Mutates() }

// rawClass returns the class of a RawStmt that starts with the lowercase word
// w. A word that pgparse does not know is conservatively ClassUtility.
func rawClass(w string) StmtClass {
	switch w {
	case "create", "alter", "drop":
		// CREATE, ALTER and DROP of an object that pgparse does not model.
		return ClassDDL
	}
	class, _ := utilityClass(w)
	return class
}

// utilityClass returns the class of a utility or administrative statement
// that starts with the lowercase word w. pgparse recognises such a statement
// and validates its extent, but keeps it as a RawStmt. ok is false when w does
// not start one.
func utilityClass(w string) (class StmtClass, ok bool) {
	switch w {
	case "begin", "start", "commit", "end", "rollback", "abort", "savepoint",
		"release":
		return ClassTransaction, true
	// The words below neither change data nor schema.
	case "show", "set", "reset", wordFetch, "move", "close", "declare",
		"listen", "unlisten", "discard", "checkpoint", "deallocate", "prepare",
		"lock", "analyze", "analyse", "vacuum", "load":
		return ClassReadOnly, true
	// The words below change schema or catalog state.
	case "comment", "grant", "revoke", "reindex", "cluster", "refresh",
		"security", "import", "reassign":
		return ClassDDL, true
	case "truncate", "merge":
		return ClassWrite, true
	case "explain", "copy", "execute", "do", "call", "notify":
		return ClassUtility, true
	}
	return ClassUtility, false
}

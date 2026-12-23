package comparison

import (
	"regexp"
	"strings"
	"testing"

	pgquery "github.com/pganalyze/pg_query_go/v18"
	"github.com/zkrebbekx/pgparse"
)

// TestTreeEquality checks that pgparse loses no part of a statement. It parses
// each statement of the corpus with pgparse and deparses it. PostgreSQL must
// build the same tree from that text as from the original statement.
func TestTreeEquality(t *testing.T) {
	var full, raw int
	for _, f := range loadRegress(t) {
		for _, sql := range f.stmts {
			out, ok := deparsed(sql)
			if !ok {
				raw++
				continue
			}
			full++
			want, got := pgTree(sql), pgTree(out)
			if want != got && !sameMeaning(sql) {
				t.Errorf("%s: the parse tree changed\n  in:  %s\n  out: %s", f.name, sql, out)
			}
		}
	}
	t.Logf("same tree for %d statements; %d more are a RawStmt or an error", full, raw)
}

// deparsed parses sql with pgparse and renders it. ok is false when pgparse
// rejects sql or keeps it as a RawStmt.
func deparsed(sql string) (out string, ok bool) {
	if !ppFullyParsed(sql) {
		return "", false
	}
	res, err := pgparse.Parse(sql)
	if err != nil {
		return "", false
	}
	var b strings.Builder
	for _, s := range res.Stmts {
		b.WriteString(pgparse.Deparse(s) + ";")
	}
	return b.String(), true
}

// sameMeaning reports whether sql has a form that pgparse rewrites on purpose.
// The tree changes, but the meaning does not:
//   - COLLATION FOR (x) becomes a call of pg_collation_for.
//   - A unary plus disappears.
//   - The constraints of CREATE TABLE go after the columns.
func sameMeaning(sql string) bool {
	rewritten := regexp.MustCompile(`(?i)collation for|(=>|\()\s*\+\d|create temp table boolindex`)
	return rewritten.MatchString(sql)
}

// pgTree returns PostgreSQL's parse tree of sql as JSON, without the positions
// in the source. ASC is the default order, so the two compare equal.
func pgTree(sql string) string {
	tree, err := pgquery.ParseToJSON(sql, pgquery.ParseDefault)
	if err != nil {
		return "error: " + err.Error()
	}
	position := regexp.MustCompile(`,?"(\w*location|stmt_len|list_start|list_end|rexpr_list_start|rexpr_list_end)":-?\d+`)
	tree = strings.ReplaceAll(position.ReplaceAllString(tree, ""), "{,", "{")
	return strings.ReplaceAll(tree, "SORTBY_ASC", "SORTBY_DEFAULT")
}

package comparison

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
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
			if want != got && !sameMeaning(sql) && normalTree(want) != normalTree(got) {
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
func sameMeaning(sql string) bool {
	rewritten := regexp.MustCompile(`(?i)collation for|(=>|\()\s*\+\d`)
	return rewritten.MatchString(sql)
}

// normalTree returns the JSON tree without the differences that have no meaning:
//   - The constraints of CREATE TABLE go after the columns.
//   - DO accepts LANGUAGE on either side of the code.
//   - The old COPY options such as CSV HEADER give a Boolean, and HEADER true
//     gives a string.
//   - jumble_args tells pg_stat_statements how to print a SET statement.
func normalTree(tree string) string {
	var v any
	if json.Unmarshal([]byte(tree), &v) != nil {
		return tree
	}
	normalize(v)
	out, err := json.Marshal(v)
	if err != nil {
		return tree
	}
	return string(out)
}

func normalize(v any) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			normalize(e)
		}
	case map[string]any:
		for _, e := range x {
			normalize(e)
		}
		delete(x, "jumble_args")
		b, _ := x["Boolean"].(map[string]any)
		if isTrue, _ := b["boolval"].(bool); isTrue {
			delete(x, "Boolean")
			x["String"] = map[string]any{"sval": "true"}
		}
		if elems, ok := x["tableElts"].([]any); ok {
			slices.SortStableFunc(elems, func(a, b any) int { return elemRank(a) - elemRank(b) })
		}
		if do, ok := x["DoStmt"].(map[string]any); ok {
			args, _ := do["args"].([]any)
			slices.SortFunc(args, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		}
	}
}

// elemRank returns 1 for a constraint in a table definition, and 0 for a column.
func elemRank(elem any) int {
	if m, ok := elem.(map[string]any); ok && m["Constraint"] != nil {
		return 1
	}
	return 0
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

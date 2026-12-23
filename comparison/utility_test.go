package comparison

import (
	"os"
	"strings"
	"testing"
)

// TestUtilityGrammar checks the statements of testdata/utility.sql, which has at
// least one statement for each form in PostgreSQL's grammar for DDL and utility
// statements. pgparse must build a full tree for each of them, and lose nothing.
func TestUtilityGrammar(t *testing.T) {
	raw, err := os.ReadFile("../testdata/utility.sql")
	if err != nil {
		t.Fatal(err)
	}
	for sql := range strings.Lines(string(raw)) {
		sql = strings.TrimSpace(sql)
		want := pgTree(sql)
		if strings.HasPrefix(want, "error: ") {
			t.Errorf("PostgreSQL rejects the statement: %s\n  %s", want, sql)
			continue
		}
		out, ok := deparsed(sql)
		if !ok {
			t.Errorf("no full tree: %s", sql)
			continue
		}
		if got := pgTree(out); want != got && !sameMeaning(sql) && normalTree(want) != normalTree(got) {
			t.Errorf("the parse tree changed\n  in:  %s\n  out: %s", sql, out)
		}
	}
}

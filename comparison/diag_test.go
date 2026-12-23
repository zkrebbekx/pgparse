package comparison

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zkrebbekx/pgparse"
)

// TestRegressFailures buckets the statements that pg_query_go accepts but
// pgparse rejects, by a normalised error reason, to prioritise grammar work.
func TestRegressFailures(t *testing.T) {
	offset := regexp.MustCompile(`offset \d+|line \d+, column \d+`)
	near := regexp.MustCompile(` near .*$`)
	reason := map[string]int{}
	sample := map[string]string{}
	var fails int
	for _, file := range loadRegress(t) {
		for _, s := range file.stmts {
			_, err := pgparse.Parse(s)
			if err == nil {
				continue
			}
			fails++
			key := offset.ReplaceAllString(near.ReplaceAllString(err.Error(), ""), "N")
			reason[key]++
			if sample[key] == "" {
				sample[key] = strings.Join(strings.Fields(s[:min(len(s), 90)]), " ")
			}
		}
	}
	type kv struct {
		k string
		n int
	}
	var list []kv
	for k, n := range reason {
		list = append(list, kv{k, n})
	}
	slices.SortFunc(list, func(a, b kv) int { return cmp.Compare(b.n, a.n) })
	t.Logf("total failing statements: %d", fails)
	for i, e := range list {
		if i >= 30 {
			break
		}
		t.Logf("%4d  %s\n        e.g. %s", e.n, e.k, sample[e.k])
	}
	fmt.Printf("regress failures bucketed: %d total\n", fails)
}

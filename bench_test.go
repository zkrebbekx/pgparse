package pgparse

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// benchQueries returns representative queries spanning simple to complex,
// used by the benchmarks.
func benchQueries() map[string]string {
	return map[string]string{
		"simple": `SELECT id, name FROM users WHERE id = $1`,

		"join": `SELECT u.id, u.name, o.total
	         FROM users u
	         JOIN orders o ON o.user_id = u.id
	         LEFT JOIN payments p ON p.order_id = o.id
	         WHERE u.active = true AND o.total > 100
	         ORDER BY o.total DESC
	         LIMIT 50`,

		"cte_window": `WITH ranked AS (
	         SELECT dept_id, employee_id, salary,
	                row_number() OVER (PARTITION BY dept_id ORDER BY salary DESC) AS rn
	         FROM employees
	       )
	       SELECT dept_id, employee_id, salary
	       FROM ranked
	       WHERE rn <= 3
	       ORDER BY dept_id, salary DESC`,

		"expr_heavy": `SELECT
	         CASE WHEN a > 0 THEN 'p' WHEN a < 0 THEN 'n' ELSE 'z' END,
	         (b + c) * d / 2 ::numeric(10,2),
	         coalesce(x, y, z),
	         a IN (1,2,3,4,5) AND b BETWEEN 10 AND 20 AND c LIKE 'foo%'
	       FROM t
	       WHERE id IS NOT NULL`,

		"insert": `INSERT INTO events (id, name, payload, created_at)
	       VALUES ($1, $2, $3, now()), ($4, $5, $6, now())
	       ON CONFLICT (id) DO UPDATE SET payload = excluded.payload
	       RETURNING id`,
	}
}

func BenchmarkParse(b *testing.B) {
	for name, q := range benchQueries() {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(q)))
			for i := 0; i < b.N; i++ {
				if _, err := Parse(q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkTokenize(b *testing.B) {
	q := benchQueries()["join"]
	b.ReportAllocs()
	b.SetBytes(int64(len(q)))
	for i := 0; i < b.N; i++ {
		if _, err := Tokenize(q); err != nil {
			b.Fatal(err)
		}
	}
}

// tpchStmts returns the TPC-H queries and their parse trees.
func tpchStmts(b *testing.B) ([]string, []Stmt) {
	b.Helper()
	files, err := filepath.Glob("testdata/tpch/*.sql")
	if err != nil || len(files) == 0 {
		b.Fatalf("no TPC-H corpus: %v", err)
	}
	var queries []string
	var stmts []Stmt
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			b.Fatal(err)
		}
		res, err := Parse(string(raw))
		if err != nil {
			b.Fatal(err)
		}
		queries = append(queries, string(raw))
		stmts = append(stmts, res.Stmts...)
	}
	return queries, stmts
}

// The TPC-H benchmarks do the work for all 22 queries in each iteration.

func BenchmarkTPCHParse(b *testing.B) {
	queries, _ := tpchStmts(b)
	b.ReportAllocs()
	for b.Loop() {
		for _, q := range queries {
			if _, err := Parse(q); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkTPCHDeparse(b *testing.B) {
	_, stmts := tpchStmts(b)
	b.ReportAllocs()
	for b.Loop() {
		for _, s := range stmts {
			Deparse(s)
		}
	}
}

func BenchmarkTPCHWalk(b *testing.B) {
	_, stmts := tpchStmts(b)
	b.ReportAllocs()
	for b.Loop() {
		for _, s := range stmts {
			Walk(s, func(Node) bool { return true })
		}
	}
}

// BenchmarkScript parses a long script of DDL that becomes RawStmt. The time for
// each statement must not depend on the length of the script.
func BenchmarkScript(b *testing.B) {
	const pair = "ALTER TABLE public.accounts OWNER TO admin;\nCREATE TABLE p (id int) PARTITION BY RANGE (id);\n"
	for _, n := range []int{100, 10000} {
		sql := strings.Repeat(pair, n/2)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Parse(sql); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

package comparison

import (
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"

	pgquery "github.com/pganalyze/pg_query_go/v18"
)

// corpusFile is a file of the regression corpus with its valid statements: those
// that pg_query_go, the real PostgreSQL parser, accepts. This filter removes psql
// meta-commands and the statements that the suite expects to fail.
type corpusFile struct {
	name  string
	stmts []string
}

// loadRegress reads the *.sql files in testdata/regress, or in the directory
// tree that PG_CORPUS names. "make fullcorpus" sets it to the PostgreSQL source.
func loadRegress(tb testing.TB) []corpusFile {
	tb.Helper()
	root := os.Getenv("PG_CORPUS")
	if root == "" {
		root = "testdata/regress"
	}
	corpus := os.DirFS(root)
	var files []corpusFile
	err := fs.WalkDir(corpus, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".sql" {
			return err
		}
		raw, err := fs.ReadFile(corpus, name)
		if err != nil {
			return err
		}
		f := corpusFile{name: path.Base(name)}
		for _, s := range splitSQL(string(raw)) {
			s = strings.TrimSpace(s)
			if s != "" && s[0] != '\\' && safeParse(pgParse, s) {
				f.stmts = append(f.stmts, s)
			}
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	return files
}

// splitSQL splits a script into statements. The scanner rejects some whole
// files, because of one invalid token. It then splits each part that ends with a
// semicolon at the end of a line, and drops only the part that it rejects.
func splitSQL(script string) []string {
	stmts, err := pgquery.SplitWithScanner(script, true)
	if err == nil {
		return stmts
	}
	stmts = nil
	for part := range strings.SplitSeq(script, ";\n") {
		s, err := pgquery.SplitWithScanner(part, true)
		if err == nil {
			stmts = append(stmts, s...)
		}
	}
	return stmts
}

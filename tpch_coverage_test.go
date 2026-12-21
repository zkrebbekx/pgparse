package pgparse

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// loadTPCH returns the sanitized TPC-H corpus keyed by file name.
func loadTPCH(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("testdata/tpch/*.sql")
	if err != nil || len(files) == 0 {
		t.Skipf("no TPC-H corpus: %v", err)
	}
	slices.Sort(files)
	out := make(map[string]string, len(files))
	for _, f := range files {
		b, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = string(b)
	}
	return out
}

func TestTPCHCoverage(t *testing.T) {
	corpus := loadTPCH(t)
	Convey("Given the 22 TPC-H queries", t, func() {
		Convey("When each query is parsed", func() {
			var failed []string
			for _, name := range sortedKeys(corpus) {
				if _, err := Parse(corpus[name]); err != nil {
					failed = append(failed, name+": "+err.Error())
				}
			}
			Convey("Then every query parses", func() {
				So(len(corpus), ShouldEqual, 22)
				So(failed, ShouldBeEmpty)
			})
		})
	})
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

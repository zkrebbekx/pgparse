// Package probe holds the shared corpus-loading, workload, and memory-reporting
// logic for the memprobe commands. The cgo (pg_query_go) and WebAssembly
// (go-pgquery) engines bundle conflicting libpg_query symbols, so each lives in
// its own binary; both call Run.
package probe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrNoCorpus reports a corpus directory with no .sql files.
var ErrNoCorpus = errors.New("no corpus")

// Config describes one measurement.
type Config struct {
	// Engine names the parser in the report line.
	Engine string
	// Parse parses one statement with the engine.
	Parse func(string) (any, error)
	// Conc is the number of concurrent workers; 1 or less runs in one.
	Conc int
	// Iters is the number of passes over the corpus per worker.
	Iters int
	// Corpus is the directory of .sql files.
	Corpus string
}

// Run executes the measurement for one engine in the current process and
// writes one report line to w.
func Run(w io.Writer, cfg Config) error {
	stmts, err := loadCorpus(cfg.Corpus)
	if err != nil {
		return err
	}
	parse, conc, iters, engine := cfg.Parse, cfg.Conc, cfg.Iters, cfg.Engine

	rssBaseline := peakRSSMB()

	// Warm-up pass — captures startup/instantiation cost.
	for _, s := range stmts {
		_, _ = parse(s)
	}
	runtime.GC() //nolint:revive // call-to-gc: the probe measures memory after a collection.
	rssAfterWarm := peakRSSMB()

	start := time.Now()
	var ops int64
	if conc <= 1 {
		for range iters {
			for _, s := range stmts {
				_, _ = parse(s)
			}
		}
		ops = int64(iters) * int64(len(stmts))
	} else {
		var wg sync.WaitGroup
		for range conc {
			wg.Go(func() {
				for range iters {
					for _, s := range stmts {
						_, _ = parse(s)
					}
				}
			})
		}
		wg.Wait()
		ops = int64(conc) * int64(iters) * int64(len(stmts))
	}
	elapsed := time.Since(start)

	runtime.GC() //nolint:revive // call-to-gc: the probe measures memory after a collection.
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	rssPeak := peakRSSMB()

	nsPerStmt := float64(elapsed.Nanoseconds()) / float64(ops)
	_, err = fmt.Fprintf(w, "%-9s conc=%-2d  %7.0f ns/stmt  goheap=%5.1fMB gosys=%5.1fMB  rss: startup=%4dMB peak=%4dMB\n",
		engine, conc, nsPerStmt,
		float64(m.HeapAlloc)/1e6, float64(m.Sys)/1e6,
		rssAfterWarm-rssBaseline, rssPeak)
	return err
}

func loadCorpus(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("%w at %s", ErrNoCorpus, dir)
	}
	slices.Sort(files)
	var out []string
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			continue
		}
		for _, s := range splitStatements(string(raw)) {
			s = strings.TrimSpace(s)
			if s == "" || strings.HasPrefix(s, "\\") {
				continue
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// splitStatements splits SQL on semicolons outside single-quoted strings and
// line comments — sufficient for the regression corpus.
func splitStatements(sql string) []string {
	var stmts []string
	var b strings.Builder
	for i := 0; i < len(sql); i++ {
		switch {
		case sql[i] == '\'':
			end := quotedEnd(sql, i)
			b.WriteString(sql[i:end])
			i = end - 1
		case strings.HasPrefix(sql[i:], "--"):
			end := lineEnd(sql, i)
			b.WriteString(sql[i:end])
			i = end - 1
		case sql[i] == ';':
			stmts = append(stmts, b.String())
			b.Reset()
		default:
			b.WriteByte(sql[i])
		}
	}
	if strings.TrimSpace(b.String()) != "" {
		stmts = append(stmts, b.String())
	}
	return stmts
}

// quotedEnd returns the index just past the string literal that opens at
// sql[i], or len(sql) when it is not closed.
func quotedEnd(sql string, i int) int {
	j := strings.IndexByte(sql[i+1:], '\'')
	if j < 0 {
		return len(sql)
	}
	return i + 1 + j + 1
}

// lineEnd returns the index just past the newline that ends the line comment
// at sql[i], or len(sql) at the end of the input.
func lineEnd(sql string, i int) int {
	j := strings.IndexByte(sql[i:], '\n')
	if j < 0 {
		return len(sql)
	}
	return i + j + 1
}

// peakRSSMB returns peak resident set size in MB. ru_maxrss is bytes on macOS,
// kilobytes on Linux.
func peakRSSMB() int {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	maxRSS := ru.Maxrss
	if runtime.GOOS == "linux" {
		return int(maxRSS / 1024)
	}
	return int(maxRSS / (1024 * 1024))
}

.PHONY: test bench compare fullcorpus memcompare vet cover lint check all

all: vet test

test:
	go test ./...

bench:
	go test -run=^$$ -bench=. -benchmem ./...

# Head-to-head vs pg_query_go (cgo). Lives in its own module so the root stays
# cgo-free. Do not set CGO_CFLAGS here: it replaces Go's default "-O2 -g", so
# pg_query_go's C code is compiled without optimization and runs 4-5x slower.
compare:
	cd comparison && go test -run=^$$ -bench=Corpus -benchmem -benchtime=2s
	cd comparison && go test -run='TestReport|TestCompleteness|TestRegressCompleteness|TestTreeEquality|TestUtilityGrammar' -v

# The breadth and tree-equality tests over every .sql file in the PostgreSQL 18
# source, about 69,000 valid statements. Needs the network for the first run.
PG_COMMIT = 67af2a4ffea4363be24f9eaf895fffb98c306ce2
PG_SOURCE ?= $(CURDIR)/comparison/.pgsource
fullcorpus: $(PG_SOURCE)/$(PG_COMMIT)
	cd comparison && PG_CORPUS=$< go test -count=1 -run='TestRegressCompleteness|TestTreeEquality|TestUtilityGrammar' -v

$(PG_SOURCE)/$(PG_COMMIT):
	mkdir -p $@.tmp
	curl -fsSL https://github.com/postgres/postgres/archive/$(PG_COMMIT).tar.gz | tar -xzf - -C $@.tmp --strip-components=1
	mv $@.tmp $@

# CPU + RAM comparison vs pg_query_go (cgo), GoSQLX, and go-pgquery (wasm).
# The cgo and wasm engines bundle conflicting libpg_query symbols, so they build
# as separate binaries.
CONC ?= 8
ITERS ?= 4
memcompare:
	cd comparison && go build -o /tmp/memprobe ./cmd/memprobe
	cd comparison && go build -o /tmp/memprobe-cgo ./cmd/memprobe-cgo
	@echo "== single-threaded =="
	@cd comparison && for e in pgparse gosqlx wasm; do \
		/tmp/memprobe -engine $$e -conc 1 -iters $(ITERS) -corpus testdata/regress; done
	@cd comparison && /tmp/memprobe-cgo -conc 1 -iters $(ITERS) -corpus testdata/regress
	@echo "== concurrent (conc=$(CONC)) =="
	@cd comparison && for e in pgparse gosqlx wasm; do \
		/tmp/memprobe -engine $$e -conc $(CONC) -iters $(ITERS) -corpus testdata/regress; done
	@cd comparison && /tmp/memprobe-cgo -conc $(CONC) -iters $(ITERS) -corpus testdata/regress

vet:
	go vet ./...

cover:
	go test -coverprofile=coverage.txt ./...
	go tool cover -func=coverage.txt | tail -1

lint: ## Run golangci-lint and the ast-grep rules (both must be installed)
	golangci-lint run
	(cd comparison && golangci-lint run)
	(cd playground && GOOS=js GOARCH=wasm golangci-lint run)
	ast-grep test --skip-snapshot-tests
	ast-grep scan

check: lint test ## Run every CI check that does not need the network
	go mod tidy -diff
	(cd comparison && go mod tidy -diff)
	(cd playground && go mod tidy -diff)
	test -z "$$(gofmt -s -l .)"
	go vet ./...
	(cd comparison && go vet ./...)
	(cd playground && GOOS=js GOARCH=wasm go vet ./...)
	go fix -diff ./...
	(cd comparison && go fix -diff ./...)
	(cd playground && GOOS=js GOARCH=wasm go fix -diff ./...)

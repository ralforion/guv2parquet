BIN     := bin/guv2parquet
PKG     := ./cmd/guv2parquet
GOFLAGS ?=

.PHONY: all build test lint fmt tidy clean check-parquet

all: lint test build

build:
	CGO_ENABLED=0 go build $(GOFLAGS) -o $(BIN) $(PKG)

test:
	go test ./...

# gofmt + go vet + golangci-lint (pinned, built with this module's Go via
# go run, so no local install is needed; GOLANGCI=0 skips it).
GOLANGCI ?= 1
GOLANGCI_VERSION ?= v2.15.0
lint:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	@if [ "$(GOLANGCI)" = "1" ]; then \
		go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION) run ./...; \
	else \
		echo "golangci-lint skipped"; \
	fi

# Independent check of a converted file with the DuckDB CLI (scripts/duckdb-check.sql).
FILE ?= out/guv.parquet
check-parquet:
	duckdb -bail -cmd "CREATE VIEW guv AS SELECT * FROM read_parquet('$(FILE)')" < scripts/duckdb-check.sql

fmt:
	gofmt -w .

tidy:
	go mod tidy

clean:
	rm -rf bin out

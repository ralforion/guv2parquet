BIN     := bin/guv2parquet
PKG     := ./cmd/guv2parquet
GOFLAGS ?=

.PHONY: all build test lint fmt tidy clean check-parquet release-check release-snapshot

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

# Release (goreleaser, pinned like golangci-lint; a pushed tag v* publishes via
# .github/workflows/release.yml). release-snapshot builds all archives into
# dist/ without publishing anything.
GORELEASER_VERSION ?= v2.20.3
GORELEASER := go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)
release-check:
	$(GORELEASER) check

release-snapshot:
	$(GORELEASER) release --snapshot --clean

fmt:
	gofmt -w .

tidy:
	go mod tidy

clean:
	rm -rf bin out dist

BIN     := bin/guv2parquet
PKG     := ./cmd/guv2parquet
GOFLAGS ?=

.PHONY: all build test lint fmt tidy clean

all: lint test build

build:
	CGO_ENABLED=0 go build $(GOFLAGS) -o $(BIN) $(PKG)

test:
	go test ./...

# gofmt + go vet always; golangci-lint only when installed and built with a Go
# version that can load this module (set GOLANGCI=0 to skip it).
GOLANGCI ?= 1
lint:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	@if [ "$(GOLANGCI)" = "1" ] && command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint skipped"; \
	fi

fmt:
	gofmt -w .

tidy:
	go mod tidy

clean:
	rm -rf bin out

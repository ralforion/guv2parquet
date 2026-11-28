BIN     := bin/guv2parquet
PKG     := ./cmd/guv2parquet
GOFLAGS ?=

.PHONY: all build test lint fmt tidy clean

all: lint test build

build:
	CGO_ENABLED=0 go build $(GOFLAGS) -o $(BIN) $(PKG)

test:
	go test ./...

# gofmt + go vet always; golangci-lint is opt-in (make lint GOLANGCI=1): the
# local 1.57 build (go1.22) cannot load go1.26 export data.
GOLANGCI ?= 0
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

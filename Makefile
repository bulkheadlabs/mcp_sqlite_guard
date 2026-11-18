BINARY := mcp-sqlite-guard
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
STATICCHECK_VERSION := v0.8.2
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test lint vet

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/mcp-sqlite-guard

test:
	go test -race ./...

vet:
	go vet ./...

lint: vet
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...

.PHONY: demo release

demo:
	go run ./tools/mkdemo

# CGO-free binaries for linux/darwin/windows x amd64/arm64 in dist/release,
# with SHA256SUMS. Builds run locally; there is no hosted CI.
release:
	go run ./tools/release -version $(VERSION)

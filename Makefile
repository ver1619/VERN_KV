BINARY_DIR ?= bin
DIST_DIR   ?= dist
VERSION    ?= 1.0.0.post1

.PHONY: help build wheel wheels release test test-go test-py clean

help: ## Show available automation targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  make %-12s %s\n", $$1, $$2}'

build: ## Build vernkv-server and vernkv-cli for your current OS/CPU
	@mkdir -p $(BINARY_DIR)
	CGO_ENABLED=0 go build -ldflags="-s -w" -o $(BINARY_DIR)/vernkv-server ./cmd/vernkv-server
	CGO_ENABLED=0 go build -ldflags="-s -w" -o $(BINARY_DIR)/vernkv-cli ./cmd/vernkv-cli
	@echo "Built binaries in $(BINARY_DIR)/"

wheel: ## Build Python wheel (with bundled vernkv-server) for your current OS/CPU
	python3 sdk/python/scripts/build_wheels.py --target host --out $(DIST_DIR) --version $(VERSION)

wheels: ## Cross-compile Python wheels for Linux (amd64/arm64) and Windows (amd64)
	python3 sdk/python/scripts/build_wheels.py --target all --out $(DIST_DIR) --version $(VERSION)

release: wheels ## Cross-compile standalone Linux & Windows binaries and Python wheels into dist/
	@mkdir -p $(DIST_DIR)/bin
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -ldflags="-s -w" -o $(DIST_DIR)/bin/vernkv-server-linux-amd64 ./cmd/vernkv-server
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -ldflags="-s -w" -o $(DIST_DIR)/bin/vernkv-server-linux-arm64 ./cmd/vernkv-server
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o $(DIST_DIR)/bin/vernkv-server-windows-amd64.exe ./cmd/vernkv-server
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -ldflags="-s -w" -o $(DIST_DIR)/bin/vernkv-cli-linux-amd64 ./cmd/vernkv-cli
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -ldflags="-s -w" -o $(DIST_DIR)/bin/vernkv-cli-linux-arm64 ./cmd/vernkv-cli
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o $(DIST_DIR)/bin/vernkv-cli-windows-amd64.exe ./cmd/vernkv-cli
	@echo "Release artifacts ready in $(DIST_DIR)/"

test-go: ## Run go vet and full Go test suite
	go vet ./...
	go test -count=1 -timeout 300s ./...

test-py: ## Build host wheel and run strict Python SDK tests in a temp venv
	@tmp=$$(mktemp -d); \
	python3 sdk/python/scripts/build_wheels.py --target host --out "$$tmp/dist" --version $(VERSION) && \
	python3 -m venv "$$tmp/venv" && \
	"$$tmp/venv/bin/pip" install -q "$$tmp/dist"/vernkv-*.whl && \
	"$$tmp/venv/bin/python" -W error -B -m unittest discover -s sdk/python/tests -v; \
	rc=$$?; rm -rf "$$tmp"; exit $$rc

test: test-go test-py ## Run both Go and Python test suites

clean: ## Remove generated bin/ and dist/ artifacts
	rm -rf $(BINARY_DIR) $(DIST_DIR)

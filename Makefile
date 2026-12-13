BINARY_NAME := owl
BIN_DIR := bin
BINARY_PATH := $(BIN_DIR)/$(BINARY_NAME)
GO_BUILD_FLAGS := -trimpath -ldflags="-s -w"
DEADCODE_VERSION := v0.52.0
DEADCODE_PKGS ?= ./...

.PHONY: all build build-frontend build-backend test test-backend test-frontend lint lint-backend lint-frontend fmt-check-backend fix-check-backend deadcode-backend dupl-backend format check clean docker-build

all: build

build: build-frontend
	@mkdir -p web/dist
	@find web/dist -mindepth 1 ! -name '.keep' -delete
	@cp -a frontend/dist/. web/dist/
	@$(MAKE) build-backend

build-frontend:
	npm --prefix frontend run build

build-backend:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build $(GO_BUILD_FLAGS) -o $(BINARY_PATH) ./cmd/owl

test: test-backend test-frontend

test-backend:
	go test -race -v ./...

test-frontend:
	npm --prefix frontend test

lint: lint-backend lint-frontend

lint-backend: fmt-check-backend fix-check-backend deadcode-backend dupl-backend
	go vet ./...
	golangci-lint run ./...

fmt-check-backend:
	@unformatted="$$(gofmt -s -l .)"; if [ -n "$$unformatted" ]; then echo "Unformatted Go files:"; echo "$$unformatted"; exit 1; fi

fix-check-backend:
	go fix -diff ./...

# deadcode loads packages with `go list -test`, which needs @v/<ver>.info for
# every module; offline caches may hold only .mod/.zip, so missing .info files
# are synthesized from go.sum in a temporary proxy overlay. The installed
# deadcode is used only when built with the active Go toolchain; otherwise
# x/tools runs from the local module cache.
deadcode-backend:
	@tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	cache="$$(go env GOMODCACHE)/cache/download"; \
	awk '$$2 !~ /\/go\.mod$$/ {print $$1, $$2}' go.sum | while read -r mod ver; do \
		esc="$$(printf '%s' "$$mod" | sed 's/[A-Z]/!\L&/g')"; \
		[ -f "$$cache/$$esc/@v/$$ver.info" ] || { mkdir -p "$$tmp/$$esc/@v" && ln -sf "$$cache/$$esc/@v/"* "$$tmp/$$esc/@v/" 2>/dev/null || true; printf '{"Version":"%s"}' "$$ver" > "$$tmp/$$esc/@v/$$ver.info"; }; \
	done; \
	export GOPROXY="file://$$tmp,file://$$cache,$$(go env GOPROXY)"; \
	dc="$$(command -v deadcode)"; \
	if [ -n "$$dc" ] && go version -m "$$dc" 2>/dev/null | head -n1 | grep -qF "$$(go env GOVERSION)"; then \
		dead="$$(deadcode -test $(DEADCODE_PKGS))"; \
	else \
		dead="$$(GOSUMDB=off go run golang.org/x/tools/cmd/deadcode@$(DEADCODE_VERSION) -test $(DEADCODE_PKGS))"; \
	fi || exit $$?; \
	if [ -n "$$dead" ]; then echo "$$dead"; exit 1; fi

dupl-backend:
	golangci-lint run --enable-only=dupl ./...

lint-frontend:
	npm --prefix frontend run format:check
	npm --prefix frontend run typecheck
	npm --prefix frontend run lint
	npm --prefix frontend run deadcode
	npm --prefix frontend run dupl

format:
	go fix ./...
	gofmt -s -w .
	npm --prefix frontend run format

check: lint test

clean:
	rm -rf $(BIN_DIR) coverage.out frontend/dist frontend/coverage
	@if [ -d web/dist ]; then find web/dist -mindepth 1 ! -name '.keep' -delete; fi

docker-build:
	docker build -t owl:latest .

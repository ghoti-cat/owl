BINARY_NAME := owl
BIN_DIR := bin
BINARY_PATH := $(BIN_DIR)/$(BINARY_NAME)
GO_BUILD_FLAGS := -trimpath -ldflags="-s -w"
DEADCODE_VERSION := v0.52.0
GOLANGCI_LINT_VERSION := v2.16.0
GOLANGCI_LINT := $(shell command -v golangci-lint 2>/dev/null || echo "go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)")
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

lint-backend: fmt-check-backend fix-check-backend deadcode-backend
	go vet ./...
	$(GOLANGCI_LINT) run ./...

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
	goroot="$$(go env GOROOT)"; \
	gopath="$$(go env GOPATH)"; \
	export PATH="$$goroot/bin:$$gopath/bin:$$PATH" GOTOOLCHAIN=local; \
	cache="$$(go env GOMODCACHE)/cache/download"; \
	LC_ALL=C awk '{ \
		ver = $$2; sub(/\/go\.mod$$/, "", ver); \
		if (seen[$$1, ver]++) next; \
		esc = ""; \
		for (i = 1; i <= length($$1); i++) { \
			c = substr($$1, i, 1); \
			if (index("ABCDEFGHIJKLMNOPQRSTUVWXYZ", c) > 0) esc = esc "!" tolower(c); \
			else esc = esc c; \
		} \
		print esc, ver; \
	}' go.sum | while read -r esc ver; do \
		if [ ! -f "$$cache/$$esc/@v/$$ver.info" ]; then \
			mkdir -p "$$tmp/$$esc/@v" && \
			for ext in mod zip; do \
				[ -f "$$cache/$$esc/@v/$$ver.$$ext" ] && ln -sf "$$cache/$$esc/@v/$$ver.$$ext" "$$tmp/$$esc/@v/$$ver.$$ext" || true; \
			done && \
			printf '{"Version":"%s"}' "$$ver" > "$$tmp/$$esc/@v/$$ver.info"; \
		fi; \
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
	$(GOLANGCI_LINT) run --enable-only=dupl ./...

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

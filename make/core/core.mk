.DEFAULT_GOAL := help

SHELL := /usr/bin/env bash

GO ?= go
GO_REQUIRED_VERSION := 1.26.12
GOPRIVATE ?= github.com/ttec-digital-humanify/ssokit,github.com/hugo-ai/*
export GOPRIVATE

GO_FIND_PRUNE = \( -path './.git' -o -path './HUGO' -o -path './node_modules' -o -path './dist' -o -path './.local' -o -path './vendor' \) -prune

.PHONY: help check-go fmt lint

help: ## List available make targets across make/*/*.mk
	@echo "HUGO targets:"
	@awk ' \
		match($$0, /^[a-zA-Z0-9_.-]+:([^=]|$$).*## /) { \
			split($$0, parts, ":"); \
			tgt = parts[1]; \
			sub(/^.*## /, "", $$0); \
			desc[tgt] = $$0; \
		} \
		END { \
			for (t in desc) printf "  %-20s %s\n", t, desc[t]; \
		} \
	' make/core/core.mk $$(find make -mindepth 2 -maxdepth 2 -name '*.mk' ! -path 'make/core/core.mk' | sort) | sort

check-go:
	@GO="$(GO)" GO_REQUIRED_VERSION="$(GO_REQUIRED_VERSION)" bash make/core/check-go.sh

fmt: check-go ## Format Go source files outside HUGO/
	@set -euo pipefail; \
	gofmt_bin="$$($(GO) env GOROOT)/bin/gofmt"; \
	if [ ! -x "$$gofmt_bin" ]; then gofmt_bin="gofmt"; fi; \
	find . $(GO_FIND_PRUNE) -o -type f -name '*.go' -exec "$$gofmt_bin" -w {} +

lint: check-go ## Verify Go toolchain, absence of go.work, gofmt cleanliness, and go vet
	@if [ -f go.work ]; then \
		echo "go.work is not used in HUGO; remove go.work" >&2; \
		exit 1; \
	fi
	@set -euo pipefail; \
	gofmt_bin="$$($(GO) env GOROOT)/bin/gofmt"; \
	if [ ! -x "$$gofmt_bin" ]; then gofmt_bin="gofmt"; fi; \
	unformatted="$$(find . $(GO_FIND_PRUNE) -o -type f -name '*.go' -exec "$$gofmt_bin" -l {} +)"; \
	if [ -n "$$unformatted" ]; then \
		printf 'unformatted Go files (run make fmt):\n%s\n' "$$unformatted" >&2; \
		exit 1; \
	fi
	@if [ -n "$$(find . $(GO_FIND_PRUNE) -o -type f -name '*.go' -print)" ]; then \
		$(GO) vet ./...; \
	fi

ifeq ($(wildcard make/verify/testplan.mk),)
.PHONY: test
test: check-go ## Run Go unit tests
	@if [ -n "$$(find . $(GO_FIND_PRUNE) -o -type f -name '*.go' -print)" ]; then \
		GO="$(GO)" $(GO) test ./...; \
	fi
endif

ifeq ($(wildcard make/gen/gen.mk),)
.PHONY: gen
gen: check-go ## Run code generators
	@if [ -n "$$(find . $(GO_FIND_PRUNE) -o -type f -name '*.go' -print)" ]; then \
		$(GO) generate ./...; \
	fi
endif

ifeq ($(wildcard make/ci/ci.mk),)
.PHONY: ci-local
ci-local: lint test ## Run local CI checks (bootstrap fallback until INF-CI-LOCAL)
	@$(GO) build ./...
endif

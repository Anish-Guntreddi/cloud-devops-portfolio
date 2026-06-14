# DeployLite — mini push-to-deploy platform.
#
# The gate is `make verify`: green from a clean state means the full
# build -> health-gated deploy -> rollback lifecycle actually works.

SHELL := /usr/bin/env bash
PORT  ?= 9000

.PHONY: up verify down logs clean build test tidy vet help

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS=":.*?## "}; {printf "  \033[36m%-10s\033[0m %s\n", $$1, $$2}'

up: ## Start Postgres + orchestrator and wait for /healthz
	@bash scripts/up.sh

verify: ## Run the end-to-end gate (PASS/FAIL checklist, non-zero on failure)
	@bash scripts/verify.sh

down: ## Stop orchestrator, remove deploy containers, drop Postgres + volume
	@bash scripts/down.sh

logs: ## Tail the orchestrator log
	@tail -n 200 -f .verify-out/server.log

build: ## Build the orchestrator binary
	@go build -o bin/deploylite ./cmd/deploylite

test: ## Run unit tests (no Docker required)
	@go test ./...

vet: ## go vet
	@go vet ./...

tidy: ## go mod tidy
	@go mod tidy

clean: ## Remove build artifacts and verify output
	@rm -rf bin .verify-out
	@echo "cleaned bin/ and .verify-out/"

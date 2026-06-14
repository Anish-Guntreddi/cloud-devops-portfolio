# CloudForge / LinkForge — Makefile wrapping the lifecycle scripts.
# Targets: up, verify, down, logs, clean.

SHELL := /usr/bin/env bash
NAMESPACE := linkforge
CLUSTER := cloudforge

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help.
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

.PHONY: up
up: ## Create the kind cluster, build/load images, and deploy via Helm.
	@bash scripts/up.sh

.PHONY: verify
verify: ## Run the gate: rollout, ingress smoke, and monitoring checks.
	@bash scripts/verify.sh

.PHONY: down
down: ## Delete the kind cluster.
	@bash scripts/down.sh

.PHONY: logs
logs: ## Tail logs from all LinkForge app pods (api, worker, web).
	@kubectl -n $(NAMESPACE) logs -l app.kubernetes.io/part-of=linkforge \
		--all-containers --prefix --tail=200 -f

.PHONY: clean
clean: ## Tear down the cluster and remove built dev images.
	@bash scripts/down.sh
	-@docker image rm linkforge-api:dev linkforge-worker:dev linkforge-web:dev 2>/dev/null || true
	@echo "Cleaned."

# --- developer conveniences (no cluster required) ----------------------------

.PHONY: build
build: ## go build + vet the application module.
	@cd app && go build ./... && go vet ./...

.PHONY: lint-chart
lint-chart: ## helm lint the chart.
	@helm lint charts/linkforge

.PHONY: render
render: ## helm template the chart to stdout.
	@helm template $(CLUSTER) charts/linkforge -n $(NAMESPACE)

.PHONY: up verify down traffic logs clean

up: ## Build + start the stack and wait for readiness
	@./scripts/up.sh

verify: ## Run the verification gate (metrics + logs + traces + live alert)
	@./scripts/verify.sh

down: ## Tear the stack down (removes volumes)
	@./scripts/down.sh

traffic: ## Generate continuous mixed traffic
	@./scripts/traffic.sh

logs: ## Tail container logs
	@docker compose logs -f --tail=100

clean: down ## Alias for down

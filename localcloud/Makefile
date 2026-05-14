SHELL := /bin/bash
COMPOSE := docker compose -f infra/docker-compose.yml
API_ENV := apps/api/.env
WEB_ENV := apps/web/.env

.PHONY: doctor dev migrate seed test e2e cli-smoke compute-smoke down logs

doctor:
	bash infra/scripts/doctor.sh

dev:
	bash infra/scripts/ensure-env.sh
	$(COMPOSE) up --build -d postgres api web
	@echo "LocalCloud API: http://localhost:8080"
	@echo "LocalCloud Web: http://localhost:5173"

migrate:
	bash infra/scripts/ensure-env.sh
	$(COMPOSE) build api
	$(COMPOSE) up -d postgres
	$(COMPOSE) run --rm api go run github.com/pressly/goose/v3/cmd/goose@v3.24.1 -dir ./migrations postgres "postgres://localcloud:localcloud@postgres:5432/localcloud?sslmode=disable" up

seed:
	bash infra/scripts/ensure-env.sh
	$(COMPOSE) build api
	$(COMPOSE) up -d postgres
	$(COMPOSE) run --rm api go run ./cmd/seed

test:
	$(COMPOSE) build api web
	$(COMPOSE) run --rm api go test ./...
	$(COMPOSE) run --rm web pnpm typecheck

e2e:
	bash infra/scripts/e2e.sh

cli-smoke:
	bash infra/scripts/cli-smoke.sh

compute-smoke:
	bash infra/scripts/compute-smoke.sh

down:
	$(COMPOSE) down -v

logs:
	$(COMPOSE) logs -f

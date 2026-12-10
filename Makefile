.PHONY: dev run build test test-unit coverage coverage-check coverage-integration docker-up docker-down migrate-up migrate-down migrate-version migrate-force

MIGRATE=migrate

ifneq (,$(wildcard ./.env))
    include .env
    export
endif

DATABASE_URL?=postgres://postgres:postgres@localhost:5433/drawbit?sslmode=disable

dev: docker-up migrate-up run

run:
	go run cmd/server/main.go

build:
	go build -o bin/server cmd/server/main.go

test:
	go test -v ./...

test-unit:
	go test -short -v ./...

coverage: coverage-check

coverage-check:
	go run ./tools/coverage $(if $(COVERAGE_THRESHOLD),-threshold $(COVERAGE_THRESHOLD))

coverage-integration:
	go run ./tools/coverage -integration $(if $(COVERAGE_THRESHOLD),-threshold $(COVERAGE_THRESHOLD))

docker-up:
	docker compose up -d

docker-down:
	docker compose down

migrate-up:
	$(MIGRATE) -path db/migrations -database "$(DATABASE_URL)" up

migrate-down:
	$(MIGRATE) -path db/migrations -database "$(DATABASE_URL)" down 1

migrate-version:
	$(MIGRATE) -path db/migrations -database "$(DATABASE_URL)" version

migrate-force:
	$(MIGRATE) -path db/migrations -database "$(DATABASE_URL)" force $(version)

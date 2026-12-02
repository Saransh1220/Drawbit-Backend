.PHONY: dev run build test test-unit coverage coverage-check coverage-integration docker-up docker-down migrate-up migrate-down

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
	go run cmd/migrate/main.go up

migrate-down:
	go run cmd/migrate/main.go down

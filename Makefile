.PHONY: dev run build test docker-up docker-down migrate-up migrate-down

dev: docker-up migrate-up run

run:
	go run cmd/server/main.go

build:
	go build -o bin/server cmd/server/main.go

test:
	go test -v ./...

docker-up:
	docker compose up -d

docker-down:
	docker compose down

migrate-up:
	go run cmd/migrate/main.go up

migrate-down:
	go run cmd/migrate/main.go down

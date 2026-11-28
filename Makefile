TEST_DATABASE_URL ?= postgres://arena:arena@localhost:5432/arena?sslmode=disable

.PHONY: dev api web db-up db-down generate test test-db test-fast build lint doctor

dev: api

api:
	go run ./cmd/server

web:
	pnpm -C web dev

db-up:
	docker compose -f deploy/docker-compose.dev.yml up -d --wait

db-down:
	docker compose -f deploy/docker-compose.dev.yml down

generate:
	$(shell go env GOPATH)/bin/sqlc generate

test:
	go test -p 1 ./...

test-db:
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -p 1 ./...

test-fast:
	go test ./...

build:
	pnpm -C web build
	go build -o bin/platform ./cmd/server

lint:
	golangci-lint run

doctor:
	go run ./cmd/server doctor

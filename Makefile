TEST_DATABASE_URL ?= postgres://shrike:shrike@localhost:5432/shrike?sslmode=disable
BASE ?= http://localhost:8080

.PHONY: dev api web db-up db-down generate test test-db test-fast build lint doctor ci smoke e2e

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
	pnpm -C web test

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

ci: generate lint test build

smoke:
	BASE=$(BASE) ./scripts/smoke.sh

# 需先安装浏览器：cd web && pnpm exec playwright install chromium
e2e:
	cd web && pnpm test:e2e

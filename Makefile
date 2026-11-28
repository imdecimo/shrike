.PHONY: dev api web test test-fast build lint

dev: api

api:
	go run ./cmd/server

web:
	pnpm -C web dev

test:
	go test -p 1 ./...

test-fast:
	go test ./...

build:
	pnpm -C web build
	go build -o bin/platform ./cmd/server

lint:
	golangci-lint run

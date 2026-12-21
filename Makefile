# Targets are for Linux/WSL. On plain Windows run the go commands directly.
GO ?= go

.PHONY: gen build test lint migrate dev deps up

gen:
	$(GO) tool oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml
	sqlc generate

build:
	$(GO) build -o bin/wids ./cmd/wids

test:
	$(GO) test ./...

lint:
	$(GO) vet ./...

migrate:
	$(GO) run ./cmd/wids migrate up

dev:
	$(GO) run ./cmd/wids serve

deps:
	docker compose -f deploy/docker-compose.yml up -d postgres

up:
	docker compose -f deploy/docker-compose.yml up -d --build

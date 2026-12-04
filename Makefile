SHELL := /bin/sh
VERSION ?= 0.1.0
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILT ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
GO ?= go
PNPM ?= pnpm
LDFLAGS := -s -w \
	-X ansible-manager/internal/version.Version=$(VERSION) \
	-X ansible-manager/internal/version.Commit=$(COMMIT) \
	-X ansible-manager/internal/version.Built=$(BUILT)

.PHONY: all web build build-linux test vet docker-build docker-up clean

all: build

web:
	cd web && $(PNPM) install --frozen-lockfile && $(PNPM) build

build: web
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o ansible-manager ./cmd/ansible-manager

build-linux:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" \
		-o dist/ansible-manager-linux-amd64 ./cmd/ansible-manager

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

docker-build:
	docker build -t ansible-manager:local .

docker-up:
	docker compose up -d --build

clean:
	rm -f ansible-manager
	rm -rf dist
	rm -rf internal/webdist/dist/assets

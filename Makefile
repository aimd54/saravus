# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only

SHELL := bash
.SHELLFLAGS := -euo pipefail -c
.DEFAULT_GOAL := help

.PHONY: help
help: ## List the targets
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | \
	  awk 'BEGIN {FS = ":.*?## "}; {printf "%-16s %s\n", $$1, $$2}'

.PHONY: lint-docs
lint-docs: ## Lint the Markdown files
	markdownlint-cli2 "**/*.md"

BINARY  ?= saravus
MODULE  := github.com/aimd54/saravus
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git describe --always --dirty --exclude='*' 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.version=$(VERSION) \
	-X $(MODULE)/internal/version.commit=$(COMMIT) \
	-X $(MODULE)/internal/version.date=$(DATE)

web/node_modules/.package-lock.json: web/package-lock.json
	cd web && npm ci

.PHONY: web
web: web/node_modules/.package-lock.json ## Build the interface into web/dist/app
	cd web && npm run build

.PHONY: web-check
web-check: web/node_modules/.package-lock.json ## Lint, type-check and test the interface
	cd web && npm run lint
	cd web && npm run typecheck
	cd web && npm test

.PHONY: build
build: web ## Build the binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BINARY) ./cmd/saravus

IMAGE    ?= $(BINARY):dev
PLATFORM ?= linux/$(shell go env GOARCH)

IMAGE_ARGS = --build-arg LDFLAGS='$(LDFLAGS)' \
	  --build-arg VERSION=$(VERSION) \
	  --build-arg REVISION=$(shell git rev-parse HEAD 2>/dev/null || echo unknown) \
	  --build-arg DATE=$(DATE)

.PHONY: image
image: ## Build the image into the local Docker, as IMAGE (PLATFORM=linux/arm64 for another platform)
	docker buildx build --load --platform $(PLATFORM) -t $(IMAGE) $(IMAGE_ARGS) .

.PHONY: image-archive
image-archive:
	docker buildx build --builder $(BUILDER) --platform linux/amd64,linux/arm64 --provenance=false --sbom=false \
	  --output type=oci,dest=$(IMAGE_ARCHIVE) $(IMAGE_ARGS) .

.PHONY: image-check
image-check: ## Check the image that make image built: its user, time zones, interface and licences
	hack/check-image.sh $(IMAGE) $(VERSION)

.PHONY: release-snapshot
release-snapshot: ## Build and check what a release holds, publishing nothing (Docker; several minutes)
	hack/release/build.sh snapshot

.PHONY: embed-check
embed-check: web ## Fail if an embedded font lacks its licence text
	go test -count=1 -tags embedded ./web

.PHONY: fmt-check
fmt-check: ## Fail if any Go file needs gofmt
	@out=$$(gofmt -l $$(git ls-files '*.go')); if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run

.PHONY: tidy-check
tidy-check: ## Fail if go.mod or go.sum are not tidy
	go mod tidy -diff

.PHONY: notice
notice: ## Regenerate NOTICE and LICENSES/go-modules.txt from the modules linked into the binary
	go run ./hack/gennotice

.PHONY: notice-check
notice-check: ## Fail if either no longer matches the module graph
	go run ./hack/gennotice -check

.PHONY: headers-check
headers-check: ## Fail if a file lacks the licence header of its folder, or a licence text changed
	go run ./hack/headers

.PHONY: test
test: ## Run the Go tests with the race detector
	go test -race -timeout 10m ./...

POSTGRES_IMAGE := postgres:18.6-alpine@sha256:123b17998ccaf47e53b502e8c6a1e79afd8f579c6f3eec83c563da026f957395

.PHONY: test-postgres
test-postgres: ## Run the store's tests against Postgres in a container
	POSTGRES_IMAGE='$(POSTGRES_IMAGE)' hack/test-postgres.sh

PROMETHEUS_IMAGE := prom/prometheus:v3.17.0@sha256:a6f2ddb4d32d78318cb4b13444db5bc15121785be19b74599ae1067a9a20761c
PROMTOOL         := docker run --rm --network none -v "$(CURDIR)/alerts":/alerts:ro -w /alerts --entrypoint promtool $(PROMETHEUS_IMAGE)

.PHONY: alerts-check
alerts-check: ## Check and test the alert rules with promtool, in a container
	hack/pull.sh $(PROMETHEUS_IMAGE)
	$(PROMTOOL) check rules --lint=all --lint-fatal saravus.rules.yaml
	$(PROMTOOL) test rules saravus.rules_test.yaml

.PHONY: chart-check
chart-check: ## Lint the Helm chart, test what it renders and check it against the schemas, in containers
	. hack/chart/pins.env && hack/pull.sh "$$HELM_IMAGE" "$$KUBECONFORM_IMAGE"
	hack/chart/check.sh

.PHONY: chart-e2e
chart-e2e: image ## Install and upgrade the chart in a kind cluster of its own (Docker; a few minutes)
	IMAGE=$(IMAGE) POSTGRES_IMAGE='$(POSTGRES_IMAGE)' hack/chart/e2e/run.sh

.PHONY: senders-check
senders-check: ## Build the token providers into senders/build/dist and test them, in containers
	. senders/pins.env && hack/pull.sh "$$JDK_IMAGE" "$$PYTHON_IMAGE"
	senders/check.sh

.PHONY: characterize
characterize: ## Record what each engine sends (Docker; a few minutes)
	hack/characterize/run.sh

.PHONY: characterize-answers
characterize-answers: ## Record what a metrics API and a catalog answer (Docker; a few minutes)
	hack/characterize/answers/run.sh

.PHONY: characterize-identity
characterize-identity: ## Record how Keycloak answers logins, exchanges and refreshes (Docker, mise; a few minutes)
	hack/characterize/identity/run.sh

.PHONY: characterize-tokens
characterize-tokens: ## Check that each engine sends to intake with a token that is renewed (Docker; several minutes; ENGINES="spark flink" for some)
	POSTGRES_IMAGE='$(POSTGRES_IMAGE)' hack/characterize/tokens/run.sh $(ENGINES)

.PHONY: characterize-ends
characterize-ends: ## Record how a cancelled, a failed and a finished Flink job end (Docker; a few minutes)
	POSTGRES_IMAGE='$(POSTGRES_IMAGE)' hack/characterize/tokens/run.sh ends

.PHONY: characterize-outages
characterize-outages: ## Check what each client does while intake fails (Docker; about 45 minutes; ENGINES="spark" for one)
	POSTGRES_IMAGE='$(POSTGRES_IMAGE)' OUTAGE_ENGINES='$(ENGINES)' hack/characterize/tokens/run.sh outage

.PHONY: characterize-both
characterize-both: ## Check what reaches saravus and another server when one of them fails (Docker; about 45 minutes; ENGINES="spark" for one)
	POSTGRES_IMAGE='$(POSTGRES_IMAGE)' OUTAGE_ENGINES='$(ENGINES)' hack/characterize/tokens/run.sh both

.PHONY: characterize-trino
characterize-trino: ## Record what Trino's HTTP event listener sends (Docker; several minutes)
	hack/characterize/listener/run.sh

.PHONY: characterize-relay
characterize-relay: ## Check saravus relay beside a real Trino (Docker; a few minutes)
	hack/characterize/listener/relay.sh

.PHONY: check
check: fmt-check vet lint tidy-check notice-check headers-check test test-postgres alerts-check chart-check senders-check web-check embed-check lint-docs ## Every local gate; CI runs the same

PLAYWRIGHT_IMAGE := mcr.microsoft.com/playwright:v1.64.1-noble

.PHONY: e2e-web
e2e-web: build ## Run the Playwright suite in its pinned image (E2E_ARGS=--update-snapshots to approve)
	docker run --rm --ipc=host --init --ulimit core=0 -v "$(CURDIR)":/src -w /src/web -u "$$(id -u):$$(id -g)" -e HOME=/tmp \
	  $(PLAYWRIGHT_IMAGE) npx playwright test $(E2E_ARGS)

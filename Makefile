.PHONY: run build test test-unit test-integration test-coverage lint migrate docker-up docker-down observability-up observability-smoke observability-down tf-init tf-plan tf-apply deploy

# ── local dev ──────────────────────────────────────────────────────────────
run:
	go run ./cmd/api

build:
	CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/ledger-command ./cmd/api

# ── Testing ────────────────────────────────────────────────────────────────
# Run all tests (unit + integration)
test: test-unit test-integration

# Run only unit tests — no database required, fast feedback
test-unit:
	go test ./... -race -count=1 -timeout 60s -skip Integration

# Run only integration tests — requires PostgreSQL to be running (make docker-up first)
# -p 1 forces sequential execution so test-db schema setup/teardown doesn't race
test-integration:
	TEST_DATABASE_URL="postgres://ledger:ledger@localhost:5432/ledger_command_test" \
	go test ./... -race -count=1 -timeout 120s -tags integration -p 1 \
	    -run 'TestMain|TestSave|TestGet|TestOptimistic|TestTransaction|TestE2E|TestRelay'

# Generate HTML coverage report for unit tests
test-coverage:
	go test ./... -race -skip Integration -coverprofile=coverage-unit.out
	go tool cover -html=coverage-unit.out -o coverage-unit.html
	@echo "Coverage report: coverage-unit.html"

lint:
	golangci-lint run ./...

# ── Docker local stack ─────────────────────────────────────────────────────
docker-up:
	docker compose up --build -d

docker-down:
	docker compose down -v

# ── Observability smoke checks ──────────────────────────────────────────────
# Bring up full stack (API + data + telemetry)
observability-up:
	docker compose up -d --build

# Generate request traffic and validate OTEL metrics export quickly.
observability-smoke:
	@set -e; \
	echo "[1/4] Starting stack"; \
	docker compose up -d --build; \
	echo "[2/4] Waiting for API"; \
	for i in $$(seq 1 30); do \
		curl -sf http://localhost:8080/health >/dev/null && break; \
		sleep 1; \
	done; \
	echo "[3/4] Generating traffic"; \
	curl -sf http://localhost:8080/health >/dev/null; \
	curl -sf http://localhost:8080/ready >/dev/null; \
	for i in $$(seq 1 20); do curl -sf http://localhost:8080/health >/dev/null; done; \
	echo "[4/4] Checking OTEL metrics"; \
	curl -sf http://localhost:9464/metrics | grep -q "http_server_request_count_total"; \
	echo "OK: observability smoke check passed"

# Tear down everything including volumes.
observability-down:
	docker compose down -v

migrate:
	docker compose exec postgres psql -U ledger -d ledger_command \
	  -f /docker-entrypoint-initdb.d/001_init.sql

# ── Terraform ──────────────────────────────────────────────────────────────
TF_ENV    ?= prod
TF_DIR     = terraform/envs/$(TF_ENV)
IMAGE_TAG ?= $(shell git rev-parse --short HEAD)

tf-init:
	terraform -chdir=$(TF_DIR) init -reconfigure

tf-plan:
	terraform -chdir=$(TF_DIR) plan -var="image_tag=$(IMAGE_TAG)"

tf-apply:
	terraform -chdir=$(TF_DIR) apply -var="image_tag=$(IMAGE_TAG)" -auto-approve

tf-destroy:
	terraform -chdir=$(TF_DIR) destroy -var="image_tag=$(IMAGE_TAG)"

# ── Full deploy ────────────────────────────────────────────────────────────
deploy:
	bash scripts/deploy.sh --env $(TF_ENV) --tag $(IMAGE_TAG)

deploy-dry:
	bash scripts/deploy.sh --env $(TF_ENV) --tag $(IMAGE_TAG) --plan-only

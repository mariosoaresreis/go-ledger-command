# ledger-command

Command-side ledger service in Go with:
- Hexagonal architecture (ports/adapters)
- Transactional outbox for reliable event delivery
- OpenTelemetry tracing + metrics

## Quick Start

### 1) Run local dependencies

```bash
cd /home/bat/projects/go/ledger-command
docker compose up -d
```

### 2) Run API

```bash
cd /home/bat/projects/go/ledger-command
DATABASE_URL="postgres://ledger:ledger@localhost:5432/ledger_command"
KAFKA_BROKER="localhost:9092"
GIN_MODE="debug"
PORT="8080"
OTEL_ENABLED="false"
go run ./cmd/api
```

## OpenTelemetry

Observability is wired in `cmd/api/main.go` via `internal/observability/otel.go`.

### Local Observability Stack (Docker Compose)

The compose file now includes:
- OpenTelemetry Collector (`otel-collector`)
- Tempo (traces)
- Prometheus (metrics)
- Grafana (dashboards + datasources pre-provisioned)

Start everything:

```bash
cd /home/bat/projects/go/ledger-command
docker compose up -d
```

Open UIs:
- API: `http://localhost:8080/health`
- Grafana: `http://localhost:3000` (admin/admin)
- Prometheus: `http://localhost:9090`
- Tempo API: `http://localhost:3200`

Generate some telemetry:

```bash
curl -s http://localhost:8080/health
curl -s http://localhost:8080/ready
```

Then in Grafana:
- Explore traces via **Tempo** datasource
- View dashboard folder **Ledger** for request rate / latency panels

### Environment Variables

- `OTEL_ENABLED` (default: `true`)
- `OTEL_SERVICE_NAME` (default: `ledger-command`)
- `OTEL_ENV` (default: `local`)
- `OTEL_EXPORTER_OTLP_ENDPOINT` (default: `localhost:4318`)
- `OTEL_EXPORTER_OTLP_INSECURE` (default: `true`)

### What is emitted

- Traces for each HTTP request (`http.method`, `http.route`, `http.status_code`)
- Metrics:
  - `http.server.request.count`
  - `http.server.request.latency_ms`

### Run with OTLP collector endpoint

```bash
cd /home/bat/projects/go/ledger-command
DATABASE_URL="postgres://ledger:ledger@localhost:5432/ledger_command"
KAFKA_BROKER="localhost:9092"
OTEL_ENABLED="true"
OTEL_EXPORTER_OTLP_ENDPOINT="localhost:4318"
OTEL_EXPORTER_OTLP_INSECURE="true"
go run ./cmd/api
```

When running the API outside compose, keep collector endpoint on localhost:

```bash
OTEL_ENABLED="true"
OTEL_EXPORTER_OTLP_ENDPOINT="localhost:4318"
OTEL_EXPORTER_OTLP_INSECURE="true"
```

## Tests

```bash
cd /home/bat/projects/go/ledger-command
go test ./... -count=1
```

## CQRS Infra Deployment (Command + Query)

The Terraform stack in `terraform/envs/prod` now deploys both services in the same EKS cluster:
- `ledger-command` (write side)
- `ledger-query` (read side)

Shared infrastructure:
- MSK cluster (same Kafka brokers for both services)
- VPC/EKS

Service-specific infrastructure:
- Dedicated RDS for command (`ledger_command`)
- Dedicated RDS for query (`ledger_query`)
- Dedicated ECR repositories for each service

Useful outputs after apply:
- `ecr_url` (command image repo)
- `query_ecr_url` (query image repo)

Example plan with explicit image tags:

```bash
cd /home/bat/projects/go/ledger-command/terraform/envs/prod
terraform init
terraform plan \
  -var-file=terraform.tfvars \
  -var="image_tag=<command-tag>" \
  -var="query_image_tag=<query-tag>"
```

## GCP Deployment (Query Side)

For GCP, use the dedicated Terraform stack under `terraform/gcp/envs/prod`.
It deploys `ledger-query` into an existing GKE cluster and points to shared Kafka.

1) Create variables file from template and fill values.
2) Provide `query_image` (Artifact Registry image), `kafka_broker`, and `query_database_url`.
3) Plan/apply with Terraform or Make targets.

```bash
cd /home/bat/projects/go/ledger-command/terraform/gcp/envs/prod
cp terraform.tfvars.example terraform.tfvars
terraform init
terraform plan -var-file=terraform.tfvars
terraform apply -var-file=terraform.tfvars
```

Or via Makefile/script:

```bash
cd /home/bat/projects/go/ledger-command
make tf-plan-gcp-query TF_GCP_QUERY_VAR_FILE=terraform/gcp/envs/prod/terraform.tfvars
make deploy-gcp-query TF_GCP_QUERY_VAR_FILE=terraform/gcp/envs/prod/terraform.tfvars
```

## GCP CQRS Smoke (Command -> Query)

For end-to-end validation in GKE, use the automation script in this repository.
It deploys a temporary cluster/workloads, posts a command-side transaction, and verifies it appears on the query side.

```bash
cd /home/bat/projects/go/ledger-command
make deploy-gcp-cqrs-smoke GCP_PROJECT_ID=ledger-493222
```

To avoid ongoing cloud costs, tear the smoke cluster down when done:

```bash
cd /home/bat/projects/go/ledger-command
make destroy-gcp-cqrs-smoke GCP_PROJECT_ID=ledger-493222
```

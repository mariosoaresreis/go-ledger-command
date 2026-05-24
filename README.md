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



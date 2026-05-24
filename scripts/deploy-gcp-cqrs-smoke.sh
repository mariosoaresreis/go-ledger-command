#!/usr/bin/env bash
set -euo pipefail

# Deploy a full CQRS smoke stack on GKE and verify command -> query projection.
#
# It deploys, in order:
# 1) GKE cluster (if missing)
# 2) Postgres + Redpanda (shared infra)
# 3) ledger-command + ledger-query
# 4) End-to-end smoke test
#
# Usage examples:
#   ./scripts/deploy-gcp-cqrs-smoke.sh --project-id ledger-493222
#   ./scripts/deploy-gcp-cqrs-smoke.sh --project-id ledger-493222 --skip-build \
#      --command-image us-central1-docker.pkg.dev/ledger-493222/ledger/ledger-command:tag \
#      --query-image us-central1-docker.pkg.dev/ledger-493222/ledger/ledger-query:tag

PROJECT_ID=""
REGION="us-central1"
CLUSTER_NAME="ledger-cqrs-dev"
NAMESPACE="ledger"
REPOSITORY="ledger"
ARTIFACT_REGION="us-central1"
TAG="smoke-$(date +%Y%m%d%H%M%S)"
SKIP_BUILD=false
COMMAND_IMAGE=""
QUERY_IMAGE=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --project-id)
      PROJECT_ID="$2"
      shift 2
      ;;
    --region)
      REGION="$2"
      shift 2
      ;;
    --cluster-name)
      CLUSTER_NAME="$2"
      shift 2
      ;;
    --namespace)
      NAMESPACE="$2"
      shift 2
      ;;
    --artifact-region)
      ARTIFACT_REGION="$2"
      shift 2
      ;;
    --repository)
      REPOSITORY="$2"
      shift 2
      ;;
    --tag)
      TAG="$2"
      shift 2
      ;;
    --skip-build)
      SKIP_BUILD=true
      shift
      ;;
    --command-image)
      COMMAND_IMAGE="$2"
      shift 2
      ;;
    --query-image)
      QUERY_IMAGE="$2"
      shift 2
      ;;
    -h|--help)
      sed -n '1,70p' "$0"
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

if [[ -z "$PROJECT_ID" ]]; then
  echo "--project-id is required" >&2
  exit 1
fi

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
QUERY_REPO="${QUERY_REPO_PATH:-$ROOT_DIR/../go-ledger-query}"

if [[ ! -d "$QUERY_REPO" ]]; then
  echo "Query repository not found: $QUERY_REPO" >&2
  echo "Set QUERY_REPO_PATH=/absolute/path/to/go-ledger-query" >&2
  exit 1
fi

if [[ -z "$COMMAND_IMAGE" ]]; then
  COMMAND_IMAGE="${ARTIFACT_REGION}-docker.pkg.dev/${PROJECT_ID}/${REPOSITORY}/ledger-command:${TAG}"
fi
if [[ -z "$QUERY_IMAGE" ]]; then
  QUERY_IMAGE="${ARTIFACT_REGION}-docker.pkg.dev/${PROJECT_ID}/${REPOSITORY}/ledger-query:${TAG}"
fi

echo "==> Target"
echo "project=$PROJECT_ID region=$REGION cluster=$CLUSTER_NAME namespace=$NAMESPACE"
echo "command_image=$COMMAND_IMAGE"
echo "query_image=$QUERY_IMAGE"

echo "==> Ensure GKE cluster exists"
if ! gcloud container clusters describe "$CLUSTER_NAME" --region "$REGION" --project "$PROJECT_ID" >/dev/null 2>&1; then
  gcloud container clusters create "$CLUSTER_NAME" \
    --project "$PROJECT_ID" \
    --region "$REGION" \
    --machine-type e2-standard-2 \
    --num-nodes 1 \
    --disk-size 50 \
    --workload-pool "${PROJECT_ID}.svc.id.goog" \
    --quiet
fi

echo "==> Configure kubectl context"
gcloud container clusters get-credentials "$CLUSTER_NAME" --region "$REGION" --project "$PROJECT_ID" >/dev/null

if [[ "$SKIP_BUILD" == false ]]; then
  echo "==> Build and push images"
  gcloud auth configure-docker "${ARTIFACT_REGION}-docker.pkg.dev" --quiet >/dev/null
  docker build -t "$COMMAND_IMAGE" "$ROOT_DIR"
  docker push "$COMMAND_IMAGE"
  docker build -t "$QUERY_IMAGE" "$QUERY_REPO"
  docker push "$QUERY_IMAGE"
fi

echo "==> Deploy shared infra and services"
DOLLAR='$'
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Namespace
metadata:
  name: ${NAMESPACE}
---
apiVersion: v1
kind: Secret
metadata:
  name: db-creds
  namespace: ${NAMESPACE}
type: Opaque
stringData:
  POSTGRES_USER: ledger
  POSTGRES_PASSWORD: ledger
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: postgres
  namespace: ${NAMESPACE}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: postgres
  template:
    metadata:
      labels:
        app: postgres
    spec:
      containers:
        - name: postgres
          image: postgres:16-alpine
          ports:
            - containerPort: 5432
          env:
            - name: POSTGRES_USER
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: POSTGRES_USER
            - name: POSTGRES_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: POSTGRES_PASSWORD
            - name: POSTGRES_DB
              value: postgres
          readinessProbe:
            exec:
              command: ["sh", "-c", "pg_isready -U ${DOLLAR}POSTGRES_USER"]
            initialDelaySeconds: 10
            periodSeconds: 5
---
apiVersion: v1
kind: Service
metadata:
  name: postgres
  namespace: ${NAMESPACE}
spec:
  selector:
    app: postgres
  ports:
    - name: pg
      port: 5432
      targetPort: 5432
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: redpanda
  namespace: ${NAMESPACE}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: redpanda
  template:
    metadata:
      labels:
        app: redpanda
    spec:
      containers:
        - name: redpanda
          image: docker.redpanda.com/redpandadata/redpanda:v24.1.10
          args:
            - redpanda
            - start
            - --overprovisioned
            - --smp
            - "1"
            - --memory
            - "512M"
            - --reserve-memory
            - "0M"
            - --node-id
            - "0"
            - --check=false
            - --kafka-addr
            - PLAINTEXT://0.0.0.0:9092
            - --advertise-kafka-addr
            - PLAINTEXT://redpanda.${NAMESPACE}.svc.cluster.local:9092
          ports:
            - containerPort: 9092
          readinessProbe:
            tcpSocket:
              port: 9092
            initialDelaySeconds: 10
            periodSeconds: 5
---
apiVersion: v1
kind: Service
metadata:
  name: redpanda
  namespace: ${NAMESPACE}
spec:
  selector:
    app: redpanda
  ports:
    - name: kafka
      port: 9092
      targetPort: 9092
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ledger-command
  namespace: ${NAMESPACE}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: ledger-command
  template:
    metadata:
      labels:
        app: ledger-command
    spec:
      containers:
        - name: app
          image: ${COMMAND_IMAGE}
          imagePullPolicy: Always
          ports:
            - containerPort: 8080
          env:
            - name: DATABASE_URL
              value: postgres://ledger:ledger@postgres.${NAMESPACE}.svc.cluster.local:5432/ledger_command?sslmode=disable
            - name: KAFKA_BROKER
              value: redpanda.${NAMESPACE}.svc.cluster.local:9092
            - name: GIN_MODE
              value: release
            - name: PORT
              value: "8080"
            - name: OTEL_ENABLED
              value: "false"
          readinessProbe:
            httpGet:
              path: /ready
              port: 8080
            initialDelaySeconds: 8
            periodSeconds: 5
          livenessProbe:
            httpGet:
              path: /health
              port: 8080
            initialDelaySeconds: 15
            periodSeconds: 10
---
apiVersion: v1
kind: Service
metadata:
  name: ledger-command
  namespace: ${NAMESPACE}
spec:
  selector:
    app: ledger-command
  ports:
    - name: http
      port: 80
      targetPort: 8080
  # MVP-only: expose swagger/API publicly for quick validation.
  # Production: switch to ClusterIP and put behind authenticated ingress.
  type: LoadBalancer
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ledger-query
  namespace: ${NAMESPACE}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: ledger-query
  template:
    metadata:
      labels:
        app: ledger-query
    spec:
      containers:
        - name: app
          image: ${QUERY_IMAGE}
          imagePullPolicy: Always
          ports:
            - containerPort: 8081
          env:
            - name: DATABASE_URL
              value: postgres://ledger:ledger@postgres.${NAMESPACE}.svc.cluster.local:5432/ledger_query?sslmode=disable
            - name: KAFKA_BROKER
              value: redpanda.${NAMESPACE}.svc.cluster.local:9092
            - name: GIN_MODE
              value: release
            - name: PORT
              value: "8081"
          readinessProbe:
            httpGet:
              path: /ready
              port: 8081
            initialDelaySeconds: 8
            periodSeconds: 5
          livenessProbe:
            httpGet:
              path: /health
              port: 8081
            initialDelaySeconds: 15
            periodSeconds: 10
---
apiVersion: v1
kind: Service
metadata:
  name: ledger-query
  namespace: ${NAMESPACE}
spec:
  selector:
    app: ledger-query
  ports:
    - name: http
      port: 80
      targetPort: 8081
  # MVP-only: expose swagger/API publicly for quick validation.
  # Production: switch to ClusterIP and put behind authenticated ingress.
  type: LoadBalancer
EOF

kubectl -n "$NAMESPACE" rollout status deploy/postgres --timeout=240s
kubectl -n "$NAMESPACE" rollout status deploy/redpanda --timeout=240s

PG_POD="$(kubectl -n "$NAMESPACE" get pod -l app=postgres -o jsonpath='{.items[0].metadata.name}')"

# Initialize both databases and schemas used by the smoke workflow.
kubectl -n "$NAMESPACE" exec "$PG_POD" -- psql -U ledger -d postgres -tc "SELECT 1 FROM pg_database WHERE datname='ledger_command'" | grep -q 1 \
  || kubectl -n "$NAMESPACE" exec "$PG_POD" -- psql -U ledger -d postgres -c "CREATE DATABASE ledger_command;"
kubectl -n "$NAMESPACE" exec "$PG_POD" -- psql -U ledger -d postgres -tc "SELECT 1 FROM pg_database WHERE datname='ledger_query'" | grep -q 1 \
  || kubectl -n "$NAMESPACE" exec "$PG_POD" -- psql -U ledger -d postgres -c "CREATE DATABASE ledger_query;"

cat "$ROOT_DIR/migrations/001_init.sql" | kubectl -n "$NAMESPACE" exec -i "$PG_POD" -- psql -U ledger -d ledger_command
cat "$ROOT_DIR/migrations/002_outbox.sql" | kubectl -n "$NAMESPACE" exec -i "$PG_POD" -- psql -U ledger -d ledger_command
cat "$QUERY_REPO/migrations/001_init.sql" | kubectl -n "$NAMESPACE" exec -i "$PG_POD" -- psql -U ledger -d ledger_query

kubectl -n "$NAMESPACE" rollout status deploy/ledger-command --timeout=240s
kubectl -n "$NAMESPACE" rollout status deploy/ledger-query --timeout=240s

echo "==> Run end-to-end smoke"
kubectl -n "$NAMESPACE" port-forward svc/ledger-command 18080:80 >/tmp/ledger-command-pf.log 2>&1 &
PF1=$!
kubectl -n "$NAMESPACE" port-forward svc/ledger-query 18081:80 >/tmp/ledger-query-pf.log 2>&1 &
PF2=$!
cleanup() {
  kill "$PF1" "$PF2" >/dev/null 2>&1 || true
}
trap cleanup EXIT

for _ in $(seq 1 25); do
  curl -sf http://127.0.0.1:18080/health >/dev/null && curl -sf http://127.0.0.1:18081/health >/dev/null && break
  sleep 2
done

OWNER1="$(uuidgen)"
OWNER2="$(uuidgen)"
ACC1_JSON="$(curl -sS -X POST http://127.0.0.1:18080/v1/accounts -H 'Content-Type: application/json' -d "{\"owner_id\":\"$OWNER1\",\"currency\":\"USD\"}")"
ACC2_JSON="$(curl -sS -X POST http://127.0.0.1:18080/v1/accounts -H 'Content-Type: application/json' -d "{\"owner_id\":\"$OWNER2\",\"currency\":\"USD\"}")"
ACC1_ID="$(printf '%s' "$ACC1_JSON" | python3 -c 'import sys,json; print(json.load(sys.stdin)["account_id"])')"
ACC2_ID="$(printf '%s' "$ACC2_JSON" | python3 -c 'import sys,json; print(json.load(sys.stdin)["account_id"])')"

# Seed debit balance to keep the smoke path deterministic.
kubectl -n "$NAMESPACE" exec "$PG_POD" -- psql -U ledger -d ledger_command -c "UPDATE accounts SET balance = 1000 WHERE id = '$ACC1_ID';" >/dev/null

TX_KEY="smoke-$(date +%s)"
TX_JSON="$(curl -sS -X POST http://127.0.0.1:18080/v1/transactions -H 'Content-Type: application/json' -d "{\"idempotency_key\":\"$TX_KEY\",\"debit_account_id\":\"$ACC1_ID\",\"credit_account_id\":\"$ACC2_ID\",\"amount\":\"100.00\",\"currency\":\"USD\",\"description\":\"gcp-smoke\"}")"
TX_ID="$(printf '%s' "$TX_JSON" | python3 -c 'import sys,json; print(json.load(sys.stdin)["transaction_id"])')"

FOUND="no"
for _ in $(seq 1 30); do
  CODE="$(curl -sS -o /tmp/query_tx.json -w '%{http_code}' "http://127.0.0.1:18081/v1/transactions/$TX_ID" || true)"
  if [[ "$CODE" == "200" ]]; then
    FOUND="yes"
    break
  fi
  sleep 2
done

if [[ "$FOUND" != "yes" ]]; then
  echo "Smoke failed: transaction not found in query side" >&2
  cat /tmp/query_tx.json >&2 || true
  exit 1
fi

QUERY_TX="$(cat /tmp/query_tx.json)"

echo "==> Smoke passed"
echo "account_debit=$ACC1_ID"
echo "account_credit=$ACC2_ID"
echo "transaction_id=$TX_ID"
echo "command_tx=$TX_JSON"
echo "query_tx=$QUERY_TX"



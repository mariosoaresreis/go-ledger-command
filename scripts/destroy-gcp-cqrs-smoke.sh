#!/usr/bin/env bash
set -euo pipefail

# Destroy the GKE smoke environment created for CQRS end-to-end validation.
#
# Usage:
#   ./scripts/destroy-gcp-cqrs-smoke.sh --project-id ledger-493222

PROJECT_ID=""
REGION="us-central1"
CLUSTER_NAME="ledger-cqrs-dev"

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
    -h|--help)
      sed -n '1,40p' "$0"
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

echo "==> Deleting cluster if it exists"
if gcloud container clusters describe "$CLUSTER_NAME" --region "$REGION" --project "$PROJECT_ID" >/dev/null 2>&1; then
  gcloud container clusters delete "$CLUSTER_NAME" --region "$REGION" --project "$PROJECT_ID" --quiet
  echo "Deleted cluster: $CLUSTER_NAME"
else
  echo "Cluster not found, nothing to delete: $CLUSTER_NAME"
fi


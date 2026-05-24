#!/usr/bin/env bash
set -euo pipefail

# Deploy ledger-query on GCP/GKE from the command repository.
# Usage:
#   ./scripts/deploy-gcp-query.sh --var-file terraform/gcp/envs/prod/terraform.tfvars
#   ./scripts/deploy-gcp-query.sh --var-file terraform/gcp/envs/prod/terraform.tfvars --query-image us-central1-docker.pkg.dev/...:sha

VAR_FILE=""
QUERY_IMAGE=""
PLAN_ONLY=false
AUTO_APPROVE=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --var-file)
      VAR_FILE="$2"
      shift 2
      ;;
    --query-image)
      QUERY_IMAGE="$2"
      shift 2
      ;;
    --plan-only)
      PLAN_ONLY=true
      shift
      ;;
    --auto-approve)
      AUTO_APPROVE=true
      shift
      ;;
    -h|--help)
      sed -n '1,20p' "$0"
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TF_DIR="$ROOT_DIR/terraform/gcp/envs/prod"

if [[ -z "$VAR_FILE" ]]; then
  VAR_FILE="$TF_DIR/terraform.tfvars"
fi

if [[ ! -f "$VAR_FILE" ]]; then
  echo "Var file not found: $VAR_FILE" >&2
  echo "Copy $TF_DIR/terraform.tfvars.example to $VAR_FILE and edit values." >&2
  exit 1
fi

PLAN_ARGS=("-var-file=$VAR_FILE")
if [[ -n "$QUERY_IMAGE" ]]; then
  PLAN_ARGS+=("-var=query_image=$QUERY_IMAGE")
fi

echo "==> terraform init"
terraform -chdir="$TF_DIR" init

echo "==> terraform plan"
terraform -chdir="$TF_DIR" plan "${PLAN_ARGS[@]}"

if [[ "$PLAN_ONLY" == true ]]; then
  exit 0
fi

echo "==> terraform apply"
if [[ "$AUTO_APPROVE" == true ]]; then
  terraform -chdir="$TF_DIR" apply -auto-approve "${PLAN_ARGS[@]}"
else
  terraform -chdir="$TF_DIR" apply "${PLAN_ARGS[@]}"
fi


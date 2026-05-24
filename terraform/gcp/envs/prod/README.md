# GCP Query Deployment

This Terraform stack deploys the CQRS read side (`ledger-query`) to an existing GKE cluster.

It assumes:
- command and query services share the same GCP environment
- Kafka is already available and shared (`kafka_broker` variable)
- query PostgreSQL database already exists and is reachable from GKE (`query_database_url` variable)

## Files

- `main.tf`: Kubernetes deployment, service, HPA, PDB, optional ingress
- `terraform.tfvars.example`: sample variables

## Usage

```bash
cd /home/bat/projects/go/ledger-command/terraform/gcp/envs/prod
cp terraform.tfvars.example terraform.tfvars
# edit terraform.tfvars
terraform init
terraform plan -var-file=terraform.tfvars
terraform apply -var-file=terraform.tfvars
```

## Notes

- `query_image` should point to a pushed Artifact Registry image.
- `kafka_broker` should be the same broker/bootstrap endpoint used by command side.
- `query_database_url` is stored in a Kubernetes secret by Terraform.
- When `create_ingress = true`, set `query_host` for host-based routing.
- Set `ingress_pre_shared_cert` only if you already created a GCP pre-shared certificate; otherwise leave it empty.



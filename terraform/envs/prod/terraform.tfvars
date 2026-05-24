# terraform/envs/prod/terraform.tfvars
aws_region = "us-east-1"
project    = "ledger-command"
env        = "prod"
vpc_cidr   = "10.0.0.0/16"

# EKS
k8s_version   = "1.30"
instance_type = "t3.medium"
node_min      = 2
node_max      = 6
node_desired  = 3

# RDS
db_instance_class   = "db.t3.medium"
db_storage          = 100
db_multi_az         = true
db_backup_retention = 7

# MSK
msk_instance_type = "kafka.m5.large"
msk_broker_count  = 3
msk_volume_gb     = 100

# App
replicas  = 3
image_tag = "latest" # overridden by deploy.sh --tag <sha>

# Query app (CQRS read side)
query_enabled   = true
query_replicas  = 2
query_image_tag = "latest"
query_db_name   = "ledger_query"


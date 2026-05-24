# terraform/envs/prod/main.tf
# Root module for the command-service production environment.
# One apply creates everything: VPC → EKS → RDS → MSK → K8s resources.

terraform {
  required_version = ">= 1.7"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.30"
    }
    helm = {
      source  = "hashicorp/helm"
      version = "~> 2.14"
    }
    tls = {
      source  = "hashicorp/tls"
      version = "~> 4.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.6"
    }
  }

  backend "s3" {
    bucket         = "ledger-command-tfstate"
    key            = "prod/terraform.tfstate"
    region         = "us-east-1"
    encrypt        = true
    dynamodb_table = "ledger-command-tflock"
  }
}

# Variables
variable "aws_region" {
  type    = string
  default = "us-east-1"
}

variable "project" {
  type    = string
  default = "ledger-command"
}

variable "env" {
  type    = string
  default = "prod"
}

variable "vpc_cidr" {
  type    = string
  default = "10.0.0.0/16"
}

variable "image_tag" {
  type    = string
  default = "latest"
}

variable "replicas" {
  type    = number
  default = 3
}

variable "query_enabled" {
  type    = bool
  default = true
}

variable "query_image_tag" {
  type    = string
  default = "latest"
}

variable "query_replicas" {
  type    = number
  default = 2
}

variable "query_db_name" {
  type    = string
  default = "ledger_query"
}

# EKS
variable "k8s_version" {
  type    = string
  default = "1.30"
}

variable "instance_type" {
  type    = string
  default = "t3.medium"
}

variable "node_min" {
  type    = number
  default = 2
}

variable "node_max" {
  type    = number
  default = 6
}

variable "node_desired" {
  type    = number
  default = 3
}

# RDS
variable "db_instance_class" {
  type    = string
  default = "db.t3.medium"
}

variable "db_storage" {
  type    = number
  default = 100
}

variable "db_multi_az" {
  type    = bool
  default = true
}

variable "db_backup_retention" {
  type    = number
  default = 7
}

# MSK
variable "msk_instance_type" {
  type    = string
  default = "kafka.m5.large"
}

variable "msk_broker_count" {
  type    = number
  default = 3
}

variable "msk_volume_gb" {
  type    = number
  default = 100
}

locals {
  name = "${var.project}-${var.env}"
  azs  = ["${var.aws_region}a", "${var.aws_region}b", "${var.aws_region}c"]
  tags = {
    Project     = var.project
    Environment = var.env
    ManagedBy   = "terraform"
  }
}

data "aws_caller_identity" "current" {}

# Providers
provider "aws" {
  region = var.aws_region

  default_tags {
    tags = local.tags
  }
}

provider "kubernetes" {
  host                   = module.eks.cluster_endpoint
  cluster_ca_certificate = base64decode(module.eks.cluster_ca)

  exec {
    api_version = "client.authentication.k8s.io/v1beta1"
    command     = "aws"
    args = [
      "eks",
      "get-token",
      "--cluster-name",
      module.eks.cluster_name,
      "--region",
      var.aws_region,
    ]
  }
}

provider "helm" {
  kubernetes {
    host                   = module.eks.cluster_endpoint
    cluster_ca_certificate = base64decode(module.eks.cluster_ca)

    exec {
      api_version = "client.authentication.k8s.io/v1beta1"
      command     = "aws"
      args = [
        "eks",
        "get-token",
        "--cluster-name",
        module.eks.cluster_name,
        "--region",
        var.aws_region,
      ]
    }
  }
}

# Remote state backend bootstrap (run once manually if needed)
resource "aws_s3_bucket" "tfstate" {
  bucket        = "ledger-command-tfstate"
  force_destroy = false
}

resource "aws_s3_bucket_versioning" "tfstate" {
  bucket = aws_s3_bucket.tfstate.id

  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "tfstate" {
  bucket = aws_s3_bucket.tfstate.id

  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_dynamodb_table" "tflock" {
  name         = "ledger-command-tflock"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "LockID"

  attribute {
    name = "LockID"
    type = "S"
  }
}

# ECR (command)
resource "aws_ecr_repository" "this" {
  name                 = local.name
  image_tag_mutability = "MUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }

  encryption_configuration {
    encryption_type = "AES256"
  }
}

resource "aws_ecr_lifecycle_policy" "this" {
  repository = aws_ecr_repository.this.name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      description  = "Keep last 20 images"
      selection = {
        tagStatus   = "any"
        countType   = "imageCountMoreThan"
        countNumber = 20
      }
      action = {
        type = "expire"
      }
    }]
  })
}

# ECR (query)
resource "aws_ecr_repository" "query" {
  count                = var.query_enabled ? 1 : 0
  name                 = "${local.name}-query"
  image_tag_mutability = "MUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }

  encryption_configuration {
    encryption_type = "AES256"
  }
}

resource "aws_ecr_lifecycle_policy" "query" {
  count      = var.query_enabled ? 1 : 0
  repository = aws_ecr_repository.query[0].name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      description  = "Keep last 20 images"
      selection = {
        tagStatus   = "any"
        countType   = "imageCountMoreThan"
        countNumber = 20
      }
      action = {
        type = "expire"
      }
    }]
  })
}

# VPC
module "vpc" {
  source = "../../modules/vpc"
  name   = local.name
  cidr   = var.vpc_cidr
  azs    = local.azs
  tags   = local.tags
}

# EKS
module "eks" {
  source          = "../../modules/eks"
  cluster_name    = local.name
  k8s_version     = var.k8s_version
  vpc_id          = module.vpc.vpc_id
  private_subnets = module.vpc.private_subnets
  instance_type   = var.instance_type
  node_min        = var.node_min
  node_max        = var.node_max
  node_desired    = var.node_desired
  tags            = local.tags
}

# RDS (command)
module "rds" {
  source            = "../../modules/rds"
  identifier        = "${local.name}-postgres"
  vpc_id            = module.vpc.vpc_id
  db_subnets        = module.vpc.db_subnets
  allowed_sg_ids    = []
  instance_class    = var.db_instance_class
  allocated_storage = var.db_storage
  multi_az          = var.db_multi_az
  backup_retention  = var.db_backup_retention
  db_name           = "ledger_command"
  tags              = local.tags
}

# RDS (query)
module "rds_query" {
  count             = var.query_enabled ? 1 : 0
  source            = "../../modules/rds"
  identifier        = "${local.name}-postgres-query"
  vpc_id            = module.vpc.vpc_id
  db_subnets        = module.vpc.db_subnets
  allowed_sg_ids    = []
  instance_class    = var.db_instance_class
  allocated_storage = var.db_storage
  multi_az          = var.db_multi_az
  backup_retention  = var.db_backup_retention
  db_name           = var.query_db_name
  tags              = local.tags
}

# MSK
module "msk" {
  source          = "../../modules/msk"
  name            = "${local.name}-kafka"
  instance_type   = var.msk_instance_type
  broker_count    = var.msk_broker_count
  volume_gb       = var.msk_volume_gb
  vpc_id          = module.vpc.vpc_id
  private_subnets = module.vpc.private_subnets
  allowed_cidrs   = [var.vpc_cidr]
  tags            = local.tags
}

# IRSA for command pod
resource "aws_iam_policy" "app_secrets" {
  name = "${local.name}-app-secrets"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["secretsmanager:GetSecretValue", "secretsmanager:DescribeSecret"]
      Resource = [module.rds.secret_arn, module.msk.secret_arn]
    }]
  })
}

resource "aws_iam_role" "app" {
  name = "${local.name}-app-irsa"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = module.eks.oidc_provider_arn }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = {
        StringEquals = {
          "${replace(module.eks.oidc_provider_url, "https://", "")}:sub" = "system:serviceaccount:ledger:ledger-command"
        }
      }
    }]
  })
  tags = local.tags
}

resource "aws_iam_role_policy_attachment" "app_secrets" {
  role       = aws_iam_role.app.name
  policy_arn = aws_iam_policy.app_secrets.arn
}

# IRSA for query pod
resource "aws_iam_policy" "query_secrets" {
  count = var.query_enabled ? 1 : 0
  name  = "${local.name}-query-secrets"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["secretsmanager:GetSecretValue", "secretsmanager:DescribeSecret"]
      Resource = [module.rds_query[0].secret_arn, module.msk.secret_arn]
    }]
  })
}

resource "aws_iam_role" "query" {
  count = var.query_enabled ? 1 : 0
  name  = "${local.name}-query-irsa"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = module.eks.oidc_provider_arn }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = {
        StringEquals = {
          "${replace(module.eks.oidc_provider_url, "https://", "")}:sub" = "system:serviceaccount:ledger:ledger-query"
        }
      }
    }]
  })
  tags = local.tags
}

resource "aws_iam_role_policy_attachment" "query_secrets" {
  count      = var.query_enabled ? 1 : 0
  role       = aws_iam_role.query[0].name
  policy_arn = aws_iam_policy.query_secrets[0].arn
}

# Kubernetes resources
resource "kubernetes_namespace" "ledger" {
  metadata {
    name = "ledger"
  }

  depends_on = [module.eks]
}

# External Secrets Operator
resource "helm_release" "eso" {
  name             = "external-secrets"
  repository       = "https://charts.external-secrets.io"
  chart            = "external-secrets"
  namespace        = "external-secrets"
  create_namespace = true
  version          = "0.9.19"

  set {
    name  = "installCRDs"
    value = "true"
  }

  depends_on = [module.eks]
}

resource "kubernetes_service_account" "app" {
  metadata {
    name      = "ledger-command"
    namespace = "ledger"
    annotations = {
      "eks.amazonaws.com/role-arn" = aws_iam_role.app.arn
    }
  }

  depends_on = [kubernetes_namespace.ledger]
}

resource "kubernetes_service_account" "query" {
  count = var.query_enabled ? 1 : 0

  metadata {
    name      = "ledger-query"
    namespace = "ledger"
    annotations = {
      "eks.amazonaws.com/role-arn" = aws_iam_role.query[0].arn
    }
  }

  depends_on = [kubernetes_namespace.ledger]
}

resource "kubernetes_manifest" "secret_store" {
  manifest = {
    apiVersion = "external-secrets.io/v1beta1"
    kind       = "ClusterSecretStore"
    metadata = {
      name = "aws-secretsmanager"
    }
    spec = {
      provider = {
        aws = {
          service = "SecretsManager"
          region  = var.aws_region
          auth = {
            jwt = {
              serviceAccountRef = {
                name      = "ledger-command"
                namespace = "ledger"
              }
            }
          }
        }
      }
    }
  }

  depends_on = [helm_release.eso, kubernetes_service_account.app]
}

resource "kubernetes_manifest" "app_external_secret" {
  manifest = {
    apiVersion = "external-secrets.io/v1beta1"
    kind       = "ExternalSecret"
    metadata = {
      name      = "ledger-command"
      namespace = "ledger"
    }
    spec = {
      refreshInterval = "5m"
      secretStoreRef = {
        name = "aws-secretsmanager"
        kind = "ClusterSecretStore"
      }
      target = {
        name           = "ledger-command-secrets"
        creationPolicy = "Owner"
      }
      data = [
        {
          secretKey = "DATABASE_URL"
          remoteRef = {
            key      = module.rds.secret_arn
            property = "url"
          }
        },
        {
          secretKey = "KAFKA_BROKER"
          remoteRef = {
            key      = module.msk.secret_arn
            property = "bootstrap_brokers"
          }
        },
      ]
    }
  }

  depends_on = [kubernetes_manifest.secret_store]
}

resource "kubernetes_manifest" "query_secret_store" {
  count = var.query_enabled ? 1 : 0

  manifest = {
    apiVersion = "external-secrets.io/v1beta1"
    kind       = "ClusterSecretStore"
    metadata = {
      name = "aws-secretsmanager-query"
    }
    spec = {
      provider = {
        aws = {
          service = "SecretsManager"
          region  = var.aws_region
          auth = {
            jwt = {
              serviceAccountRef = {
                name      = "ledger-query"
                namespace = "ledger"
              }
            }
          }
        }
      }
    }
  }

  depends_on = [helm_release.eso, kubernetes_service_account.query]
}

resource "kubernetes_manifest" "query_external_secret" {
  count = var.query_enabled ? 1 : 0

  manifest = {
    apiVersion = "external-secrets.io/v1beta1"
    kind       = "ExternalSecret"
    metadata = {
      name      = "ledger-query"
      namespace = "ledger"
    }
    spec = {
      refreshInterval = "5m"
      secretStoreRef = {
        name = "aws-secretsmanager-query"
        kind = "ClusterSecretStore"
      }
      target = {
        name           = "ledger-query-secrets"
        creationPolicy = "Owner"
      }
      data = [
        {
          secretKey = "DATABASE_URL"
          remoteRef = {
            key      = module.rds_query[0].secret_arn
            property = "url"
          }
        },
        {
          secretKey = "KAFKA_BROKER"
          remoteRef = {
            key      = module.msk.secret_arn
            property = "bootstrap_brokers"
          }
        },
      ]
    }
  }

  depends_on = [kubernetes_manifest.query_secret_store]
}

resource "kubernetes_deployment" "app" {
  metadata {
    name      = "ledger-command"
    namespace = "ledger"
    labels = {
      app = "ledger-command"
    }
  }

  spec {
    replicas = var.replicas

    selector {
      match_labels = {
        app = "ledger-command"
      }
    }

    strategy {
      type = "RollingUpdate"

      rolling_update {
        max_surge       = "25%"
        max_unavailable = "0"
      }
    }

    template {
      metadata {
        labels = {
          app = "ledger-command"
        }
      }

      spec {
        service_account_name = kubernetes_service_account.app.metadata[0].name

        container {
          name  = "ledger-command"
          image = "${aws_ecr_repository.this.repository_url}:${var.image_tag}"

          port {
            container_port = 8080
          }

          env_from {
            secret_ref {
              name = "ledger-command-secrets"
            }
          }

          env {
            name  = "PORT"
            value = "8080"
          }

          env {
            name  = "GIN_MODE"
            value = "release"
          }

          resources {
            requests = {
              cpu    = "200m"
              memory = "256Mi"
            }
            limits = {
              cpu    = "1000m"
              memory = "512Mi"
            }
          }

          liveness_probe {
            http_get {
              path = "/health"
              port = 8080
            }
            initial_delay_seconds = 15
            period_seconds        = 10
          }

          readiness_probe {
            http_get {
              path = "/ready"
              port = 8080
            }
            initial_delay_seconds = 5
            period_seconds        = 5
          }
        }

        topology_spread_constraint {
          max_skew           = 1
          topology_key       = "topology.kubernetes.io/zone"
          when_unsatisfiable = "DoNotSchedule"

          label_selector {
            match_labels = {
              app = "ledger-command"
            }
          }
        }
      }
    }
  }

  depends_on = [kubernetes_manifest.app_external_secret]
}

resource "kubernetes_deployment" "query" {
  count = var.query_enabled ? 1 : 0

  metadata {
    name      = "ledger-query"
    namespace = "ledger"
    labels = {
      app = "ledger-query"
    }
  }

  spec {
    replicas = var.query_replicas

    selector {
      match_labels = {
        app = "ledger-query"
      }
    }

    strategy {
      type = "RollingUpdate"

      rolling_update {
        max_surge       = "25%"
        max_unavailable = "0"
      }
    }

    template {
      metadata {
        labels = {
          app = "ledger-query"
        }
      }

      spec {
        service_account_name = kubernetes_service_account.query[0].metadata[0].name

        container {
          name  = "ledger-query"
          image = "${aws_ecr_repository.query[0].repository_url}:${var.query_image_tag}"

          port {
            container_port = 8081
          }

          env_from {
            secret_ref {
              name = "ledger-query-secrets"
            }
          }

          env {
            name  = "PORT"
            value = "8081"
          }

          env {
            name  = "GIN_MODE"
            value = "release"
          }

          resources {
            requests = {
              cpu    = "200m"
              memory = "256Mi"
            }
            limits = {
              cpu    = "1000m"
              memory = "512Mi"
            }
          }

          liveness_probe {
            http_get {
              path = "/health"
              port = 8081
            }
            initial_delay_seconds = 15
            period_seconds        = 10
          }

          readiness_probe {
            http_get {
              path = "/ready"
              port = 8081
            }
            initial_delay_seconds = 5
            period_seconds        = 5
          }
        }
      }
    }
  }

  depends_on = [kubernetes_manifest.query_external_secret]
}

resource "kubernetes_service" "app" {
  metadata {
    name      = "ledger-command"
    namespace = "ledger"
  }

  spec {
    selector = {
      app = "ledger-command"
    }

    port {
      port        = 80
      target_port = 8080
      protocol    = "TCP"
    }

    type = "ClusterIP"
  }
}

resource "kubernetes_service" "query" {
  count = var.query_enabled ? 1 : 0

  metadata {
    name      = "ledger-query"
    namespace = "ledger"
  }

  spec {
    selector = {
      app = "ledger-query"
    }

    port {
      port        = 80
      target_port = 8081
      protocol    = "TCP"
    }

    type = "ClusterIP"
  }
}

resource "kubernetes_ingress_v1" "app" {
  metadata {
    name      = "ledger-command"
    namespace = "ledger"
    annotations = {
      "kubernetes.io/ingress.class"                = "alb"
      "alb.ingress.kubernetes.io/scheme"           = "internet-facing"
      "alb.ingress.kubernetes.io/target-type"      = "ip"
      "alb.ingress.kubernetes.io/healthcheck-path" = "/health"
      "alb.ingress.kubernetes.io/listen-ports"     = "[{\"HTTP\":80},{\"HTTPS\":443}]"
      "alb.ingress.kubernetes.io/ssl-redirect"     = "443"
    }
  }

  spec {
    rule {
      http {
        path {
          path      = "/"
          path_type = "Prefix"

          backend {
            service {
              name = "ledger-command"
              port {
                number = 80
              }
            }
          }
        }
      }
    }
  }

  depends_on = [kubernetes_service.app]
}

resource "kubernetes_horizontal_pod_autoscaler_v2" "app" {
  metadata {
    name      = "ledger-command"
    namespace = "ledger"
  }

  spec {
    scale_target_ref {
      api_version = "apps/v1"
      kind        = "Deployment"
      name        = "ledger-command"
    }

    min_replicas = 2
    max_replicas = 10

    metric {
      type = "Resource"

      resource {
        name = "cpu"

        target {
          type                = "Utilization"
          average_utilization = 70
        }
      }
    }
  }
}

resource "kubernetes_horizontal_pod_autoscaler_v2" "query" {
  count = var.query_enabled ? 1 : 0

  metadata {
    name      = "ledger-query"
    namespace = "ledger"
  }

  spec {
    scale_target_ref {
      api_version = "apps/v1"
      kind        = "Deployment"
      name        = "ledger-query"
    }

    min_replicas = 2
    max_replicas = 10

    metric {
      type = "Resource"

      resource {
        name = "cpu"

        target {
          type                = "Utilization"
          average_utilization = 70
        }
      }
    }
  }
}

resource "kubernetes_pod_disruption_budget_v1" "app" {
  metadata {
    name      = "ledger-command"
    namespace = "ledger"
  }

  spec {
    max_unavailable = "25%"

    selector {
      match_labels = {
        app = "ledger-command"
      }
    }
  }
}

resource "kubernetes_pod_disruption_budget_v1" "query" {
  count = var.query_enabled ? 1 : 0

  metadata {
    name      = "ledger-query"
    namespace = "ledger"
  }

  spec {
    max_unavailable = "25%"

    selector {
      match_labels = {
        app = "ledger-query"
      }
    }
  }
}

# Outputs
output "ecr_url" {
  value = aws_ecr_repository.this.repository_url
}

output "query_ecr_url" {
  value = try(aws_ecr_repository.query[0].repository_url, null)
}

output "eks_cluster_name" {
  value = module.eks.cluster_name
}

output "rds_endpoint" {
  value = module.rds.endpoint
}

output "query_rds_endpoint" {
  value = try(module.rds_query[0].endpoint, null)
}

output "msk_brokers" {
  value = module.msk.bootstrap_brokers
}

output "alb_hostname" {
  description = "ALB DNS - check after deploy"
  value       = "run: kubectl get ingress -n ledger"
}

terraform {
  required_version = ">= 1.7"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.0"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.30"
    }
  }
}

variable "project_id" {
  type = string
}

variable "region" {
  type    = string
  default = "us-central1"
}

variable "gke_cluster_name" {
  type = string
}

variable "gke_cluster_location" {
  type = string
}

variable "namespace" {
  type    = string
  default = "ledger"
}

variable "query_image" {
  type = string
}

variable "query_replicas" {
  type    = number
  default = 2
}

variable "kafka_broker" {
  type = string
}

variable "query_database_url" {
  type      = string
  sensitive = true
}

variable "gin_mode" {
  type    = string
  default = "release"
}

variable "query_port" {
  type    = number
  default = 8081
}

variable "create_ingress" {
  type    = bool
  default = false
}

variable "query_host" {
  type    = string
  default = ""
}

variable "ingress_pre_shared_cert" {
  type    = string
  default = ""
}

locals {
  app_name = "ledger-query"
  labels = {
    app       = local.app_name
    component = "query"
    part_of   = "ledger"
  }
}

provider "google" {
  project = var.project_id
  region  = var.region
}

data "google_client_config" "current" {}

data "google_container_cluster" "target" {
  name     = var.gke_cluster_name
  location = var.gke_cluster_location
  project  = var.project_id
}

provider "kubernetes" {
  host                   = "https://${data.google_container_cluster.target.endpoint}"
  token                  = data.google_client_config.current.access_token
  cluster_ca_certificate = base64decode(data.google_container_cluster.target.master_auth[0].cluster_ca_certificate)
}

resource "kubernetes_namespace" "ledger" {
  metadata {
    name = var.namespace
  }
}

resource "kubernetes_secret" "query_env" {
  metadata {
    name      = "ledger-query-secrets"
    namespace = kubernetes_namespace.ledger.metadata[0].name
  }

  data = {
    DATABASE_URL = var.query_database_url
    KAFKA_BROKER = var.kafka_broker
  }

  type = "Opaque"
}

resource "kubernetes_deployment" "query" {
  metadata {
    name      = local.app_name
    namespace = kubernetes_namespace.ledger.metadata[0].name
    labels    = local.labels
  }

  spec {
    replicas = var.query_replicas

    selector {
      match_labels = local.labels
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
        labels = local.labels
      }

      spec {
        container {
          name  = local.app_name
          image = var.query_image

          port {
            container_port = var.query_port
          }

          env_from {
            secret_ref {
              name = kubernetes_secret.query_env.metadata[0].name
            }
          }

          env {
            name  = "PORT"
            value = tostring(var.query_port)
          }

          env {
            name  = "GIN_MODE"
            value = var.gin_mode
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
              port = var.query_port
            }
            initial_delay_seconds = 20
            period_seconds        = 10
          }

          readiness_probe {
            http_get {
              path = "/ready"
              port = var.query_port
            }
            initial_delay_seconds = 8
            period_seconds        = 5
          }
        }
      }
    }
  }
}

resource "kubernetes_service" "query" {
  metadata {
    name      = local.app_name
    namespace = kubernetes_namespace.ledger.metadata[0].name
    labels    = local.labels
  }

  spec {
    selector = local.labels

    port {
      name        = "http"
      port        = 80
      target_port = var.query_port
      protocol    = "TCP"
    }

    type = "ClusterIP"
  }
}

resource "kubernetes_horizontal_pod_autoscaler_v2" "query" {
  metadata {
    name      = local.app_name
    namespace = kubernetes_namespace.ledger.metadata[0].name
  }

  spec {
    min_replicas = 2
    max_replicas = 10

    scale_target_ref {
      api_version = "apps/v1"
      kind        = "Deployment"
      name        = kubernetes_deployment.query.metadata[0].name
    }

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

resource "kubernetes_pod_disruption_budget_v1" "query" {
  metadata {
    name      = local.app_name
    namespace = kubernetes_namespace.ledger.metadata[0].name
  }

  spec {
    max_unavailable = "25%"

    selector {
      match_labels = local.labels
    }
  }
}

resource "kubernetes_ingress_v1" "query" {
  count = var.create_ingress ? 1 : 0

  metadata {
    name      = local.app_name
    namespace = kubernetes_namespace.ledger.metadata[0].name
    annotations = merge(
      {
        "kubernetes.io/ingress.class" = "gce"
      },
      trimspace(var.ingress_pre_shared_cert) != "" ? {
        "kubernetes.io/ingress.allow-http"          = "false"
        "ingress.gcp.kubernetes.io/pre-shared-cert" = var.ingress_pre_shared_cert
      } : {}
    )
  }

  spec {
    rule {
      host = trimspace(var.query_host) == "" ? null : var.query_host

      http {
        path {
          path      = "/"
          path_type = "Prefix"

          backend {
            service {
              name = kubernetes_service.query.metadata[0].name

              port {
                number = 80
              }
            }
          }
        }
      }
    }
  }
}

output "query_namespace" {
  value = kubernetes_namespace.ledger.metadata[0].name
}

output "query_service" {
  value = kubernetes_service.query.metadata[0].name
}

output "query_deployment" {
  value = kubernetes_deployment.query.metadata[0].name
}




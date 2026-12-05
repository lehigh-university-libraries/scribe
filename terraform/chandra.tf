locals {
  chandra_service_name = "scribe-chandra2-q4"
  chandra_region       = local.ocr_config.chandra.region
  chandra_url = local.is_prod_workspace ? try(google_cloud_run_v2_service.chandra[0].uri, "") : try(
    data.terraform_remote_state.shared_ollama[0].outputs.chandra_service.primary_url, "",
  )
}

# Like Ollama, this GPU service is prod-owned and shared with explicitly
# authorized runtime identities. The dev external OCR identity is excluded.
resource "google_cloud_run_v2_service" "chandra" {
  count    = local.is_prod_workspace ? 1 : 0
  project  = var.project_id
  name     = local.chandra_service_name
  location = local.chandra_region
  ingress  = "INGRESS_TRAFFIC_ALL"

  deletion_protection = false
  scaling {
    min_instance_count = 0
    max_instance_count = 1
  }
  template {
    service_account                  = google_service_account.ocr_compute.email
    execution_environment            = "EXECUTION_ENVIRONMENT_GEN2"
    gpu_zonal_redundancy_disabled    = true
    max_instance_request_concurrency = 1
    timeout                          = "600s"
    node_selector {
      accelerator = "nvidia-l4"
    }
    containers {
      name  = "chandra"
      image = local.ocr_images["chandra"]
      ports {
        container_port = 8080
      }
      resources {
        cpu_idle = false
        limits = {
          cpu              = "8"
          memory           = "32Gi"
          "nvidia.com/gpu" = "1"
        }
      }
      startup_probe {
        period_seconds    = 10
        failure_threshold = 24
        timeout_seconds   = 1
        http_get {
          path = "/health"
          port = 8080
        }
      }
    }
  }
  depends_on = [google_artifact_registry_repository_iam_member.cloud_run_reader]
}

resource "google_cloud_run_v2_service_iam_member" "chandra_invoker" {
  for_each = toset(local.ollama_invoker_gsas)
  project  = var.project_id
  location = local.chandra_region
  name     = local.chandra_service_name
  role     = "roles/run.invoker"
  member   = "serviceAccount:${each.value}"
  depends_on = [
    google_cloud_run_v2_service.chandra,
    google_service_account.app,
    google_service_account.worker,
    google_service_account.onprem,
  ]
}

output "chandra_service" {
  description = "Shared private Chandra OCR 2 endpoint and immutable model alias."
  value = {
    primary_url = local.chandra_url
    audience    = local.chandra_url
    model       = "chandra2-bf16"
  }
}

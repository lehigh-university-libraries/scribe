locals {
  lighton_service_name = "scribe-lightonocr3-1b-q8"
  lighton_region       = local.ocr_config.lighton.region
  lighton_url = local.is_prod_workspace ? try(google_cloud_run_v2_service.lighton[0].uri, "") : try(
    data.terraform_remote_state.shared_ollama[0].outputs.lighton_service.primary_url, "",
  )
}

# Like Ollama, this GPU service is prod-owned and shared with explicitly
# authorized runtime identities. The dev external OCR identity is excluded.
resource "google_cloud_run_v2_service" "lighton" {
  count    = local.is_prod_workspace ? 3 : 0
  project  = var.project_id
  name     = "${local.lighton_service_name}-${count.index + 1}"
  location = local.lighton_region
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
      name  = "lighton"
      image = local.ocr_images["lighton"]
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
        failure_threshold = 90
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

resource "google_cloud_run_v2_service_iam_member" "lighton_invoker" {
  for_each = { for pair in setproduct(["1", "2", "3"], local.ollama_invoker_gsas) : "${pair[0]}|${pair[1]}" => { replica = pair[0], gsa = pair[1] } }
  project  = var.project_id
  location = local.lighton_region
  name     = "${local.lighton_service_name}-${each.value.replica}"
  role     = "roles/run.invoker"
  member   = "serviceAccount:${each.value.gsa}"
  depends_on = [
    google_cloud_run_v2_service.lighton,
    google_service_account.app,
    google_service_account.worker,
    google_service_account.onprem,
  ]
}

output "lighton_service" {
  description = "Shared private LightOnOCR 3 4B endpoint and immutable model alias."
  value = {
    primary_url = local.lighton_url
    audience    = local.lighton_url
    model       = "lightonocr3-4b-bf16"
    replicas    = local.lighton_replica_urls
  }
}

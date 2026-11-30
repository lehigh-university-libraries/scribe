variable "onprem_enabled" {
  description = "Provision the VM inference identity and Compose configuration in prod or dev."
  type        = bool
  default     = false
}

locals {
  # IAM for_each keys must be known before the new account is created.
  onprem_invoker_emails = var.onprem_enabled ? ["vm-${local.name}@${var.project_id}.iam.gserviceaccount.com"] : []
}

variable "cloud_application_enabled" {
  description = "Keep Cloud Run application/worker delivery during cutover. Disable after the VM restore is verified; SQL, backups, secrets, and inference are retained."
  type        = bool
  default     = true
}

variable "onprem_public_base_url" {
  description = "Canonical HTTPS origin served by the VM's existing TLS reverse proxy."
  type        = string
  default     = ""
  validation {
    condition     = var.onprem_public_base_url == "" || can(regex("^https://[a-zA-Z0-9.-]+(:[0-9]+)?$", var.onprem_public_base_url))
    error_message = "Use an HTTPS origin without a path or trailing slash."
  }
}

resource "terraform_data" "onprem_configuration" {
  input = var.onprem_enabled
  lifecycle {
    precondition {
      condition     = !var.onprem_enabled || (contains(["prod", "dev"], terraform.workspace) && var.onprem_public_base_url != "")
      error_message = "On-prem deployment requires prod/dev and onprem_public_base_url."
    }
    precondition {
      condition     = var.cloud_application_enabled || var.onprem_enabled
      error_message = "Provision the on-prem runtime before disabling the cloud application."
    }
  }
}

resource "google_service_account" "onprem" {
  count        = var.onprem_enabled ? 1 : 0
  project      = var.project_id
  account_id   = "vm-${local.name}"
  display_name = "Scribe ${terraform.workspace} on-prem runtime"
}

# Explicitly requested for the external VM. Never key the operator or the
# existing, more privileged Cloud Run identities. This key is sensitive state.
# Rotation is manual: see docs/operations/deployment.md.
resource "google_service_account_key" "onprem" {
  count              = var.onprem_enabled ? 1 : 0
  service_account_id = google_service_account.onprem[0].name
}

resource "google_secret_manager_secret_iam_member" "onprem_bootstrap" {
  for_each  = var.onprem_enabled ? { for key, path in local.bootstrap_paths : key => path if key != "database" } : {}
  project   = var.project_id
  secret_id = google_secret_manager_secret.bootstrap[each.key].secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.onprem[0].email}"
}

# Workspace provider keys keep the existing deployment-scoped Secret Manager
# lifecycle; the VM has no GCS, SQL, Pub/Sub, or service-account admin grants.
resource "google_project_iam_member" "onprem_provider_secrets" {
  count   = var.onprem_enabled ? 1 : 0
  project = var.project_id
  role    = google_project_iam_custom_role.provider_secrets["api"].name
  member  = "serviceAccount:${google_service_account.onprem[0].email}"
  condition {
    title      = "${local.name}-onprem-provider-secrets-only"
    expression = "resource.name.startsWith('projects/${local.project_number}/secrets/${local.secret_prefix}-provider-')"
  }
}

resource "google_project_iam_member" "onprem_provider_secret_create" {
  count   = var.onprem_enabled ? 1 : 0
  project = var.project_id
  role    = google_project_iam_custom_role.provider_secret_create[0].name
  member  = "serviceAccount:${google_service_account.onprem[0].email}"
}

output "onprem_credentials" {
  description = "Write directly to secrets/GOOGLE_APPLICATION_CREDENTIALS; never print in CI."
  sensitive   = true
  value       = var.onprem_enabled ? base64decode(google_service_account_key.onprem[0].private_key) : null
}

output "onprem_environment" {
  description = "Non-secret Compose environment for the VM."
  value = var.onprem_enabled ? merge({ for entry in local.runtime_env_vars : entry.name => entry.value if can(regex("^(STORAGE_|IIIF_MAX_|TRANSCRIPTION_MAX_)", entry.name)) }, {
    SCRIBE_DATA_GENERATION            = "canonical-v2"
    OLLAMA_MODELS_JSON                = jsonencode(local.ollama_models)
    SCRIBE_FRONTEND_ALLOWED_IPS       = jsonencode(var.allowed_ips)
    GOOGLE_CLOUD_PROJECT              = var.project_id
    SCRIBE_DEPLOYMENT_ENVIRONMENT     = terraform.workspace
    SCRIBE_DEPLOYMENT_WORKSPACE       = terraform.workspace
    SECRET_MANAGER_PROJECT_ID         = var.project_id
    SECRET_MANAGER_PREFIX             = local.secret_prefix
    PUBLIC_BASE_URL                   = var.onprem_public_base_url
    TRIPLET_PUBLIC_BASE_URL           = var.onprem_public_base_url
    TRIPLET_PRESENTATION_BASE         = "${var.onprem_public_base_url}/presentation/v3"
    SCRIBE_API_IMAGE                  = local.api_image
    SCRIBE_FRONTEND_IMAGE             = local.frontend_image
    TRIPLET_IMAGE                     = data.google_artifact_registry_docker_image.triplet.self_link
    OLLAMA_URL                        = local.default_ollama_url
    OLLAMA_AUDIENCE                   = local.default_ollama_audience
    OLLAMA_MODEL_ENDPOINTS_JSON       = jsonencode(local.ollama_endpoint_map)
    SEGMENTATION_SERVICE_URL          = local.segmentor_url
    SEGMENTATION_SERVICE_AUDIENCE     = local.segmentor_audience
    SEGMENTATION_MODEL_ENDPOINTS_JSON = jsonencode(local.kraken_segmentation_endpoint_map)
    KRAKEN_MODEL_ENDPOINTS_JSON       = jsonencode(local.kraken_segmentation_endpoint_map)
  }) : null
}

# Preserve existing addresses when adding the cutover switch.
moved {
  from = google_cloud_run_v2_service.application
  to   = google_cloud_run_v2_service.application[0]
}
moved {
  from = google_cloud_run_v2_service.worker
  to   = google_cloud_run_v2_service.worker[0]
}
moved {
  from = google_cloud_run_v2_service_iam_member.public
  to   = google_cloud_run_v2_service_iam_member.public[0]
}
moved {
  from = google_cloud_run_v2_service_iam_member.worker_delivery
  to   = google_cloud_run_v2_service_iam_member.worker_delivery[0]
}
moved {
  from = google_cloud_run_v2_service_iam_member.worker_readiness
  to   = google_cloud_run_v2_service_iam_member.worker_readiness[0]
}
moved {
  from = google_cloud_scheduler_job.worker_maintenance
  to   = google_cloud_scheduler_job.worker_maintenance[0]
}
moved {
  from = google_pubsub_subscription.transcription_workers
  to   = google_pubsub_subscription.transcription_workers[0]
}
moved {
  from = google_pubsub_subscription_iam_member.transcription_dead_letter_source_subscriber
  to   = google_pubsub_subscription_iam_member.transcription_dead_letter_source_subscriber[0]
}
moved {
  from = google_pubsub_subscription.worker_maintenance
  to   = google_pubsub_subscription.worker_maintenance[0]
}
moved {
  from = terraform_data.migrate
  to   = terraform_data.migrate[0]
}
moved {
  from = terraform_data.readiness
  to   = terraform_data.readiness[0]
}

# OCR remains a Terraform-gated deployment after the backend moves to the VM.
resource "terraform_data" "onprem_ocr_readiness" {
  count            = var.onprem_enabled && !var.cloud_application_enabled ? 1 : 0
  triggers_replace = [jsonencode(local.ocr_images)]
  provisioner "local-exec" {
    command = "gcloud run jobs execute '${google_cloud_run_v2_job.ocr_readiness[0].name}' --project '${var.project_id}' --region '${var.region}' --wait"
  }
  depends_on = [google_cloud_run_v2_job.ocr_readiness]
}

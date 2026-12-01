locals {
  runtime_accounts = {
    api     = google_service_account.app.email
    worker  = google_service_account.worker.email
    migrate = google_service_account.migrate.email
  }
  secret_prefix = "${local.name}-secret"
  bootstrap_paths = merge(
    {
      database = "scribe/${terraform.workspace}/database/app"
    },
    local.is_preview_workspace ? {} : {
      google_oauth = "scribe/${terraform.workspace}/google_oauth"
      openai       = "scribe/${terraform.workspace}/openai"
      gemini       = "scribe/${terraform.workspace}/gemini"
    },
  )
  database_password = local.is_preview_workspace ? random_password.database[0].result : jsondecode(data.google_secret_manager_secret_version.database[0].secret_data).password
  runtime_secret_bindings = {
    for pair in setproduct(keys(local.runtime_accounts), keys(local.bootstrap_paths)) : "${pair[0]}-${pair[1]}" => {
      account = pair[0]
      secret  = pair[1]
    }
  }
}
resource "google_service_account" "app" {
  project     = var.project_id
  account_id  = local.name
  description = "Scribe Cloud Run API identity; no service account keys."
}
resource "google_service_account" "worker" {
  project     = var.project_id
  account_id  = "worker-${local.name}"
  description = "Scribe request-driven Cloud Run worker."
}
resource "google_service_account" "migrate" {
  project     = var.project_id
  account_id  = "migrate-${local.name}"
  description = "Finite schema migration jobs."
}
resource "random_password" "database" {
  count   = local.is_preview_workspace ? 1 : 0
  length  = 64
  special = false
}
resource "google_secret_manager_secret" "bootstrap" {
  for_each  = local.bootstrap_paths
  project   = var.project_id
  secret_id = "${local.secret_prefix}-${sha256(each.value)}"
  replication {
    auto {
    }
  }
}
resource "google_secret_manager_secret_version" "database" {
  count  = local.is_preview_workspace ? 1 : 0
  secret = google_secret_manager_secret.bootstrap["database"].id
  secret_data = jsonencode({
    password = local.database_password
    }
  )
}
# The operator bootstrap-copy command creates and verifies these before the first apply.
# Adopt the exact named resources without putting OAuth/provider payloads in state.
import {
  for_each = local.is_preview_workspace ? {} : local.bootstrap_paths
  to       = google_secret_manager_secret.bootstrap[each.key]
  id       = "projects/${var.project_id}/secrets/${local.secret_prefix}-${sha256(each.value)}"
}
data "google_secret_manager_secret_version" "database" {
  count   = local.is_preview_workspace ? 0 : 1
  project = var.project_id
  secret  = "${local.secret_prefix}-${sha256(local.bootstrap_paths.database)}"
  version = "latest"
}
resource "google_secret_manager_secret_iam_member" "bootstrap" {
  for_each  = local.runtime_secret_bindings
  project   = var.project_id
  secret_id = google_secret_manager_secret.bootstrap[each.value.secret].secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${local.runtime_accounts[each.value.account]}"
}
resource "random_password" "triplet_write" {
  length  = 64
  special = false
}
resource "random_password" "triplet_source" {
  length  = 64
  special = false
}
resource "random_password" "pagination" {
  length  = 64
  special = false
}
resource "google_secret_manager_secret" "runtime" {
  for_each  = toset(["triplet-dsn", "triplet-write", "triplet-source", "pagination"])
  project   = var.project_id
  secret_id = "${local.name}-${each.key}"
  replication {
    auto {
    }
  }
}
resource "google_secret_manager_secret_version" "runtime" {
  for_each = google_secret_manager_secret.runtime
  secret_data = {
    triplet-dsn    = "scribe:${local.database_password}@tcp(127.0.0.1:3306)/triplet?parseTime=true"
    triplet-write  = random_password.triplet_write.result
    triplet-source = random_password.triplet_source.result
    pagination     = random_password.pagination.result
  }[each.key]
  secret = google_secret_manager_secret.runtime[each.key].id
}
resource "google_secret_manager_secret_iam_member" "runtime" {
  for_each = {
    for pair in setproduct(keys(local.runtime_accounts), ["triplet-dsn", "triplet-write", "triplet-source", "pagination"]) : "${pair[0]}-${pair[1]}" => pair
  }
  project   = var.project_id
  secret_id = google_secret_manager_secret.runtime[each.value[1]].secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${local.runtime_accounts[each.value[0]]}"
}
resource "google_project_iam_custom_role" "provider_secret_create" {
  count       = local.is_preview_workspace ? 0 : 1
  project     = var.project_id
  role_id     = "${replace(local.name, "-", "_")}_secret_create"
  title       = "Scribe credential creation"
  permissions = ["secretmanager.secrets.create"]
}
resource "google_project_iam_member" "provider_secret_create" {
  count   = local.is_preview_workspace ? 0 : 1
  project = var.project_id
  role    = google_project_iam_custom_role.provider_secret_create[0].name
  member  = "serviceAccount:${google_service_account.app.email}"
}
resource "google_project_iam_custom_role" "provider_secrets" {
  for_each = local.is_preview_workspace ? {} : {
    api    = ["secretmanager.secrets.delete", "secretmanager.versions.access", "secretmanager.versions.add"]
    worker = ["secretmanager.secrets.delete", "secretmanager.versions.access"]
  }
  project     = var.project_id
  role_id     = "${replace(local.name, "-", "_")}_${each.key}_secrets"
  title       = "Scribe ${each.key} provider credentials"
  permissions = each.value
}
resource "google_project_iam_member" "provider_secrets" {
  for_each = local.is_preview_workspace ? {} : {
    api    = google_service_account.app.email
    worker = google_service_account.worker.email
  }
  project = var.project_id
  role    = google_project_iam_custom_role.provider_secrets[each.key].name
  member  = "serviceAccount:${each.value}"
  condition {
    title      = "${local.name}-provider-secrets-only"
    expression = "resource.name.startsWith('projects/${local.project_number}/secrets/${local.secret_prefix}-provider-')"
  }
}
output "bootstrap_secrets" {
  value = {
    for key, secret in google_secret_manager_secret.bootstrap : key => secret.id
  }
}
resource "google_storage_bucket_iam_member" "uploads_worker" {
  bucket = google_storage_bucket.uploads.name
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:${google_service_account.worker.email}"
}
resource "google_pubsub_topic_iam_member" "worker_publisher" {
  topic  = google_pubsub_topic.transcription_jobs.name
  role   = "roles/pubsub.publisher"
  member = "serviceAccount:${google_service_account.worker.email}"
}
resource "google_service_account" "worker_invoker" {
  project     = var.project_id
  account_id  = "invoke-${local.name}"
  description = "Pub/Sub and Scheduler worker invocation only; no data access."
}


resource "google_service_account_iam_member" "pubsub_worker_token" {
  service_account_id = google_service_account.worker_invoker.name
  role               = "roles/iam.serviceAccountTokenCreator"
  member             = "serviceAccount:${local.pubsub_service_agent}"
}


resource "google_pubsub_topic" "worker_maintenance" {
  name = "${local.name}-worker-maintenance"
}

resource "google_pubsub_topic_iam_member" "maintenance_publisher" {
  for_each = { api = google_service_account.app.email, worker = google_service_account.worker.email }
  topic    = google_pubsub_topic.worker_maintenance.name
  role     = "roles/pubsub.publisher"
  member   = "serviceAccount:${each.value}"
}

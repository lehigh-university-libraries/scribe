mock_provider "google" {
  override_during = plan
  mock_data "google_project" {
    defaults = { number = "123456789012" }
  }
  mock_data "google_artifact_registry_docker_image" {
    defaults = { self_link = "us-docker.pkg.dev/example-project/internal/scribe@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" }
  }
  mock_data "google_secret_manager_secret_version" {
    defaults = { secret_data = "{\"password\":\"test-only-password\"}", version = "1" }
  }
}
mock_provider "google-beta" { override_during = plan }
mock_provider "random" { override_during = plan }

override_data {
  target = data.terraform_remote_state.shared_foundation
  values = {
    outputs = {
      pubsub_service_agent_email      = "service-123456789012@gcp-sa-pubsub.iam.gserviceaccount.com"
      artifact_registry_location      = "us"
      artifact_registry_repository    = "internal"
      artifact_registry_repository_id = "projects/example-project/locations/us/repositories/internal"
    }
  }
}

variables {
  project_id             = "example-project"
  allowed_ips            = ["192.0.2.1/32"]
  onprem_enabled         = true
  onprem_public_base_url = "https://scribe.example.org"
}


run "cutover_vm" {
  command = plan
  variables { cloud_application_enabled = false }
  assert {
    condition = (
      google_secret_manager_secret.onprem_environment[0].secret_id == "scribe-onprem-environment" &&
      google_secret_manager_secret_iam_member.onprem_environment[0].role == "roles/secretmanager.secretAccessor" &&
      google_secret_manager_secret_iam_member.onprem_environment[0].member == "serviceAccount:vm-scribe@example-project.iam.gserviceaccount.com"
    )
    error_message = "The VM must be able to read only its published environment secret."
  }
  assert {
    condition = (
      local.hosted_replica_routes[local.default_ollama_url][0].url == "https://ollama.cc.lehigh.edu" &&
      local.hosted_replica_routes[local.default_ollama_url][0].audience == "" &&
      local.hosted_replica_routes[local.default_ollama_url][1].url == "https://ollama.cc.lehigh.edu" &&
      local.hosted_replica_routes[local.default_ollama_url][1].audience == "" &&
      local.hosted_replica_routes[local.default_ollama_url][2].url == local.default_ollama_url &&
      local.hosted_replica_routes[local.default_ollama_url][2].audience == local.default_ollama_audience
    )
    error_message = "Two GLM-OCR workers must use on-prem Ollama and one must use authenticated Cloud Run."
  }
  assert {
    condition     = output.onprem_environment.LIGHTON_URL == local.lighton_url && output.onprem_environment.LIGHTON_AUDIENCE == local.lighton_url
    error_message = "The VM must use the authenticated LightOn Cloud Run endpoint."
  }
  assert {
    condition = (
      length(google_artifact_registry_repository_iam_member.onprem_reader) == 1 &&
      google_artifact_registry_repository_iam_member.onprem_reader[0].project == "example-project" &&
      google_artifact_registry_repository_iam_member.onprem_reader[0].location == "us" &&
      google_artifact_registry_repository_iam_member.onprem_reader[0].repository == "internal" &&
      google_artifact_registry_repository_iam_member.onprem_reader[0].role == "roles/artifactregistry.reader" &&
      google_artifact_registry_repository_iam_member.onprem_reader[0].member == "serviceAccount:vm-scribe@example-project.iam.gserviceaccount.com"
    )
    error_message = "The VM identity must have repository-scoped image pull access."
  }
  assert {
    condition     = length(module.ollama_services) > 0 && length(module.kraken) > 0 && length(google_secret_manager_secret_iam_member.onprem_bootstrap) == 3 && !contains(keys(google_secret_manager_secret_iam_member.onprem_bootstrap), "database")
    error_message = "Cutover must retain inference and scoped bootstrap access."
  }
  assert {
    condition     = output.onprem_environment.PUBLIC_BASE_URL == "https://scribe.example.org" && output.onprem_environment.SECRET_MANAGER_PREFIX == "scribe-secret"
    error_message = "The VM must have its own canonical origin and the existing secret namespace."
  }
  assert {
    condition     = output.onprem_environment.SCRIBE_DEPLOYMENT_WORKSPACE == "prod" && output.onprem_environment.SCRIBE_DATA_GENERATION == "canonical-v2" && output.onprem_environment.STORAGE_MAX_BYTES_TOTAL == tostring(local.runtime_limits.storage_max_bytes_total) && output.onprem_environment.OLLAMA_MODELS_JSON == jsonencode(local.ollama_models)
    error_message = "Export the complete local persistence, model catalog, and quota configuration."
  }
}

override_resource {
  override_during = plan
  target          = google_cloud_run_v2_service.lighton[0]
  values          = { uri = "https://lighton-example.us-east4.run.app" }
}
override_resource {
  override_during = plan
  target          = google_service_account.onprem
  values          = { email = "vm-scribe@example-project.iam.gserviceaccount.com" }
}
override_resource {
  override_during = plan
  target          = google_secret_manager_secret.bootstrap
  values          = { id = "projects/example-project/secrets/bootstrap" }
}

override_resource {
  override_during = plan
  target          = google_service_account.app
  values          = { email = "scribe@example-project.iam.gserviceaccount.com" }
}
override_resource {
  override_during = plan
  target          = google_service_account.worker
  values          = { email = "worker-scribe@example-project.iam.gserviceaccount.com" }
}
override_resource {
  override_during = plan
  target          = google_service_account.backend_readiness
  values          = { email = "probe-backend@example-project.iam.gserviceaccount.com" }
}
override_resource {
  override_during = plan
  target          = google_service_account.ocr_readiness
  values          = { email = "probe-ocr@example-project.iam.gserviceaccount.com" }
}
override_resource {
  override_during = plan
  target          = google_service_account.ocr_compute
  values          = { email = "ocr-compute@example-project.iam.gserviceaccount.com" }
}
override_module {
  target  = module.kraken["segmentor"].module.service
  outputs = { urls = { us-east4 = "https://segmentor-example.us-east4.run.app" } }
}
override_module {
  target  = module.ollama_services["glm-ocr:bf16"].module.service
  outputs = { urls = { us-east4 = "https://ollama-example.us-east4.run.app" } }
}

run "reject_retired_cloud_runtime" {
  command = plan
  variables { cloud_application_enabled = true }
  expect_failures = [var.cloud_application_enabled]
}

run "reject_missing_runtime" {
  command = plan
  variables {
    onprem_enabled            = false
    cloud_application_enabled = false
  }
  expect_failures = [terraform_data.onprem_configuration]
}

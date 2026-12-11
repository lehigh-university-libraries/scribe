locals {
  ollama_model_specs             = try(local.ocr_config.ollama.models, {})
  ollama_models                  = sort(keys(local.ollama_model_specs))
  ollama_default_model           = trimspace(try(local.ocr_config.ollama.default_model, ""))
  ollama_runtime_default_model   = trimspace(try(yamldecode(file("${local.repo_root}/config.yaml")).llm.ollama.model, ""))
  shared_ollama_services_enabled = terraform.workspace == "prod" && length(local.ollama_models) > 0
  ollama_preview_iam_enabled     = terraform.workspace != "prod" && length(local.ollama_models) > 0
  ollama_cloud_run               = try(local.ocr_config.ollama.cloud_run, {})
  ollama_regions                 = [local.lighton_region]
  ollama_memory                  = try(local.ollama_cloud_run.memory, "16Gi")
  ollama_cpu                     = try(local.ollama_cloud_run.cpu, "4000m")
  ollama_gpu_count               = try(local.ollama_cloud_run.gpu_count, 1)
  ollama_max_instances           = try(local.ollama_cloud_run.max_instances, 1)
  ollama_skip_neg                = try(local.ollama_cloud_run.skip_neg, true)
  scribe_worker_gsa_email        = format("worker-%s@%s.iam.gserviceaccount.com", local.name, var.project_id)
  scribe_app_gsa_email           = format("%s@%s.iam.gserviceaccount.com", local.name, var.project_id)

  ollama_service_names = {
    for model in local.ollama_models :
    model => replace(
      substr(
        "ollama-${replace(replace(lower(trimspace(model)), "/[^a-z0-9]+/", "-"), "/^-+|-+$/", "")}",
        0,
        63,
      ),
      "/-+$/",
      "",
    )
  }

  ollama_invoker_gsas = concat([
    local.scribe_worker_gsa_email,
    local.scribe_app_gsa_email,
  ], local.onprem_invoker_emails)

  ollama_service_iam_bindings = local.shared_ollama_services_enabled ? {
    for triple in setproduct(
      local.ollama_models,
      local.ollama_regions,
      local.ollama_invoker_gsas,
    ) :
    "${triple[0]}|${triple[1]}|${triple[2]}" => {
      region  = triple[1]
      gsa     = triple[2]
      service = "${local.ollama_service_names[triple[0]]}-1"
    }
  } : {}

  # Ollama is owned only by the prod workspace and non-prod workspaces attach
  # their runtime identities to those shared prod services. Do not append the
  # dev external OCR identity here: that would turn a dev credential into a
  # production-service invoker and violate its workspace boundary.
  ollama_preview_invoker_gsas = local.ollama_preview_iam_enabled ? concat([
    local.scribe_worker_gsa_email,
    local.scribe_app_gsa_email,
  ], local.onprem_invoker_emails) : []

  ollama_preview_iam_bindings = {
    for triple in setproduct(
      local.ollama_models,
      local.ollama_regions,
      local.ollama_preview_invoker_gsas,
    ) :
    "${triple[0]}|${triple[1]}|${triple[2]}" => {
      region  = triple[1]
      gsa     = triple[2]
      service = "${local.ollama_service_names[triple[0]]}-1"
    }
  }
}

check "ollama_default_model_alignment" {
  assert {
    condition     = local.ollama_default_model != "" && contains(local.ollama_models, local.ollama_default_model)
    error_message = "config/ocr.yaml ollama.default_model must reference a declared Ollama model."
  }

  assert {
    condition     = local.ollama_default_model == local.ollama_runtime_default_model
    error_message = "The deploy-time and runtime Ollama default models must match."
  }
}

resource "google_artifact_registry_repository_iam_member" "cloud_run_reader" {
  count = local.is_prod_workspace ? 1 : 0

  project    = var.project_id
  location   = local.shared_artifact_registry_location
  repository = local.shared_artifact_registry_repository
  role       = "roles/artifactregistry.reader"
  member     = "serviceAccount:service-${local.project_number}@serverless-robot-prod.iam.gserviceaccount.com"
}

module "ollama_services" {
  for_each = local.shared_ollama_services_enabled ? { for model in local.ollama_models : model => model } : {}

  source = "./modules/ollama-cloud-run"

  project_id    = var.project_id
  model         = each.value
  name          = "${local.ollama_service_names[each.value]}-1"
  regions       = local.ollama_regions
  image         = local.ocr_images["ollama/${each.value}"]
  memory        = local.ollama_memory
  cpu           = local.ollama_cpu
  gpu_count     = local.ollama_gpu_count
  min_instances = 0
  max_instances = local.ollama_max_instances
  skip_neg      = local.ollama_skip_neg
  invokers      = []

  depends_on = [
    google_artifact_registry_repository_iam_member.cloud_run_reader,
  ]
}

resource "google_cloud_run_v2_service_iam_member" "ollama_invoker" {
  for_each = local.ollama_service_iam_bindings

  project  = var.project_id
  location = each.value.region
  name     = each.value.service
  role     = "roles/run.invoker"
  member   = "serviceAccount:${each.value.gsa}"

  depends_on = [
    module.ollama_services,
    google_service_account.app,
    google_service_account.worker,
    google_service_account.onprem,
  ]
}

resource "google_cloud_run_v2_service_iam_member" "ollama_preview_invoker" {
  for_each = local.ollama_preview_iam_bindings

  project  = var.project_id
  location = each.value.region
  name     = each.value.service
  role     = "roles/run.invoker"
  member   = "serviceAccount:${each.value.gsa}"

  depends_on = [
    google_service_account.app,
    google_service_account.worker,
    google_service_account.onprem,
  ]
}

resource "google_cloud_run_v2_service_iam_member" "ollama_readiness_invoker" {
  for_each = local.shared_ollama_services_enabled && contains(local.ollama_models, local.default_ollama_model) ? toset([local.ollama_regions[0]]) : toset([])

  project  = var.project_id
  location = each.value
  name     = "${local.ollama_service_names[local.default_ollama_model]}-1"
  role     = "roles/run.invoker"
  member   = "serviceAccount:${google_service_account.ocr_readiness.email}"

  depends_on = [
    google_service_account.ocr_readiness,
    module.ollama_services,
  ]
}

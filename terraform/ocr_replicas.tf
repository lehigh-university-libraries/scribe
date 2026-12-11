locals {
  additional_ocr_replicas = toset(["2", "3"])
  segmentor_spec          = local.ocr_services["segmentor"]
  lighton_replica_urls = local.is_prod_workspace ? google_cloud_run_v2_service.lighton[*].uri : try(
    data.terraform_remote_state.shared_ollama[0].outputs.lighton_service.replicas, []
  )
  ollama_replica_urls = local.shared_ollama_services_enabled ? concat(
    [local.default_ollama_url], [for id in sort(keys(module.ollama_replicas)) : module.ollama_replicas[id].urls[local.lighton_region]]
  ) : try(data.terraform_remote_state.shared_ollama[0].outputs.ollama_services[local.default_ollama_model].replicas, [])

  hosted_replica_routes = merge(
    { (local.segmentor_url) = concat([local.segmentor_url], [for id in sort(keys(module.segmentor_replicas)) : module.segmentor_replicas[id].urls[local.lighton_region]]) },
    length(local.ollama_replica_urls) == 3 ? { (local.default_ollama_url) = local.ollama_replica_urls } : {},
    length(local.lighton_replica_urls) == 3 ? { (local.lighton_url) = local.lighton_replica_urls } : {},
  )
}

module "ollama_replicas" {
  for_each = local.shared_ollama_services_enabled ? local.additional_ocr_replicas : toset([])
  source   = "./modules/cloud-run-service"

  name                             = "${local.ollama_service_names[local.default_ollama_model]}-${each.key}"
  project                          = var.project_id
  gsa                              = module.ollama_services[local.default_ollama_model].service_account_email
  regions                          = [local.lighton_region]
  min_instances                    = 0
  max_instances                    = 1
  max_instance_request_concurrency = 1
  timeout_seconds                  = 300
  skipNeg                          = true
  invokers                         = [for email in local.ollama_invoker_gsas : "serviceAccount:${email}"]
  addl_env_vars = [
    { name = "OLLAMA_CONTEXT_LENGTH", value = "16384" },
    { name = "OLLAMA_NUM_PARALLEL", value = "1" },
  ]
  containers = [{
    name   = "ollama"
    image  = local.ocr_images["ollama/${local.default_ollama_model}"]
    port   = 8080
    memory = local.ollama_memory
    cpu    = local.ollama_cpu
    gpus   = tostring(local.ollama_gpu_count)
  }]
}

module "segmentor_replicas" {
  for_each = local.additional_ocr_replicas
  source   = "./modules/kraken-cloud-run"

  project_id         = var.project_id
  name               = "scribe-segmentor-${local.ws_short}-${each.key}"
  service_account_id = google_service_account.ocr_compute.account_id
  route_type         = local.segmentor_spec.route_type
  route_key          = local.segmentor_spec.route_key
  regions            = [local.lighton_region]
  image              = local.ocr_images["segmentor"]
  container_name     = local.segmentor_spec.container_name
  env                = local.segmentor_spec.env
  cpu                = local.segmentor_spec.cpu
  memory             = local.segmentor_spec.memory
  min_instances      = 0
  max_instances      = 1
  invokers           = [for email in local.ocr_invoker_gsas : "serviceAccount:${email}"]
}

resource "google_cloud_run_v2_service_iam_member" "ollama_preview_replica_invoker" {
  for_each = {
    for pair in setproduct(local.additional_ocr_replicas, local.ollama_preview_invoker_gsas) :
    "${pair[0]}|${pair[1]}" => { replica = pair[0], gsa = pair[1] }
  }
  project  = var.project_id
  location = local.lighton_region
  name     = "${local.ollama_service_names[local.default_ollama_model]}-${each.value.replica}"
  role     = "roles/run.invoker"
  member   = "serviceAccount:${each.value.gsa}"
  depends_on = [
    google_service_account.app,
    google_service_account.worker,
    google_service_account.onprem,
  ]
}

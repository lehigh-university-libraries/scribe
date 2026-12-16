locals {
  additional_ocr_replicas = toset(["2", "3"])
  segmentor_spec          = local.ocr_services["segmentor"]
  lighton_replica_urls = local.is_prod_workspace ? google_cloud_run_v2_service.lighton[*].uri : try(
    data.terraform_remote_state.shared_ollama[0].outputs.lighton_service.replicas, []
  )
  hosted_replica_routes = merge(
    { (local.segmentor_url) = [for url in concat([local.segmentor_url], [for id in sort(keys(module.segmentor_replicas)) : module.segmentor_replicas[id].urls[local.lighton_region]]) : { url = url, audience = url }] },
    local.default_ollama_url != "" ? { (local.default_ollama_url) = [
      { url = "https://ollama.cc.lehigh.edu", audience = "" },
      { url = "https://ollama.cc.lehigh.edu", audience = "" },
      { url = local.default_ollama_url, audience = local.default_ollama_audience },
    ] } : {},
    length(local.lighton_replica_urls) == 3 ? { (local.lighton_url) = [for url in local.lighton_replica_urls : { url = url, audience = url }] } : {},
  )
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

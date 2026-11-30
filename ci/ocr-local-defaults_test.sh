#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OCR_CONFIG="${ROOT_DIR}/config/ocr.yaml"
COMPOSE_OVERRIDE="${ROOT_DIR}/docker-compose.override-example.yaml"

fail() {
  echo "OCR local defaults test failed: $*" >&2
  exit 1
}

require_value() {
  local label="$1"
  local value="$2"
  [ -n "${value}" ] || fail "${label} is empty"
}

assert_equal() {
  local label="$1"
  local expected="$2"
  local actual="$3"
  [ "${actual}" = "${expected}" ] ||
    fail "${label} is ${actual@Q}; expected ${expected@Q} from config/ocr.yaml"
}


default_segmentation_model="$(yq -r '.kraken.default_segmentation_model // ""' "${OCR_CONFIG}")"
kraken_pip_spec="$(yq -r '.kraken.pip_spec // ""' "${OCR_CONFIG}")"
require_value "kraken.default_segmentation_model" "${default_segmentation_model}"
require_value "kraken.pip_spec" "${kraken_pip_spec}"

segmentation_file="$(
  MODEL="${default_segmentation_model}" \
    yq -r '.kraken.segmentation_models[strenv(MODEL)].file // ""' "${OCR_CONFIG}"
)"
segmentation_doi="$(
  MODEL="${default_segmentation_model}" \
    yq -r '.kraken.segmentation_models[strenv(MODEL)].doi // ""' "${OCR_CONFIG}"
)"
segmentation_sha256="$(
  MODEL="${default_segmentation_model}" \
    yq -r '.kraken.segmentation_models[strenv(MODEL)].sha256 // ""' "${OCR_CONFIG}"
)"
for spec in \
  "default segmentation file:${segmentation_file}" \
  "default segmentation DOI:${segmentation_doi}" \
  "default segmentation SHA-256:${segmentation_sha256}"; do
  require_value "${spec%%:*}" "${spec#*:}"
done


compose_dockerfile="$(yq -r '.services.segmentor.build.dockerfile // ""' "${COMPOSE_OVERRIDE}")"
[ "${compose_dockerfile}" = "Dockerfile.segmentor" ] ||
  fail "local segmentor must build Dockerfile.segmentor"

api_segmentation_endpoints="$(
  yq -r '.services.api.environment.SEGMENTATION_MODEL_ENDPOINTS_JSON // ""' "${COMPOSE_OVERRIDE}"
)"
worker_segmentation_endpoints="$(
  yq -r '.services.worker.environment.SEGMENTATION_MODEL_ENDPOINTS_JSON // ""' "${COMPOSE_OVERRIDE}"
)"
[ "${api_segmentation_endpoints}" = "${worker_segmentation_endpoints}" ] ||
  fail "API and worker local segmentation endpoint maps differ"
jq -e --arg model "${default_segmentation_model}" '
  type == "object" and
  keys == ([$model, "newspapers", "ppdoclayout", "layout+kraken"] | sort) and
  .[$model] == {"url": "http://segmentor:8080", "audience": ""}
' <<<"${api_segmentation_endpoints}" >/dev/null ||
  fail "local segmentation endpoint map must expose the configured default and layout selections"

echo "OCR local defaults remain aligned."

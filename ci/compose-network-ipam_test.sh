#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"
export SECRET_MANAGER_PROJECT_ID=example-project SECRET_MANAGER_PREFIX=scribe-dev-secret
export SCRIBE_DEPLOYMENT_WORKSPACE=dev PUBLIC_BASE_URL=http://localhost

fail() {
  echo "Compose network test failed: $*" >&2
  exit 1
}

command -v docker >/dev/null 2>&1 || fail "Docker with the Compose plugin is required"
command -v jq >/dev/null 2>&1 || fail "jq is required"

base_config="$(
  docker compose \
    --project-directory "$ROOT_DIR" \
    -f "$ROOT_DIR/docker-compose.yaml" \
    config --format json
)"
jq -e '
  (.networks.default.ipam.config // []) == [] and
  (.services.frontend.networks.default.ipv4_address // "") == "" and
  .services.api.environment.SERVER_TRUSTED_PROXY_HOSTS == "frontend" and
  .services.worker.environment.SERVER_TRUSTED_PROXY_HOSTS == "frontend"
' <<<"$base_config" >/dev/null ||
  fail "base Compose must use automatic IPAM and the exact frontend service identity"


echo "Local Compose uses automatic IPAM and the frontend service identity."

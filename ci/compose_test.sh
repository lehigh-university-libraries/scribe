#!/usr/bin/env bash
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"
export COMPOSE_FILE=docker-compose.yaml
export COMPOSE_PROJECT_NAME=scribe-onprem-contract
export GCLOUD_PROJECT=example-project GOOGLE_CLOUD_PROJECT=example-project
export SECRET_MANAGER_PROJECT_ID=example-project SECRET_MANAGER_PREFIX=scribe-secret
export SCRIBE_DEPLOYMENT_WORKSPACE=prod PUBLIC_BASE_URL=https://scribe.example.org
SCRIBE_API_IMAGE="example.invalid/api@sha256:$(printf '%064d' 1)"
SCRIBE_FRONTEND_IMAGE="example.invalid/frontend@sha256:$(printf '%064d' 2)"
export SCRIBE_API_IMAGE SCRIBE_FRONTEND_IMAGE
export TRIPLET_IMAGE=example.invalid/triplet:old
export OLLAMA_URL=https://ollama-example.us-east4.run.app
export OLLAMA_AUDIENCE="$OLLAMA_URL"
export SEGMENTATION_SERVICE_URL=https://segmentor-example.us-east4.run.app
export SEGMENTATION_SERVICE_AUDIENCE="$SEGMENTATION_SERVICE_URL"
export OLLAMA_MODEL_ENDPOINTS_JSON='{"default":{"url":"https://ollama-example.us-east4.run.app","audience":"https://ollama-example.us-east4.run.app"}}'
export SEGMENTATION_MODEL_ENDPOINTS_JSON='{"kraken":{"url":"https://segmentor-example.us-east4.run.app","audience":"https://segmentor-example.us-east4.run.app"}}'
export KRAKEN_MODEL_ENDPOINTS_JSON="$SEGMENTATION_MODEL_ENDPOINTS_JSON"
# Poison developer/cloud defaults: the VM must still use local persistence,
# authenticated login, and database polling with one trusted frontend hop.
export TRANSCRIPTION_QUEUE_BACKEND=pubsub SCRIBE_UPLOADS_BUCKET=cloud-bucket
export AUTH_PREVIEW_ANONYMOUS=true SERVER_TRUSTED_PROXY_HOSTS=traefik
rendered="$(docker compose config --format json)"
jq -e '
  .services as $s |
  ($s | has("frontend")) and
  all(["api", "worker", "pdf-export"][]; . as $name |
    $s[$name].image == "us-docker.pkg.dev/lehigh-lyrasis-catalyst/internal/scribe:main") and
  $s.frontend.image == "us-docker.pkg.dev/lehigh-lyrasis-catalyst/internal/scribe-frontend:main" and
  all(["triplet", "triplet-migrate"][]; . as $name |
    $s[$name].image == "us-docker.pkg.dev/lehigh-lyrasis-catalyst/internal/scribe-triplet:main") and
  all(["scribe-backup", "triplet-backup"][]; . as $name |
    ($s[$name].image | startswith("ghcr.io/lehigh-university-libraries/mysql-backup:main@sha256:")) and
    $s[$name].environment.DB_HOST == "mysql" and
    $s[$name].environment.DB_USER == "scribe" and
    $s[$name].environment.BACKUP_CRON == "0 2 * * *" and
    $s[$name].secrets == [{source: "mysql_password", target: "DB_PASSWORD"}] and
    $s[$name].depends_on.mysql.condition == "service_healthy" and
    ($s[$name].volumes | any(.target == "/db" and .type == "bind"))) and
  $s["scribe-backup"].environment.DB_NAME == "scribe" and
  $s["triplet-backup"].environment.DB_NAME == "triplet" and
  all($s[]; .build == null) and
  ($s.mysql.image | startswith("mysql:8.4.13@sha256:")) and
  all(["api", "worker", "triplet", "triplet-migrate"][]; . as $name |
    $s[$name].environment.DATABASE_PASSWORD_FILE == "/run/secrets/mysql_password" and
    ($s[$name].secrets | any(.source == "mysql_password"))) and
  all(["mysql", "triplet", "triplet-migrate"][]; . as $name |
    ($s[$name].secrets | all(.source != "GOOGLE_APPLICATION_CREDENTIALS"))) and
  ([$s | keys[]] | all(. != "segmentor" and . != "ollama" and . != "traefik" and . != "vault-init")) and
  all($s[]; (.ports // [] | length) == 0) and
  .networks.edge.name == "scribe-edge" and .networks.edge.internal == true and
  $s.frontend.networks.edge.aliases == ["scribe-frontend"] and
  ([$s | to_entries[] | select(.value.networks.edge != null) | .key] == ["frontend"]) and
  $s.frontend.environment.SCRIBE_FRONTEND_EDGE_MODE == "proxy" and
  ([$s | to_entries[] | select(.key != "frontend") | .value.ports[]?] | length == 0) and
  all(["api", "worker"][]; . as $name |
    $s[$name].environment.TRANSCRIPTION_QUEUE_BACKEND == "database" and
    $s[$name].environment.SCRIBE_UPLOADS_BUCKET == "" and
    $s[$name].environment.AUTH_PREVIEW_ANONYMOUS == "false" and
    $s[$name].environment.SERVER_TRUSTED_PROXY_HOSTS == "frontend" and
    $s[$name].environment.SECRET_MANAGER_PROJECT_ID == "example-project" and
    $s[$name].environment.GOOGLE_APPLICATION_CREDENTIALS == "/run/secrets/GOOGLE_APPLICATION_CREDENTIALS" and
    ($s[$name].secrets | any(.source == "GOOGLE_APPLICATION_CREDENTIALS")) and
    ($s[$name].build == null)) and
  ($s.frontend.secrets == null) and ($s["pdf-export"].secrets == null) and
  $s.triplet.depends_on["triplet-migrate"].condition == "service_completed_successfully" and
  $s["triplet-migrate"].depends_on.mysql.condition == "service_healthy" and
  ($s.triplet.volumes | any(.source | endswith("triplet.config.yaml"))) and
  ($s.mysql.volumes | any(.target == "/docker-entrypoint-initdb.d/10-triplet.sql"))
' <<<"$rendered" >/dev/null

echo "On-prem Compose persistence, credentials, inference, and edge contracts passed."
edge="$(docker compose -f conf/host-traefik/compose.yaml config --format json)"
jq -e '.services.traefik as $t |
  ($t.network_mode == null) and
  ($t.ports | map(.published) | sort) == ["443", "80"] and
  ($t.networks | keys | sort) == ["default", "livepoll-edge", "scribe-edge"] and
  .networks["scribe-edge"].external == true and
  .networks["livepoll-edge"].external == true and
  ([$t.volumes[] | select(.target == "/var/run/docker.sock")] | length) == 0
' <<<"$edge" >/dev/null
development="$(docker compose -f docker-compose.yaml -f docker-compose.override-example.yaml config --format json)"
jq -e '.services as $s |
  all(["api", "worker", "pdf-export"][]; . as $name | $s[$name].image == "scribe-api:local") and
  $s.frontend.image == "scribe-frontend:local" and
  ($s.triplet.image | startswith("ghcr.io/libops/triplet:v1.3.3@sha256:")) and
  $s.triplet.image == $s["triplet-migrate"].image and
  $s.api.build.dockerfile == "Dockerfile" and
  $s.frontend.build.dockerfile == "Dockerfile.frontend" and
  $s.frontend.environment.SCRIBE_FRONTEND_EDGE_MODE == "direct" and
  ($s.frontend.ports | length == 1) and
  $s.frontend.ports[0].published == "80" and
  $s.segmentor.build.dockerfile == "Dockerfile.segmentor" and
  $s.api.environment == $s.worker.environment and
  $s.api.environment.SEGMENTATION_SERVICE_AUDIENCE == ""' <<<"$development" >/dev/null
fixture_image="$(docker compose -f ci/mysql-compose.yaml config --format json | jq -r '.services.mysql.image')"
[[ "$(jq -r '.services.mysql.image' <<<"$rendered")" == "$fixture_image" ]] || {
  echo "Production and integration MySQL image pins differ" >&2
  exit 1
}
for variable in SCRIBE_DEPLOYMENT_WORKSPACE SECRET_MANAGER_PREFIX PUBLIC_BASE_URL SECRET_MANAGER_PROJECT_ID; do
  if diagnostic="$(env "$variable=" docker compose config --quiet 2>&1)"; then
    echo "Compose accepted an empty required value: $variable" >&2
    exit 1
  fi
  [[ "$diagnostic" == *"$variable"* ]] || {
    echo "Missing-value diagnostic omitted $variable" >&2
    exit 1
  }
done
# Exercise the documented cloud-only development edit while retaining builds
# and the direct browser edge.
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT
cat > "$test_dir/livepoll.yaml" <<'YAML'
services:
  backend:
    image: fixture
    ports: ["127.0.0.1:8000:8000"]
  frontend:
    image: fixture
    ports: ["127.0.0.1:10001:80"]
YAML
livepoll="$(docker compose -f "$test_dir/livepoll.yaml" -f conf/host-traefik/livepoll.override.yaml config --format json)"
jq -e '
  ([.services[].ports[]?] | length == 0) and
  (.services.frontend.networks | keys) == ["default", "edge"] and
  .services.frontend.networks.edge.aliases == ["livepoll"] and
  (.services.backend.networks | keys) == ["default"] and
  .networks.edge.name == "livepoll-edge" and .networks.edge.internal == true
' <<<"$livepoll" >/dev/null
yq 'explode(.) | del(.services.segmentor,
  .services.api.depends_on.segmentor, .services.worker.depends_on.segmentor,
  .services.api.environment.SEGMENTATION_SERVICE_URL,
  .services.api.environment.SEGMENTATION_SERVICE_AUDIENCE,
  .services.api.environment.SEGMENTATION_MODEL_ENDPOINTS_JSON,
  .services.worker.environment.SEGMENTATION_SERVICE_URL,
  .services.worker.environment.SEGMENTATION_SERVICE_AUDIENCE,
  .services.worker.environment.SEGMENTATION_MODEL_ENDPOINTS_JSON)' \
  docker-compose.override-example.yaml > "$test_dir/cloud-dev.yaml"
cloud_development="$(docker compose -f docker-compose.yaml -f "$test_dir/cloud-dev.yaml" config --format json)"
jq -e --arg url "$SEGMENTATION_SERVICE_URL" '.services as $s |
  ($s | has("segmentor") | not) and
  $s.api.build.dockerfile == "Dockerfile" and
  $s.frontend.build.dockerfile == "Dockerfile.frontend" and
  $s.frontend.environment.SCRIBE_FRONTEND_EDGE_MODE == "direct" and
  $s.frontend.ports[0].published == "80" and
  $s.api.environment.SEGMENTATION_SERVICE_URL == $url and
  $s.api.environment.SEGMENTATION_SERVICE_AUDIENCE == $url and
  $s.api.environment == $s.worker.environment' <<<"$cloud_development" >/dev/null

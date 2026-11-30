#!/usr/bin/env bash
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"
COMPOSE_PROJECT_NAME="scribe-ci-triplet-$(date +%s)-$$"
COMPOSE_FILE="$ROOT_DIR/ci/mysql-compose.yaml"
export COMPOSE_PROJECT_NAME COMPOSE_FILE
TRIPLET_IMAGE='ghcr.io/libops/triplet:v1.3.2@sha256:3c7449cbc427e9f30cd8a11e1a5e5ea8ca63f00cf14b28e7000d26985312cd85'
export TRIPLET_PRESENTATION_WRITE_TOKEN=triplet-sql-contract-write-token-32bytes
TEST_DIR="$(mktemp -d)"
mkdir "$TEST_DIR/secrets"
printf %s "$TRIPLET_PRESENTATION_WRITE_TOKEN" > "$TEST_DIR/secrets/triplet_presentation_write_token"
printf %s mysql-contract-password > "$TEST_DIR/secrets/mysql_password"
containers=()
runner=
cleanup() {
 if [ -n "$runner" ]; then docker rm -f "$runner" >/dev/null 2>&1 || true; fi
 for container in "${containers[@]}"; do docker rm -f "$container" >/dev/null 2>&1 || true; done
 docker compose down --volumes --remove-orphans >/dev/null
 rm -rf "$TEST_DIR"
}
trap cleanup EXIT
docker compose up -d --wait --wait-timeout 180
docker compose exec -T mysql mysql -uroot -pmysql-contract-root-password -e "CREATE DATABASE triplet; GRANT ALL ON triplet.* TO 'scribe'@'%';" >/dev/null
network="${COMPOSE_PROJECT_NAME}_default"
triplet_args=(--entrypoint /bin/sh --network "$network" --env DATABASE_PASSWORD_FILE=/run/secrets/mysql_password --env PUBLIC_BASE_URL=https://iiif.example.org --env TRIPLET_PRESENTATION_WRITE_TOKEN)
migration="$(docker create "${triplet_args[@]}" "$TRIPLET_IMAGE" /tmp/triplet-entrypoint.sh -config /etc/triplet/cloud-run.yaml -migrate-presentation-mariadb)"
containers+=("$migration")
docker cp config/triplet-cloud-run.yaml "$migration:/etc/triplet/cloud-run.yaml"
docker cp scripts/triplet-entrypoint.sh "$migration:/tmp/triplet-entrypoint.sh"
docker cp "$TEST_DIR/secrets" "$migration:/run/secrets"
docker start -a "$migration"
docker rm "$migration" >/dev/null
containers=()
for _ in 1 2; do
 container="$(docker create --publish 127.0.0.1::8082 "${triplet_args[@]}" "$TRIPLET_IMAGE" /tmp/triplet-entrypoint.sh -config /etc/triplet/cloud-run.yaml)"
 containers+=("$container")
 docker cp config/triplet-cloud-run.yaml "$container:/etc/triplet/cloud-run.yaml"
 docker cp scripts/triplet-entrypoint.sh "$container:/tmp/triplet-entrypoint.sh"
 docker cp "$TEST_DIR/secrets" "$container:/run/secrets"
 docker start "$container" >/dev/null
done
wait_ready() {
 for container in "${containers[@]}"; do
  local ready=false
  for _ in $(seq 1 60); do
   if docker exec "$container" /usr/local/bin/triplet-healthcheck -url http://127.0.0.1:8082/healthz >/dev/null 2>&1; then ready=true; break; fi
   sleep 1
  done
  if [ "$ready" != true ]; then docker logs "$container"; return 1; fi
 done
}
wait_ready
first_ip="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "${containers[0]}")"
second_ip="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "${containers[1]}")"
run_test() {
 local phase="$1"
 runner="$(docker create --network "$network" --workdir /app --env "TRIPLET_SQL_FIRST=http://$first_ip:8082" --env "TRIPLET_SQL_SECOND=http://$second_ip:8082" --env TRIPLET_PRESENTATION_WRITE_TOKEN --env "TRIPLET_SQL_PHASE=$phase" --mount type=volume,src=scribe-go-test-mod-cache-v1,dst=/go/pkg/mod --mount type=volume,src=scribe-go-test-build-cache-v1,dst=/root/.cache/go-build golang:1.27.3-alpine@sha256:b8c9b82affbbb82a020bbcf998dad2ba9516944ac7e883524642a481a9505e9c go test ./internal/iiif -run '^TestTripletSQLReplicas$' -count=1)"
 tar -cf - go.mod go.sum internal | docker cp - "$runner:/app"
 docker start -a "$runner"
 docker rm "$runner" >/dev/null
 runner=
}
run_test initial
docker restart "${containers[@]}" >/dev/null
wait_ready
run_test restart

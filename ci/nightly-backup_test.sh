#!/usr/bin/env bash
# Isolated databases only; exercise the production backup image and file secret.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
export COMPOSE_FILE=ci/mysql-compose.yaml COMPOSE_PROJECT_NAME=scribe-ci-backup-$$
image=ghcr.io/lehigh-university-libraries/mysql-backup:main@sha256:a56fd24b86978b3949d7972f28e5c5902647f04b82a66ff539f05f02a1700ec7
fixture=$(mktemp -d)
containers=()
secret_volume=$(docker volume create "${COMPOSE_PROJECT_NAME}-secrets")
cleanup() {
  for container in "${containers[@]}"; do docker rm -f "$container" >/dev/null 2>&1 || true; done
  docker compose down --volumes --remove-orphans >/dev/null
  docker volume rm "$secret_volume" >/dev/null
  rm -rf "$fixture"
}
trap cleanup EXIT
docker compose up -d --wait --wait-timeout 180 mysql
docker compose exec -T mysql mysql -uroot -pmysql-contract-root-password < conf/mysql/10-triplet.sql
docker compose exec -T mysql mysql -uroot -pmysql-contract-root-password -e 'CREATE TABLE scribe.backup_fixture (value TEXT); INSERT INTO scribe.backup_fixture VALUES ("scribe survives restore"); CREATE TABLE triplet.backup_fixture (value TEXT); INSERT INTO triplet.backup_fixture VALUES ("triplet survives restore");'
mkdir "$fixture/secrets"
printf %s mysql-contract-password > "$fixture/secrets/DB_PASSWORD"
for database in scribe triplet; do
  container=$(docker create --network "${COMPOSE_PROJECT_NAME}_default" --mount "type=volume,src=$secret_volume,dst=/run/secrets" -e DB_HOST=mysql -e DB_USER=scribe -e "DB_NAME=$database" "$image")
  containers+=("$container")
  docker cp "$fixture/secrets/." "$container:/run/secrets"
  docker cp conf/mysql/backup-client.cnf "$container:/root/.my.cnf"
  docker start "$container" >/dev/null
  for _ in $(seq 1 30); do
    if docker exec "$container" test -f /etc/mysql-backup-crontabs/root; then break; fi
    sleep 1
  done
  docker exec "$container" pgrep -f '^busybox crond -f '
  docker exec "$container" grep -Fx '0 2 * * * /command/with-contenv /usr/local/bin/mysql-backup.sh' /etc/mysql-backup-crontabs/root
  docker exec "$container" /command/with-contenv mysql-backup.sh
  day=$(date -u +%F)
  docker exec "$container" gzip -t "/db/daily/$day.sql.gz"
  test "$(docker exec "$container" stat -c %a "/db/daily/$day.sql.gz")" = 600
  docker compose exec -T mysql mysql -uroot -pmysql-contract-root-password -e "DROP DATABASE $database"
  # MariaDB's client understands its dump's sandbox directive. Restore only
  # into this isolated fixture server; production databases are never touched.
  docker exec "$container" /command/with-contenv bash -euo pipefail -c 'export MYSQL_PWD="$DB_PASSWORD"; gzip -dc "/db/daily/$1.sql.gz" | mariadb -h mysql -u scribe' -- "$day"
  actual=$(docker compose exec -T mysql mysql -N -uscribe -pmysql-contract-password -e "SELECT value FROM $database.backup_fixture")
  test "$actual" = "$database survives restore"
done
echo 'Both nightly database jobs, file credentials, dumps and isolated restores passed.'

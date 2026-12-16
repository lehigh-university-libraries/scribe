#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CI_COMPOSE_PROJECT="${SCRIBE_CI_COMPOSE_PROJECT:-scribe-ci-$(date +%s)-$$}"
MAKE_COMMAND="${SCRIBE_MAKE_COMMAND:-make}"
DATABASE_STARTED=false

if [[ ! "${CI_COMPOSE_PROJECT}" =~ ^scribe-ci-[a-z0-9-]+$ ]]; then
  echo "SCRIBE_CI_COMPOSE_PROJECT must start with scribe-ci- and contain only lowercase letters, numbers, and hyphens." >&2
  exit 2
fi

export COMPOSE_PROJECT_NAME="${CI_COMPOSE_PROJECT}"
export COMPOSE_FILE="${ROOT_DIR}/ci/mysql-compose.yaml"
export SCRIBE_TEST_DB_PASSWORD=mysql-contract-password
cd "${ROOT_DIR}"

run_make() {
  "${MAKE_COMMAND}" --no-print-directory "$@"
}

cleanup_database() {
  if [ "${DATABASE_STARTED}" != "true" ]; then
    return
  fi
  echo "Removing isolated CI database project ${COMPOSE_PROJECT_NAME}..."
  if ! docker compose down --volumes --remove-orphans; then
    echo "Warning: failed to remove isolated CI database project ${COMPOSE_PROJECT_NAME}." >&2
  fi
  DATABASE_STARTED=false
}
trap cleanup_database EXIT

start_database() {
  DATABASE_STARTED=true
  docker compose up -d --wait --wait-timeout 180 mysql
}

run_contracts_group() {
  run_make lint
  run_make generate-check
}

# test = frontend + backend + integration. Hosted CI runs the three in
# parallel jobs; locally `test` runs them in sequence.
run_frontend_group() {
  run_make test-frontend
  if [ "${SCRIBE_SKIP_PDF_EXPORT_SMOKE:-false}" != true ]; then run_make pdf-export-smoke; fi
}

# test-mysql starts its own isolated MySQL and runs the full Go suite against it.
run_backend_group() {
  run_make test-mysql
}

run_integration_group() {
  run_make triplet-sql-test
  run_make ocr-build-tags
}

run_test_group() {
  run_frontend_group
  run_backend_group
  run_integration_group
}

run_browser_group() {
  start_database
  SCRIBE_REQUIRE_BROWSER_BACKEND=true run_make test-browser
  cleanup_database
}

run_recovery_group() {
  run_make backup-restore-smoke
  run_make nightly-backup-smoke
  run_make traefik-cert-reload-smoke
  run_make readiness-fixture-test
}

run_security_group() {
  run_make security
  run_make dependency-scan
}

run_infrastructure_group() {
  run_make terraform-check
  run_make ops-tests
  run_make docs-build
}

run_all_groups() {
  run_contracts_group
  run_make segmentor-image-smoke
  # The full local contract reuses one isolated database for browser and Go
  # integration checks. Hosted jobs invoke the same two groups independently.
  run_make test-frontend
  if [ "${SCRIBE_SKIP_PDF_EXPORT_SMOKE:-false}" != true ]; then run_make pdf-export-smoke; fi
  start_database
  SCRIBE_REQUIRE_BROWSER_BACKEND=true run_make test-browser
  SCRIBE_REQUIRE_TEST_DB=true run_make test-backend
  cleanup_database
  run_make triplet-sql-test
  run_make ocr-build-tags
  run_recovery_group
  run_security_group
  run_infrastructure_group
}

group="${1:-all}"
case "$group" in
  all) run_all_groups ;;
  contracts) run_contracts_group ;;
  test) run_test_group ;;
  frontend) run_frontend_group ;;
  backend) run_backend_group ;;
  integration) run_integration_group ;;
  browser) run_browser_group ;;
  recovery) run_recovery_group ;;
  security) run_security_group ;;
  infrastructure) run_infrastructure_group ;;
  segmentor) run_make segmentor-image-smoke ;;
  --list) printf '%s\n' contracts test frontend backend integration browser recovery security infrastructure segmentor ;;
  *)
    echo "Usage: $0 [all|contracts|test|frontend|backend|integration|browser|recovery|security|infrastructure|segmentor|--list]" >&2
    exit 2
    ;;
esac

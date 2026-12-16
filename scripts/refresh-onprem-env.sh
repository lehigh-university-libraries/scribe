#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

test -f .env || { echo "Create .env with SCRIBE_DEPLOYMENT_WORKSPACE first." >&2; exit 1; }
temporary_env="$(mktemp .env-refresh.XXXXXX)"
trap 'rm -f "$temporary_env"' EXIT
docker run --rm -i --user "$(id -u):$(id -g)" --group-add "$(stat -c %g secrets/GOOGLE_APPLICATION_CREDENTIALS)" --entrypoint /app/scribe-onprem-env \
  --mount "type=bind,src=$PWD/secrets/GOOGLE_APPLICATION_CREDENTIALS,dst=/run/vm-key,readonly" \
  -e GOOGLE_APPLICATION_CREDENTIALS=/run/vm-key \
  us-docker.pkg.dev/lehigh-lyrasis-catalyst/internal/scribe:main < .env > "$temporary_env"
chmod 600 "$temporary_env"
mv -f "$temporary_env" .env

#!/usr/bin/env bash
# Run on the VM as the same user that will run Docker Compose.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
docker login -u _json_key --password-stdin https://us-docker.pkg.dev \
  < secrets/GOOGLE_APPLICATION_CREDENTIALS

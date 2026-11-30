#!/bin/sh

set -eu

token_file="${TRIPLET_PRESENTATION_WRITE_TOKEN_FILE:-/run/secrets/triplet_presentation_write_token}"
if [ ! -r "${token_file}" ]; then
  echo "Triplet presentation write-token file is not readable." >&2
  exit 1
fi

TRIPLET_PRESENTATION_WRITE_TOKEN="$(tr -d '\r\n' < "${token_file}")"
if [ "${#TRIPLET_PRESENTATION_WRITE_TOKEN}" -lt 32 ]; then
  echo "Triplet presentation write token must contain at least 32 characters." >&2
  exit 1
fi
export TRIPLET_PRESENTATION_WRITE_TOKEN

if [ -n "${DATABASE_PASSWORD_FILE:-}" ]; then
  if [ ! -r "$DATABASE_PASSWORD_FILE" ]; then
    echo "Database password file is not readable." >&2
    exit 1
  fi
  password="$(cat "$DATABASE_PASSWORD_FILE")"
  if [ -z "$password" ]; then
    echo "Database password file is empty." >&2
    exit 1
  fi
  TRIPLET_DATABASE_DSN="scribe:${password}@tcp(mysql:3306)/triplet?parseTime=true"
  export TRIPLET_DATABASE_DSN
fi

exec /usr/local/bin/triplet "$@"

#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT
umask 077
printf %s 'local-password-file-test' > "$test_dir/password"
DATABASE_PASSWORD_FILE="$test_dir/password" sh docker-entrypoint.sh sh -c   '[ "$DATABASE_PASSWORD" = "local-password-file-test" ]'
for path in "$test_dir/missing" "$test_dir/empty"; do
  : > "$test_dir/empty"
  if DATABASE_PASSWORD_FILE="$path" sh docker-entrypoint.sh true >"$test_dir/output" 2>&1; then
    echo "Invalid database password file was accepted" >&2
    exit 1
  fi
done
echo "Database password-file entrypoint contract passed."

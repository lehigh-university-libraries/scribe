#!/usr/bin/env bash
set -euo pipefail
root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT
mkdir -p "$test_dir/scripts" "$test_dir/secrets" "$test_dir/bin"
cp "$root_dir/scripts/refresh-onprem-env.sh" "$test_dir/scripts/"
touch "$test_dir/secrets/GOOGLE_APPLICATION_CREDENTIALS"
printf 'SCRIBE_DEPLOYMENT_WORKSPACE=prod\nKEEP=original\n' > "$test_dir/.env"
cp "$test_dir/.env" "$test_dir/original"
cat > "$test_dir/bin/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${FAIL_REFRESH:-false}" == true ]]; then
  printf 'partial output\n'
  exit 1
fi
cat
printf 'REFRESHED=yes\n'
EOF
chmod +x "$test_dir/bin/docker"
export PATH="$test_dir/bin:$PATH"
if FAIL_REFRESH=true bash "$test_dir/scripts/refresh-onprem-env.sh"; then
  echo "failed refresh succeeded" >&2
  exit 1
fi
cmp "$test_dir/.env" "$test_dir/original"
bash "$test_dir/scripts/refresh-onprem-env.sh"
grep -qx 'KEEP=original' "$test_dir/.env"
grep -qx 'REFRESHED=yes' "$test_dir/.env"
test "$(stat -c %a "$test_dir/.env")" = 600
echo "On-prem environment refresh preserves settings and fails atomically."

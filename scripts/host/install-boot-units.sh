#!/usr/bin/env bash
# Install once on vos after both stacks have been verified manually.
set -euo pipefail
[[ $EUID == 0 ]] || { echo 'Run this installer with sudo.' >&2; exit 1; }
source_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/../systemd" && pwd)
for unit in scribe traefik; do
  if systemctl cat "$unit.service" >/dev/null 2>&1; then
    echo "Refusing to replace existing $unit.service; review it first." >&2
    exit 1
  fi
done
install -o root -g root -m 0644 "$source_dir/scribe.service" /etc/systemd/system/scribe.service
install -o root -g root -m 0644 "$source_dir/traefik.service" /etc/systemd/system/traefik.service
systemctl daemon-reload
systemctl enable scribe.service traefik.service
echo 'Boot units enabled. Running containers were not restarted.'

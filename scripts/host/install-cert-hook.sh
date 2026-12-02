#!/usr/bin/env bash
# Run from the checkout on vos. Never replace an existing host hook.
set -euo pipefail
[[ $EUID == 0 ]] || { echo 'Run this installer with sudo.' >&2; exit 1; }
source_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
target=/usr/local/sbin/local-cert-hook
[[ ! -e "$target" && ! -L "$target" ]] || { echo "Refusing to replace $target; review the existing hook." >&2; exit 1; }
install -o root -g root -m 0755 "$source_dir/local-cert-hook.sh" "$target"
"$target"

#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
export HOST_TLS_CERT="$fixture/cert.pem" HOST_TLS_KEY="$fixture/key.pem" TRAEFIK_DYNAMIC_CONFIG="$fixture/apps.yaml"
for kind in valid wrong-host expires; do
  names='DNS:scribe.lehigh.edu,DNS:livepoll.lehigh.edu,DNS:subscript.lehigh.edu'
  days=2
  if [[ $kind == wrong-host ]]; then names=DNS:wrong.example.org; fi
  if [[ $kind == expires ]]; then days=1; fi
  openssl req -x509 -newkey rsa:2048 -nodes -days "$days" -subj /CN=fixture \
    -addext "subjectAltName=$names" -keyout "$fixture/$kind.key" -out "$fixture/$kind.pem" 2>/dev/null
done
printf 'fixture\n' > "$TRAEFIK_DYNAMIC_CONFIG"
cp "$fixture/valid.pem" "$HOST_TLS_CERT"
cp "$fixture/valid.key" "$HOST_TLS_KEY"
export SSL_CERT_FILE="$fixture/valid.pem"
touch -t 200001010000 "$TRAEFIK_DYNAMIC_CONFIG"
bash scripts/host/local-cert-hook.sh
[[ $(stat -c %Y "$TRAEFIK_DYNAMIC_CONFIG") != 946684800 ]]
for kind in wrong-host expires mismatch; do
  touch -t 200001010000 "$TRAEFIK_DYNAMIC_CONFIG"
  if [[ $kind == mismatch ]]; then
    cp "$fixture/valid.pem" "$HOST_TLS_CERT"
    cp "$fixture/wrong-host.key" "$HOST_TLS_KEY"
    export SSL_CERT_FILE="$fixture/valid.pem"
  else
    cp "$fixture/$kind.pem" "$HOST_TLS_CERT"
    cp "$fixture/$kind.key" "$HOST_TLS_KEY"
    export SSL_CERT_FILE="$fixture/$kind.pem"
  fi
  if bash scripts/host/local-cert-hook.sh >/dev/null 2>&1; then
    echo "Accepted invalid certificate: $kind" >&2
    exit 1
  fi
  [[ $(stat -c %Y "$TRAEFIK_DYNAMIC_CONFIG") == 946684800 ]]
done
echo 'Certificate renewal accepts valid pairs and leaves config untouched on expiry, hostname or key errors.'

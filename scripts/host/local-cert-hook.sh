#!/usr/bin/env bash
# SET invokes this after delivering the certificate and key. Directory mounts
# expose replacements; touching the watched config makes Traefik reload them.
set -euo pipefail
cert=${HOST_TLS_CERT:-/etc/ssl/certs/le/lehigh.edu.pem}
key=${HOST_TLS_KEY:-/etc/ssl/private/le/lehigh.edu.key}
config=${TRAEFIK_DYNAMIC_CONFIG:-/opt/traefik/dynamic/apps.yaml}
openssl x509 -in "$cert" -noout -checkend 86400
for host in scribe.lehigh.edu livepoll.lehigh.edu subscript.lehigh.edu; do
  openssl verify -purpose sslserver -verify_hostname "$host" -untrusted "$cert" "$cert"
done
cert_key=$(openssl x509 -in "$cert" -pubkey -noout | openssl pkey -pubin -outform DER | sha256sum)
private_key=$(openssl pkey -in "$key" -passin pass: -pubout -outform DER | sha256sum)
[[ "$cert_key" == "$private_key" ]] || { echo 'Certificate and private key do not match' >&2; exit 1; }
[[ -f "$config" ]] || { echo "Missing Traefik dynamic configuration: $config" >&2; exit 1; }
touch -- "$config"
echo 'Validated host certificate; requested Traefik reload.'

#!/usr/bin/env bash
set -euo pipefail
fixture=$(mktemp -d)
name=scribe-tls-touch-$$
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  rm -rf "$fixture"
}
trap cleanup EXIT
for generation in old new; do
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=scribe.lehigh.edu -addext subjectAltName=DNS:scribe.lehigh.edu -keyout "$fixture/$generation.key" -out "$fixture/$generation.pem" 2>/dev/null
done
cat > "$fixture/traefik.yaml" <<'YAML'
entryPoints:
  websecure:
    address: ':8443'
providers:
  file:
    directory: /dynamic
    watch: true
YAML
cat > "$fixture/apps.yaml" <<'YAML'
tls:
  certificates:
    - certFile: /cert.pem
      keyFile: /key.pem
http:
  routers:
    fixture:
      rule: Host(`scribe.lehigh.edu`)
      entryPoints: [websecure]
      service: noop@internal
      tls: {}
YAML
docker create --name "$name" traefik:v3.7.16@sha256:1336e85aaed293bd63d005086e0dd013b04078b26aaeb1c18b26a2f928af7e65 --configFile=/traefik.yaml >/dev/null
docker cp "$fixture/traefik.yaml" "$name:/traefik.yaml"
mkdir "$fixture/dynamic"
cp "$fixture/apps.yaml" "$fixture/dynamic/apps.yaml"
docker cp "$fixture/dynamic" "$name:/dynamic"
docker cp "$fixture/old.pem" "$name:/cert.pem"
docker cp "$fixture/old.key" "$name:/key.pem"
docker start "$name" >/dev/null
getcert() {
  docker run --rm --network "container:$name" --entrypoint sh ghcr.io/lehigh-university-libraries/mysql-backup:main@sha256:a56fd24b86978b3949d7972f28e5c5902647f04b82a66ff539f05f02a1700ec7 -c 'echo | openssl s_client -connect 127.0.0.1:8443 -servername scribe.lehigh.edu 2>/dev/null | openssl x509 -noout -fingerprint -sha256'
}
sleep 3
old=$(getcert)
docker cp "$fixture/new.pem" "$name:/cert.pem"
docker cp "$fixture/new.key" "$name:/key.pem"
test "$(getcert)" = "$old"
docker exec "$name" touch /dynamic/apps.yaml
sleep 3
new=$(getcert)
printf 'Before: %s\nAfter: %s\n' "$old" "$new"
test "$old" != "$new"
test "$new" = "$(openssl x509 -in "$fixture/new.pem" -noout -fingerprint -sha256)"

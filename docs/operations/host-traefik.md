# Host Traefik edge for Scribe and livepoll

Traefik runs from `/opt/traefik` on `vos.cc.lehigh.edu`. It is a separate Compose edge,
outside the application's base Compose stack. Only Traefik publishes host
ports 80/443. Applications are reached through dedicated Docker bridge networks;
Traefik does not use host networking or the Docker socket.

| Public host | Destination |
| --- | --- |
| `scribe.lehigh.edu` | `http://scribe-frontend:8888` on `scribe-edge` |
| `livepoll.lehigh.edu` | `http://livepoll:80` on `livepoll-edge` |
| `subscript.lehigh.edu` | Permanent redirect to `https://scribe.lehigh.edu`, preserving path and query |

HTTP requests for Scribe and livepoll redirect to HTTPS. HTTP and HTTPS
requests for subscript redirect directly to Scribe. Port 10002 is no longer
used by this edge. Unknown hosts receive 404 responses.

Scribe creates the internal `scribe-edge` network and attaches only its frontend
with the alias `scribe-frontend`. The frontend also remains on Scribe's private
application network to reach API and Triplet. No production Scribe service
publishes a host port. The development override still publishes port 80 for
direct local browser access.

The supplied `livepoll.override.yaml` removes the frontend and backend host
bindings from `/opt/quick-poll-live/docker-compose.yml`. It attaches the frontend
on container port 80 to an internal `livepoll-edge` network with alias `livepoll`,
preserving the default network used for backend and Redis communication.
Compose must support `!reset` (version 2.24.0 or later).
Traefik joins both edge networks, keeping the two applications' backend networks
separate. Its own default bridge network supplies the published public listener.

The installed files come from `conf/host-traefik/`. After changing the checked-in
configuration, copy the updated files into `/opt/traefik`, then run
`docker compose config --quiet`, `docker compose pull`, and
`docker compose up -d --wait` from that directory. Both application edge
networks must already exist. Normal Scribe image updates do not require a
Traefik restart.

The livepoll override is installed as
`/opt/quick-poll-live/docker-compose.override.yml`, which Compose automatically
loads on application updates. Keep that override when recreating livepoll.

The certificate must cover all three hostnames, including the redirect host,
and include its intermediate chain:

- `/etc/ssl/certs/le/lehigh.edu.pem`
- `/etc/ssl/private/le/lehigh.edu.key`

The certificate directories are mounted read-only. If either path is a symlink,
its target must also be available inside these mounted directories. Keep the
private key restricted to root. Certificate renewal stays with the host's
existing SET process, which invokes `/usr/local/sbin/local-cert-hook` after
delivering the pair. Install the repository's hook on vos with
`sudo bash scripts/host/install-cert-hook.sh` from `/opt/scribe`. The installer
refuses to replace any existing hook and immediately validates the current pair.
Keep the installed hook, `/opt/traefik`, its dynamic directory and configuration
root-owned and unwritable by other users. SET must report a nonzero hook exit
as a renewal failure.

The hook verifies the trust chain, all three hostnames, at least 24 hours of
remaining validity, and matching public keys before touching
`/opt/traefik/dynamic/apps.yaml`. Traefik's watched file provider then reloads
the certificate without restarting either application. This relies on the
existing **directory** mounts: individual certificate-file bind mounts would
retain replaced inodes and require recreation. A failed validation leaves the
dynamic configuration untouched; repair the delivered pair and rerun
`sudo /usr/local/sbin/local-cert-hook`. Check the served certificate for all
three names after installation and renewal, including its expiry and issuer.

Traefik trusts no upstream forwarded headers: it is the public TLS edge, not
a downstream proxy. Incoming `X-Forwarded-*` values are replaced, producing
the one client IP required by Scribe's `proxy` mode. The middleware separately
removes untrusted RFC 7239 `Forwarded`. Do not enable `insecure` forwarding or
add trusted proxies without reviewing Scribe's exact-hop contract.
See [Traefik entry points](https://doc.traefik.io/traefik/reference/install-configuration/entrypoints/).

Scribe responses flush immediately, with no buffering middleware. TLS request
reads and upstream response headers allow fifteen minutes, and responses have
no write deadline for SSE. WebSocket upgrades for livepoll use Traefik's normal
HTTP proxy behavior. Access logs omit request URLs, query strings, and headers
to avoid recording login or review tokens. The dashboard and Docker provider
are disabled; there is no Docker socket mount. Health checks bind only
container-loopback port 19090; that port is not published to the host.

DNS points all three names to this VM. Retain the OAuth redirect
`https://scribe.lehigh.edu/auth/callback/google`. After updates, test real
login, transcription/SSE, uploads, publication, PDF export, and livepoll voting
and live updates. Routing checks alone do not verify those business flows.

## SET host integration review

This deployment retains its existing MySQL 8.4 volumes and private database
network. Moving to SET Galera/HAProxy would be a separate database migration.
The nightly Buildkit copies and renewal hook above fit the current topology.

Before changing host-wide settings, inventory SET's Docker data root,
containerd storage, syslog/ELK forwarding, syslog rotation, existing firewall
rules, and allocated Docker subnets. Preserve livepoll and other stacks;
application updates must not restart the Docker daemon or replace host rules.
The current Compose networks use Docker's address allocation; reserve explicit
non-overlapping subnets only after checking the host and campus routes.

Lehigh's host-wide `docker-autoheal` monitors all containers, including stopped
ones. Scribe retains a successful, exited `triplet-migrate` container as a
startup dependency, so enabling that monitor unchanged would restart the
migration job. Resolve this lifecycle conflict before installing autoheal.
Existing `unless-stopped` restart policies cover process exits, not hung
processes. Confirm both Compose projects recover after an approved host reboot.

The edge currently has no Turnstile/captcha-protect integration. Adding the SET
browser challenge requires host-specific credentials and route tests preserving
OAuth callbacks, Connect APIs, IIIF, SSE, and livepoll clients. Do not apply a
blanket challenge to these routes or assume the renewal/backup changes supply
bot protection. Host monitoring, off-VM backup transport, and these remaining
host settings require verification on vos; repository tests cannot attest them.

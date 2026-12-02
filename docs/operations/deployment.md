# Deployment

Production runs from `/opt/scribe` on `vos.cc.lehigh.edu`, serving
`https://scribe.lehigh.edu`. Docker Compose runs the frontend, API, MySQL 8.4,
database-polling worker, Triplet, PDF converter, and nightly database backups. Traefik runs separately
from `/opt/traefik`, serving Scribe and livepoll and redirecting subscript to
Scribe. See [host Traefik](host-traefik.md).

GCP runs authenticated OCR/GPU inference. Secret Manager holds OAuth and
provider credentials. Terraform manages inference, IAM, the VM service-account
key, and retained cloud storage; application databases and uploads live on the VM.

## Release an update

1. Push the reviewed commits to `main`.
2. Wait for **Terraform Apply** to succeed. It runs CI, builds and pushes the
   backend, frontend, and SQL-backed Triplet images, and applies production
   Terraform. Terraform resolves the `main` image tags to immutable digests.
3. Open the workflow's **deploy / terraform** job summary. Copy its three
   **VM image settings** into `/opt/scribe/.env`: `SCRIBE_API_IMAGE`,
   `SCRIBE_FRONTEND_IMAGE`, and `TRIPLET_IMAGE`. Preserve all other settings,
   particularly `SCRIBE_DATA_GENERATION`, `SCRIBE_SECRETS_GID`, and local tokens.
4. In `/opt/scribe`, update the checkout to the released commit and run
   `make pull up` as the user that normally runs Docker there.
5. Verify service health and the application through HTTPS before declaring
   the release complete.

The workflow does not SSH to the VM or restart its containers. `make pull`
authenticates Docker with the VM key and pulls the image digests already
configured in `.env`; it does **not** select newer digests. `make up` generates
missing local secrets and starts/recreates services, waiting up to 180 seconds
for health checks. It preserves named volumes. Updating only the checkout or
pulling an unchanged digest does not update the running application.

The same three image settings are available on a trusted operator workstation
with access to production Terraform state:

```bash
TF_WORKSPACE=prod terraform -chdir=terraform output -json onprem_environment |
  jq -r 'to_entries[] | select(.key == "SCRIBE_API_IMAGE" or .key == "SCRIBE_FRONTEND_IMAGE" or .key == "TRIPLET_IMAGE") | "\(.key)=\(.value)"'
```

Record the previous image settings before changing them. A previous image may
be used only if it is compatible with the current database schema. Database
rollback requires a coordinated restore; see [backup and restore](backup-restore.md).

## VM configuration

Production uses the base `docker-compose.yaml`, with no development override.
The VM needs Docker Engine, Compose 2.24.4 or newer, Make, and Git. Go, Node,
Terraform, and gcloud are not required on the VM. Keep `.env` mode 600 and
protect the `secrets` directory. Nonsecret bind mounts such as
`triplet.config.yaml` and `scripts/triplet-entrypoint.sh` must be readable by
container users; do not clone the checkout with a restrictive `umask 077`.

After manually verifying both stacks, run
`sudo bash scripts/host/install-boot-units.sh` once from `/opt/scribe` to enable
the supplied Scribe and shared Traefik systemd boot units. It refuses existing
units and does not restart running containers. Units use the installed `.env`
and cached images; they do not pull images or generate credentials at boot.
Scribe starts after Docker, then Traefik starts after Scribe when both units
are scheduled. Traefik does not require Scribe to be healthy to serve livepoll;
keep livepoll's existing restart/boot arrangement and its network in place.
Check both units and real HTTPS after an approved reboot. Stopping
`traefik.service` affects all three public hostnames.

Required production settings include:

- `PUBLIC_BASE_URL=https://scribe.lehigh.edu`
- `SCRIBE_DEPLOYMENT_WORKSPACE=prod`
- `SECRET_MANAGER_PROJECT_ID=lehigh-lyrasis-catalyst`
- `SECRET_MANAGER_PREFIX=scribe-secret`
- The three digest-pinned image settings from Terraform.

Preserve `SCRIBE_DATA_GENERATION`: it selects the existing persistent volumes.
The `scribe` and `triplet` databases, uploads, `.env`, and secret files are durable.
Derivative caches are disposable. Never use `docker compose down --volumes`
on production. Keep off-VM backups and test isolated restores.

`make up` manages local database passwords and application tokens through
Compose secrets. The API and worker receive the VM key read-only at
`/run/secrets/GOOGLE_APPLICATION_CREDENTIALS`; frontend, MySQL, Triplet, and PDF
export do not receive it. Triplet reads the shared uploads volume and uses its
own SQL database. Its finite schema migration must succeed before Triplet
starts, and API migrations complete before the worker starts.

MySQL initialization SQL runs only for a fresh volume. If repairing a missing
Triplet database grant, run the idempotent `conf/mysql/10-triplet.sql` as MySQL
root before retrying the Triplet migration. This creates the database if needed
and grants the existing `scribe` user access without replacing tables.

## Registry and inference authentication

Terraform grants the VM service account `roles/artifactregistry.reader` only
on the shared `internal` repository, deployment-scoped Secret Manager access,
and invocation of registered inference services. It does not need Cloud SQL,
GCS data access, Pub/Sub, or Terraform permissions.

`login-onprem-registry.sh`, also called by `make pull`, authenticates Docker
using `secrets/GOOGLE_APPLICATION_CREDENTIALS` and `_json_key`. Run Docker as the
same user consistently: sudo uses root's separate Docker configuration. Docker
stores the key in that user's credential configuration, so protect it along
with the original key. Login again after key rotation. See
[Artifact Registry authentication](https://docs.cloud.google.com/artifact-registry/docs/docker/authentication#json-key).

Inference requests use cached audience-bound ID tokens minted from the VM
identity. Provider and segmentor URLs/audiences are registered server
configuration, not workspace-controlled endpoints. See [configuration](configuration.md).

## HTTPS and verification

Only Traefik publishes host ports 80/443. It reaches the Scribe frontend at
`http://scribe-frontend:8888` through the private `scribe-edge` Docker network.
It preserves Host, replaces untrusted forwarding headers with one client IP,
sets HTTPS forwarding metadata, and allows SSE and long uploads. The frontend
runs in `proxy` mode and the API trusts the frontend service for forwarding.

Register `https://scribe.lehigh.edu/auth/callback/google` on the Google OAuth
client. After an update, check login, existing images, transcription/SSE,
correction/save/reload, publication, IIIF, PDF export, and livepoll voting/live
updates. Also verify the subscript redirect preserves paths and queries.
A health response alone does not prove those business operations.

## Apply

Protected production GitHub settings are `ONPREM_ENABLED=true`,
`CLOUD_APPLICATION_ENABLED=false`, and
`ONPREM_PUBLIC_BASE_URL=https://scribe.lehigh.edu`. The cloud application and
Cloud SQL have been retired; keep the cloud application disabled.

Normal pushes apply Terraform automatically. For an operator-driven plan or
apply, use the production workspace from a trusted checkout with GCP access:

```bash
GCLOUD_PROJECT=lehigh-lyrasis-catalyst make tf-prod ACTION=plan
GCLOUD_PROJECT=lehigh-lyrasis-catalyst make tf-prod ACTION=apply
```

Terraform state contains the sensitive VM key. Restrict state access and never
print the key in CI, build arguments, logs, or artifacts.

## Rotate the VM key

Rotation is manual. Use a maintenance window: replacing the key invalidates the
old one before the VM has the replacement, temporarily interrupting registry,
Secret Manager, and inference access.

On a trusted operator workstation with production state access:

```bash
GCLOUD_PROJECT=lehigh-lyrasis-catalyst make tf-prod ACTION=apply \
  ARGS='-replace=google_service_account_key.onprem[0]'
umask 077
terraform -chdir=terraform output -raw onprem_credentials > GOOGLE_APPLICATION_CREDENTIALS.new
```

Transfer the replacement securely into the VM's ignored `secrets/` directory.
Install it as `secrets/GOOGLE_APPLICATION_CREDENTIALS`, mode 640 with the
`secrets` directory's group, then force-recreate API and worker with
`docker compose up -d --wait --force-recreate api worker`. Restarting alone
keeps the old file mount. Run `login-onprem-registry.sh` again, verify a real
transcription, and remove the temporary operator and VM copies of the new key.

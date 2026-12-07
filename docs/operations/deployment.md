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
   Terraform. Terraform resolves cloud inference tags to immutable digests.
3. In `/opt/scribe`, run `git pull --ff-only`, then
   `make pull up` as the user that normally runs Docker there.
4. Verify service health and the application through HTTPS before declaring
   the release complete.

The workflow does not SSH to the VM or restart its containers. `make pull`
authenticates Docker with the VM key and pulls the three application images
hardcoded to `:main` in Compose. Old `SCRIBE_API_IMAGE`,
`SCRIBE_FRONTEND_IMAGE`, and `TRIPLET_IMAGE` entries in `.env` are ignored and
can be removed; no image settings need editing on routine updates. `make up` generates
missing local secrets and starts/recreates services, waiting up to 180 seconds
for health checks. It preserves named volumes. Updating only the checkout or
running `make up` without first pulling does not select the new images. Wait
for the whole workflow to succeed and avoid pulling while the next release is
still publishing its images. Preserve `SCRIBE_DATA_GENERATION`,
`SCRIBE_SECRETS_GID`, and local tokens across checkout updates.

Record the running images' actual digests before updating. A previous image may
be used only if it is compatible with the current database schema. Database
rollback requires a coordinated restore; see [backup and restore](backup-restore.md).

Existing uploads owned by UID 10001 must be manually changed to UID 100 with
the API and worker stopped before starting the new image.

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

## Chandra OCR 2

The existing **Build OCR Images** workflow reads the `chandra` entry in
`config/ocr.yaml`, builds `Dockerfile.chandra`, and publishes
`internal/scribe-chandra2-q4:main`. The normal production Terraform apply
resolves that tag to a digest and creates the private, prod-owned Cloud Run
service in `us-east4`. Preview/dev runtime identities can invoke the shared
service; the dev external OCR identity cannot. No public invoker binding or
workspace API key is used.

The image contains Datalab's BF16 Chandra OCR 2 checkpoint, pinned to a Hugging
Face revision with its weights verified by SHA-256. The vLLM CUDA image is
digest-pinned. The service requests one L4, 8 CPUs and 32 GiB RAM, with one concurrent request, at most one instance,
and zero warm instances. A cold start takes over five minutes, so Scribe waits
up to the 600-second Cloud Run request timeout for Chandra and LightOn. Both
vLLM images cap page images at 8,388,608 pixels (8,192 visual tokens) so the
8,192-token output budget still fits inside `--max-model-len 18000`; without the
cap a large scan fills the context and every page ends at the output limit.
The model has no document-storage access. It accepts
only requests authenticated by the authorized runtime identities.

For the first VM release with Chandra, copy `CHANDRA_URL` and
`CHANDRA_AUDIENCE` from Terraform's `onprem_environment` output into the VM's
`.env`, then use the usual `make pull up` release procedure. They are nonsecret
service root URLs. Do not put `/v1/chat/completions` in these values. Later
image updates keep the endpoint stable and follow the existing push/apply flow.

When that endpoint is configured, startup seeds **Medieval manuscripts + Chandra** with
provider `chandra`, model `chandra2-bf16`, Kraken line geometry and the manuscript
profile. This is the preferred medieval context; the separate Gemini and
CATMuS contexts remain available for comparison. It does not change the global
Letters default or rewrite workspace-owned contexts.

Chandra and LightOn do not follow the page-level JSON line-assignment task
that other providers use, so Scribe sends them one cropped canonical line per
request. The text maps to its line ID by construction. Each line is checkpointed and
published to the editor as it finishes, and a failed or unreadable crop fails
only that line. Because the services allow one concurrent request, a
warm page of 100 lines takes roughly one to two minutes. Evaluate
transcription accuracy on representative medieval pages
before drawing quality conclusions. Model
startup requires a GPU runtime; building the image verifies artifacts but does
not establish GPU inference health. Check authenticated `/health` and the
actual page-processing result after rollout.

## LightOnOCR 3 4B

The OCR image workflow builds the pinned official BF16 LightOnOCR 3 4B
checkpoint into a private Cloud Run GPU service alongside Chandra. Add
`LIGHTON_URL` and `LIGHTON_AUDIENCE` from Terraform's `onprem_environment`
output to the VM environment on the first release. The model is available as
**Medieval manuscripts + LightOnOCR** when configured.

Both hosted readers also have letter and newspaper presets with Kraken or
layout-assisted Kraken line segmentation. The reprocessing selector displays
the segmentor for each context.

LightOn runs in its native grounding mode on each line crop; Scribe keeps the
block text, or the plain text when a crop returns no block header. Evaluate
accuracy on representative manuscripts before relying on it.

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
hardcoded to `:main` in Compose. It then uses the pulled API image and VM key
to refresh Terraform-managed values in `.env` from Secret Manager. It preserves
other local settings and any existing `SCRIBE_DATA_GENERATION`. If the refresh
fails, the existing `.env` is left intact and `make pull` fails. Old `SCRIBE_API_IMAGE`,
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
and invocation of registered inference services. It also grants access to the
dedicated `scribe-onprem-environment` secret containing the non-secret
`onprem_environment` Terraform output. The VM does not read Terraform state,
which contains credentials, and needs no Cloud SQL, GCS, Pub/Sub, or Terraform
permissions. The release apply must create the secret and grant before the VM
can run the new `make pull`.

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

## Cloud Run LightOnOCR

The OCR image pipeline builds the pinned LightOnOCR 3 4B model for Cloud Run.
After the image is published and Terraform is applied in production, run
`make pull up` on the VM to refresh `LIGHTON_URL` and `LIGHTON_AUDIENCE` and
recreate the API and worker. The VM identity receives the private service's invoker role.
Verify a transcription before retiring any existing on-premises deployment.

LightOn transcribes each canonical line crop in image-only mode. Scribe keeps
the line geometry and checkpoints each completed line.

## Stop processing

To halt processing and new uploads on the Scribe VM, run
`docker compose stop api worker`. This interrupts active work and also makes
the Scribe API unavailable. Jobs already in the durable queue are retained;
they can resume when the services restart with `docker compose up -d api worker`.
Stopping the worker alone does not stop uploads processed by API requests.
Individual transcription jobs can be canceled through the transcription API;
stopping the services does not cancel or delete queued jobs.

The on-prem database worker pool sends GLM-OCR requests from workers 1 and 2
to `https://ollama.cc.lehigh.edu` and worker 3 to the authenticated Cloud Run
service in `us-east4`. The on-prem Ollama server must have `glm-ocr:bf16`
installed and support two parallel requests. Segmentor and LightOnOCR routes
remain numbered Cloud Run services, one per worker. After applying Terraform,
run `make pull up` on the VM to refresh `SCRIBE_HOSTED_REPLICAS_JSON` and
recreate the containers with the updated image and environment. The Terraform
change removes the two extra Cloud Run GLM-OCR services.

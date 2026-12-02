# Deployment

The on-prem runtime uses Docker Compose for the frontend, API, database,
polling workers, Triplet, and PDF converter. GCP retains authenticated OCR and
GPU inference services. Secret Manager retains OAuth and provider credentials;
application data and uploads live on the VM. Terraform still owns cloud
resources and resolves image tags to immutable digests.

## Retired cloud application

Cloud SQL and Terraform-managed alert policies were removed on 2026-11-30.
Terraform no longer declares SQL instances, databases, users, SQL networking,
SQL IAM grants, or alert policies. The dependent Cloud Run application, worker,
schema jobs, and delivery paths are also removed. Inference, VM credentials,
Secret Manager, and retained upload/backup storage remain managed.

Set `ONPREM_ENABLED=true`, `CLOUD_APPLICATION_ENABLED=false`, and the VM public
origin in the protected deployment environment. Enabling the retired cloud
application is rejected. A normal refreshed plan reconciles resources already
deleted in GCP; no state removal or import is needed for those resources.
Review the plan before applying because remaining retired application resources
will be destroyed. The historical cloud setup and cost procedures below are
reference material only and must not be used to recreate the retired runtime.

## Cutover decisions

Recorded 2026-11-30. The runtime and migration described here are implemented;
operators must still prove an isolated restore before live cutover.

| Decision | Status |
| --- | --- |
| One Compose runtime: `docker-compose.yaml` fully expresses production, and development adds only `docker-compose.override.yaml`. `make up` is the same command in both. | Implemented. |
| Runtime scripts and Make targets contain no cloud tooling. Terraform targets (`make tf-dev`, `tf-prod`, `tf-preview`) remain for the Cloud Run inference services. | Implemented. |
| Secret Manager remains the source of OAuth and provider credentials in dev and prod. Vault and `vault-init` are removed. | Implemented. |
| The database is MySQL 8.4 in dev and prod, the same engine and major version as Cloud SQL. | Implemented. |
| The database password is a locally generated file, not a Secret Manager value. | Implemented. |
| Restored IIIF IDs are rewritten from the Cloud Run origin to `PUBLIC_BASE_URL` by a reviewed Go migration. | Implemented. |
| The VM service-account key is rotated manually by an operator using the [key rotation](#rotate-the-vm-key) procedure. Scheduled rotation is deferred. | Manual procedure documented. |
| Moving an inference model between Cloud Run and on-prem changes only its URL and audience. An empty audience means no authentication. | Implemented. |

**One Compose runtime.** Production is the base `docker-compose.yaml` with no
other file: no `COMPOSE_FILE` list, no profiles, no production overlay. The
differences between environments are values in `.env` (public origin, image
digests, Secret Manager project and workspace, model endpoints), never
different files or commands. Development copies
`docker-compose.override-example.yaml` to the ignored
`docker-compose.override.yaml`, which Compose loads automatically, to add
local builds, publish the frontend on port 80 in `direct` edge mode, and run a
local segmentor. The VM never has an override file.

**No cloud tooling in scripts or Make.** `make up` generates local secrets and
runs `docker compose up`; it never calls `gcloud`, Vault, or Terraform.
Cloud work belongs to Terraform and the GitHub deploy workflow. Workflows that
need the OCR image matrix call `go run ./cmd/ocr-matrix` directly.

**Secrets.** API and worker read OAuth and provider credentials from Secret
Manager using `SECRET_MANAGER_PROJECT_ID`, `SECRET_MANAGER_PREFIX`,
`SCRIBE_DEPLOYMENT_WORKSPACE`, and the service-account key at
`secrets/GOOGLE_APPLICATION_CREDENTIALS`. Development uses the dev workspace
and its `vm-scribe-dev` key; production uses the prod workspace and
`vm-scribe`. Workspace provider keys keep their Secret Manager lifecycle.

**Database password.** The database is local, so its password does not belong
in GCP. `generate-secrets.sh` creates `secrets/mysql_password` and
`secrets/mysql_root_password` like the other local tokens. The entrypoint
reads `DATABASE_PASSWORD_FILE` into `DATABASE_PASSWORD`, following the
existing `*_FILE` pattern in `docker-entrypoint.sh`. `config.LoadSecrets` uses
that value when it is set and reads the secret backend's database path only
when it is not. Triplet builds its DSN from the same password file in
`scripts/triplet-entrypoint.sh`, so there is no separate DSN secret.

**Database engine.** Cloud SQL runs MySQL 8.4 and the repository already proves
migrations, tenancy, revisions, job claims, and backup/restore against pinned
`mysql:8.4.8` (`make test-mysql`, `make backup-restore-smoke`). MariaDB has no
supported migration path from MySQL 8.x: only a logical dump works, and the
production dump uses `utf8mb4_0900_ai_ci` on 34 tables, a collation MariaDB
only aliases. Using MySQL 8.4 makes the restore a same-version
`mysqldump`/`mysql` round trip and keeps production on the engine its acceptance
evidence covers. Development switches too, so dev and prod run the same
engine; existing local MariaDB volumes are not migrated.

**IIIF ID rewrite.** Canonical AnnotationPages and Triplet publications persist
absolute IDs that embed the Cloud Run origin, which cutover deletes. A one-shot Go
command, run once after restore and before the VM accepts writes, rewrites the
`scribe` and `triplet` databases from an explicit `--from` origin to an
explicit `--to` origin. It must:

- match only the exact origin prefix, never a substring or a guessed host;
- report the rows and resources it would change in a dry-run mode, and apply
  them in one transaction per database;
- be idempotent, so a second run changes nothing;
- rebuild derived state (search, exports, metrics) instead of rewriting it;
- ship with tests against MySQL 8.4, including a page whose text contains the
  old origin and must not change.

**Inference endpoint portability.** The application already treats each model
endpoint as a URL plus an optional audience, mints Google ID tokens only when an
audience is set, and accepts `http://` URLs without one. Compose must accept an
empty audience, any validation must check "audience empty, or HTTPS on the
same origin as the URL" rather than require `*.run.app`, and a model's own
endpoint entry must be authoritative so an empty per-model audience does not
inherit the default Cloud Run audience
(`internal/providerregistry/registry.go`, the Ollama and segmentation
fallbacks).

## Prepare the VM runtime

Use a Linux VM with Docker Engine and Compose 2.24.4 or newer, persistent
storage, and outbound HTTPS to Google token, Secret Manager, and registered
Cloud Run endpoints. The VM runtime identity does not need GCS, Cloud SQL,
Pub/Sub, or Terraform permissions. Terraform grants the VM service account
`roles/artifactregistry.reader` on the shared `internal` repository only.
Apply the updated prod Terraform configuration before pulling images.
Run `login-onprem-registry.sh` on the VM as the same user that runs Docker
Compose; it uses `secrets/GOOGLE_APPLICATION_CREDENTIALS` with Docker's
`_json_key` login. The cutover file runs this before pulling images.
Docker stores the credential in that user's Docker configuration, so protect
it along with the original key. Login again after rotating the VM key.
This avoids expiring operator access tokens and requires no VM gcloud install.
See [Artifact Registry authentication](https://docs.cloud.google.com/artifact-registry/docs/docker/authentication#json-key).
Do not install operator gcloud ADC in containers.

In the existing prod Terraform workspace, first prepare the identity while
keeping the cloud application available:

```bash
export TF_VAR_onprem_enabled=true
export TF_VAR_onprem_public_base_url=https://scribe.lehigh.edu
export TF_VAR_cloud_application_enabled=false
GCLOUD_PROJECT=YOUR_PROJECT make tf-prod ACTION=plan
GCLOUD_PROJECT=YOUR_PROJECT make tf-prod ACTION=apply
```

This apply creates `vm-scribe`, its JSON service-account key, inference-service
`roles/run.invoker` bindings, and deployment-scoped Secret Manager permissions.
It also clears deletion protection on the two Cloud Run application services
for the later cutover. It does not delete the existing database or uploads.
The default flags preserve existing cloud deployments until explicitly changed.
Dev uses its own `vm-scribe-dev` identity; previews cannot provision VM keys.

The Lehigh production target is `vos.cc.lehigh.edu`, serving
`https://scribe.lehigh.edu`. Use that canonical origin consistently for
Terraform, the VM TLS proxy, DNS, and the OAuth callback.

Cloud Run uses audience-bound ID tokens, not OAuth scopes on the key. The
runtime already mints and caches these tokens through ADC using each registered
URL/audience pair. See Google's [service authentication guidance](https://docs.cloud.google.com/run/docs/authenticating/service-to-service).
The key is a sensitive Terraform output and is also present in Terraform
state: restrict state access and never export it through GitHub logs, artifacts,
or build arguments. See the [provider's key state warning](https://registry.terraform.io/providers/hashicorp/google/latest/docs/resources/google_service_account_key).

On a trusted operator checkout with access to this state, export the VM's
`.env` and key (do not overwrite an existing deployment's `.env` or secrets):

```bash
umask 077
mkdir -p secrets
terraform -chdir=terraform output -json onprem_environment |
  jq -r 'to_entries[] | "\(.key)=\(.value | @sh)"' > scribe.env
terraform -chdir=terraform output -raw onprem_credentials > secrets/GOOGLE_APPLICATION_CREDENTIALS.export
```

Transfer `scribe.env` and the credential export securely to the VM checkout,
keeping the credential export under the ignored `secrets/` directory. Install them
as `.env` (mode 600) and `secrets/GOOGLE_APPLICATION_CREDENTIALS` (mode 640,
group of the `secrets` directory), and start the runtime with the same command
used in development:

```bash
set -eu
test ! -e .env && test ! -e docker-compose.override.yaml
test ! -e secrets/GOOGLE_APPLICATION_CREDENTIALS
install -m 600 scribe.env .env
mkdir -p secrets
install -m 640 -g "$(stat -c %g secrets)" secrets/GOOGLE_APPLICATION_CREDENTIALS.export \
  secrets/GOOGLE_APPLICATION_CREDENTIALS
rm secrets/GOOGLE_APPLICATION_CREDENTIALS.export
make up
docker compose ps
docker compose exec -T frontend node -e \
  'fetch("http://127.0.0.1:8888/healthz",{headers:{"X-Forwarded-Proto":"https","X-Forwarded-For":"127.0.0.1"}}).then(r=>{if(!r.ok)process.exit(1)}).catch(()=>process.exit(1))'
```

`make up` generates the local database passwords and application tokens,
sets container-readable file permissions, and starts the base Compose file.
API and worker receive the key as a read-only Compose secret at
`/run/secrets/GOOGLE_APPLICATION_CREDENTIALS`; the environment variable points
there. Frontend, database, Triplet, and PDF export never receive the key.

No inference container runs on the VM. Workers poll the local database, uploads
share a durable local volume, and Triplet stores publications in the local
`triplet` database. Its finite schema migration must succeed before Triplet
starts; API migrations complete before the worker starts. The database init SQL
runs only for a fresh volume; when adopting an existing database, create
`triplet` and grant the `scribe` user access using `conf/mysql/10-triplet.sql`
first.

## HTTPS edge and cutover

For `vos.cc.lehigh.edu`, use the [host Traefik configuration](host-traefik.md)
to replace Apache while retaining livepoll and redirecting subscript to Scribe.

Connect Traefik to the `scribe-edge` Docker network and send requests to
`http://scribe-frontend:8888`, preserve the canonical `Host`, replace `X-Forwarded-For`
with exactly one validated client IP, and set `X-Forwarded-Proto: https`.
Never append an untrusted incoming forwarding chain. Set timeouts for SSE and
large uploads, and disable SSE buffering. No application service publishes a
host port; only Traefik publishes ports 80/443. The frontend's `proxy` mode enforces
the HTTPS and single-client forwarding contract and canonical origin. The API
trusts only the frontend service for forwarded headers. The runtime has no
Traefik or Vault service.

Register `PUBLIC_BASE_URL/auth/callback/google` on the OAuth client, then verify
login, uploads, a real GPU transcription, correction/save/reload, publication,
IIIF, PDF export, and worker recovery through the public HTTPS origin. A health
response alone does not prove those cross-service operations.

For existing data, stop admissions and drain cloud jobs before taking a final
coordinated snapshot. Stop the old cloud runtime before allowing VM writes.
Restore **both** `scribe` and `triplet` SQL databases and copy source objects
under the GCS upload prefix into the VM uploads volume, preserving their
immutable basenames and ownership (UID 10001). Restore existing pagination and
Triplet tokens when continuity is required. Follow the
[backup/restore procedure](backup-restore.md) and prove a restore on an isolated
VM first. SQL and GCS copies are operator operations using a separate identity;
the VM key cannot read cloud data. Changing a public origin does not rewrite
persisted IIIF IDs by itself: after restore and before the VM accepts writes,
dry-run and then apply the IIIF ID rewrite below, then verify
canonical and published references through the public origin.

After verification, disable cloud application compute and delivery:

```bash
export TF_VAR_cloud_application_enabled=false
GCLOUD_PROJECT=YOUR_PROJECT make tf-prod ACTION=plan
GCLOUD_PROJECT=YOUR_PROJECT make tf-prod ACTION=apply
```

The plan removes cloud frontend/API/worker containers, their migration and
backend-readiness jobs, worker push subscriptions, and maintenance scheduler.
It retains inference services and their deep readiness probe, GCS
uploads/backups, and secrets. Cloud SQL and its dependent runtime are retired.
Retiring retained data resources is a separate operation after the restore
and retention window are accepted; do not destroy the Terraform workspace.
Set protected GitHub environment variables `ONPREM_ENABLED=true`,
`CLOUD_APPLICATION_ENABLED=false`, and `ONPREM_PUBLIC_BASE_URL` to the same
values **before the next automatic production apply**. CI continues to build
images and apply inference/IAM changes; VM image updates use the exported
digests in `.env` and `make up`. There is no automatic VM SSH deploy.

Back up the local SQL databases, uploads, and secrets off the VM; the retained
cloud backups do not cover new VM writes. Monitor Compose health, local disk,
database backups, worker queue depth, and logs. Google telemetry remains off by
default for this identity. Roll back before VM writes by restoring the cloud
flag and routing; after VM writes, quiesce and restore current VM data into the
rollback target first. Never run two writable copies of the dataset.

An organization policy forbidding key creation must be resolved before this
deployment can start.

## Rewrite restored IIIF origins

Drain or cancel unfinished transcription jobs, then stop the serving processes.
The migration refuses pending/running jobs or running attempts so a restored
checkpoint cannot overwrite relocated identities. Keep frontend, API, worker,
and Triplet stopped until both databases have been rewritten.

Run these commands from the VM checkout after installing its production `.env`
and VM key and restoring both databases. They use the release images and the
private Compose network; neither a host Go installation nor a published MySQL
port is needed. Generate missing local secret files, start only MySQL, and
apply both current schemas with the packaged migration commands:

```bash
set -eu
docker compose stop frontend api worker triplet
bash generate-secrets.sh
docker compose up -d --wait mysql
docker compose exec -T mysql sh -c \
  'MYSQL_PWD="$(cat /run/secrets/mysql_root_password)" mysql --user=root' \
  < conf/mysql/10-triplet.sql
docker compose run --rm --no-deps api /app/scribe-migrate
docker compose run --rm --no-deps triplet-migrate
```

Back up both databases before applying. Set the old origin explicitly and make
`NEW_PUBLIC_BASE_URL` match `PUBLIC_BASE_URL` in `.env`. The password comes from
its local secret file and is passed through the environment, never as a literal
in command arguments or shell history. Each dry-run uses the same transaction
and projection rebuild as apply, then rolls it back:

```bash
export OLD_PUBLIC_BASE_URL=https://OLD-CLOUD-ORIGIN
export NEW_PUBLIC_BASE_URL=https://scribe.lehigh.edu
export DATABASE_DSN="scribe:$(cat secrets/mysql_password)@tcp(mysql:3306)/scribe?parseTime=true"
docker compose run --rm --no-deps -e DATABASE_DSN api /app/scribe-rewrite-iiif-origin \
  --database scribe --from "$OLD_PUBLIC_BASE_URL" --to "$NEW_PUBLIC_BASE_URL"
# Review the reported table names and row keys before applying.
docker compose run --rm --no-deps -e DATABASE_DSN api /app/scribe-rewrite-iiif-origin \
  --database scribe --from "$OLD_PUBLIC_BASE_URL" --to "$NEW_PUBLIC_BASE_URL" --apply

export DATABASE_DSN="scribe:$(cat secrets/mysql_password)@tcp(mysql:3306)/triplet?parseTime=true"
docker compose run --rm --no-deps -e DATABASE_DSN api /app/scribe-rewrite-iiif-origin \
  --database triplet --from "$OLD_PUBLIC_BASE_URL" --to "$NEW_PUBLIC_BASE_URL"
# Review this database's dry-run too.
docker compose run --rm --no-deps -e DATABASE_DSN api /app/scribe-rewrite-iiif-origin \
  --database triplet --from "$OLD_PUBLIC_BASE_URL" --to "$NEW_PUBLIC_BASE_URL" --apply
unset DATABASE_DSN
```

Each database commits independently; keep all writers stopped until both
succeed. Failed updates roll back that database. After a connection failure,
dry-run again to check whether the commit completed, then retry. A second
successful run reports zero changes.

The migration changes exact-origin reference properties and persisted URL
columns, including canonical pages, public snapshots, pending mirrors, original
pages, ground truth, source manifests, Triplet resources, and CloudEvents in
`event_outbox`. Pending webhook deliveries retain their event IDs and read the
relocated event bodies. Literal OCR text, labels, metadata, selectors, and
unrelated hosts stay intact. Revisions remain unchanged during this offline
identity relocation; search rows are rebuilt from canonical pages in the same
Scribe transaction, preserving valid line reviews and recomputing quota
accounting. Exports and correction metrics are derived at read time. Clear
derived filesystem caches before `make up`; do not rewrite cached exports or
telemetry. Verify public pages, original image reads, publications, and pending
webhook delivery through the new origin before reopening admissions.

## Rotate the VM key

Rotation is a manual operator procedure; nothing rotates the key on a schedule.
Rotate after suspected exposure, when someone with state access leaves, and on
your own review cadence. Replacing the key deletes the old one in the same
apply, so the VM's API and worker lose Secret Manager and inference access
until the new key is installed. Do it in a maintenance window, in one sitting.

On a trusted operator checkout with access to production state:

```bash
GCLOUD_PROJECT=YOUR_PROJECT make tf-prod ACTION=apply \
  ARGS='-replace=google_service_account_key.onprem[0]'
umask 077
mkdir -p secrets
terraform -chdir=terraform output -raw onprem_credentials > secrets/GOOGLE_APPLICATION_CREDENTIALS.new
```

Review the plan before confirming: it must replace only
`google_service_account_key.onprem[0]`. Transfer the file securely into the VM's ignored `secrets/` directory,
then on the VM:

```bash
install -m 640 -g "$(stat -c %g secrets)" secrets/GOOGLE_APPLICATION_CREDENTIALS.new \
  secrets/GOOGLE_APPLICATION_CREDENTIALS
rm secrets/GOOGLE_APPLICATION_CREDENTIALS.new
docker compose up -d --force-recreate api worker
```

The key must be readable by the `secrets` directory group, which the API and
worker containers join. Compose does not recreate containers when only a secret
file changes, and a restart keeps the old file mount, so force-recreate API and
worker. Confirm by running a real transcription through the public origin, then
delete the operator copy of the key file.

## Existing cloud-only runtime

The following procedures describe the retained cloud-only deployment and the
cloud resources used during cutover.

The OCR wrappers use the repository's `terraform/modules/cloud-run-service`
module with Google providers v8. It vendors the MIT-licensed
`libops/terraform-cloudrun-v2` source at commit
`8718cd663a74fd33f45306321b4f2b11c83814d5` because the upstream provider
constraint excludes v8. Module and resource names retain their Terraform state
addresses. Review a workspace plan before applying the provider upgrade.

| Environment | Workspace | Public service | Images | Database |
| --- | --- | --- | --- | --- |
| Production | prod | scribe | main | Regional Cloud SQL MySQL 8.4 |
| Development | dev | scribe-dev | main or image_tag | Isolated zonal Cloud SQL |
| Preview | pr-N | scribe-pr-N | PR API/frontend; main Triplet/OCR | Isolated zonal Cloud SQL |

## Bootstrap secrets

While the existing dev/prod Vault service is still available, authenticate
with gcloud and keyless Application Default Credentials, then copy its four
application credential maps:

```bash
go run ./cmd/secret-manager-secrets -project your-project -workspace dev
go run ./cmd/secret-manager-secrets -project your-project -workspace prod
```

Set `VAULT_ADDR`, `VAULT_TOKEN`, and, for an authenticated cloud Vault,
`VAULT_ADMIN_TOKEN` using a separate operator identity. The command writes google_oauth, openai, gemini, and
database/app to deterministic deployment-scoped Secret Manager names. It verifies
every map after writing, preserves opaque values, and prints only the logical
secret names. An unchanged value does not create another version. Missing
optional provider credentials become empty maps; missing OAuth or database
credentials fail. VAULT_ADDR, VAULT_TOKEN, and VAULT_ADMIN_TOKEN may be supplied
explicitly for a locally accessible Vault.

The two Go operator commands are retained only for the bootstrap copy and
credential maintenance: there is no evidence here that every deployment has
completed the copy. Neither command participates in Compose startup. Retire
them after operators verify the copy in every retained cloud workspace.

Terraform adopts these exact bootstrap secrets with declarative imports. The
copied database password initializes the new Cloud SQL user. The schema jobs initialize fresh databases.
Preview credentials are independently generated by Terraform; previews cannot
read dev/prod credentials or create provider secrets.

## Apply

The foundation root owns enabled project APIs and the shared Artifact Registry.
Apply it before application workspaces. It contains no Cloud Compose module.
It enables the Recommender API (`recommender.googleapis.com`) for cost and
instance-sizing recommendations; reading recommendations also requires the
appropriate project or billing-account IAM permissions.
Foundation also grants `jjc223@lehigh.edu` Cloud SQL Viewer and Cloud SQL Client
on the project for instance inspection and Auth Proxy connectivity. These
additive IAM memberships are owned once by foundation, independently of runtime
workspaces. They do not grant instance administration, Secret Manager access,
or database login privileges. SQL connections still require database credentials
and network access to the private PSC endpoint; the instance has no public IP.

```bash
terraform -chdir=terraform/foundation init -backend-config=bucket=YOUR_STATE_BUCKET -backend-config=prefix=scribe-foundation
terraform -chdir=terraform/foundation apply -var=project_id=YOUR_PROJECT
GCLOUD_PROJECT=YOUR_PROJECT make tf-dev ACTION=apply
GCLOUD_PROJECT=YOUR_PROJECT make tf-prod ACTION=apply
GCLOUD_PROJECT=YOUR_PROJECT make tf-preview PR=23 ACTION=apply
```

The protected main workflow runs CI, builds API/frontend/Triplet images in GAR,
refreshes OCR images when needed, applies foundation, and invokes make tf-prod.
Pull requests run CI only; automatic preview deployments are disabled during
active development. Operators can still apply a preview workspace manually.
To remove an existing preview, dispatch Terraform Apply on main with action
`destroy-preview` and its PR number, or run `make tf-preview PR=N ACTION=destroy`.

Terraform creates two finite Cloud Run migration jobs. Each starts a keyless
Private Service Connect Cloud SQL proxy, applies its schema, and stops the proxy before exit.
A straight Terraform provisioner sequence executes both jobs with --wait before
creating API or worker revisions. A failed migration fails the apply.

The API service runs frontend, API, Triplet, PDF, and SQL-proxy containers.
The private worker service runs a request-driven worker, an API for source
reads, Triplet, and a SQL proxy. All Cloud Run services use a minimum of zero
instances, including the production application, worker, and OCR services.
Request-based billing allows idle workers to scale to zero. Authenticated
Pub/Sub pushes wake workers for transcription; Cloud Scheduler invokes bounded
maintenance every thirty minutes for outboxes, retention, and recovery of missed
publishes or expired leases. The invocation identity has no data access.
Committed application events also push maintenance wake-ups, so outbox delivery
does not normally wait for the schedule. The thirty-minute fallback leaves an
idle window for scale-down; a lost wake-up can delay recovery until that pass.
The Scheduler job runs in `us-east4`, a [supported Scheduler location](https://docs.cloud.google.com/scheduler/docs/locations), and invokes the
worker in its configured runtime region; it carries no application payload.
Transcription attempts cancel after nine minutes, before Pub/Sub's ten-minute
push deadline, and follow the existing fenced, bounded retry policy. Maintenance
requests finish within four minutes. No background work runs between requests.
Only the frontend and worker request ports
are ingress ports; all other listeners stay inside their instance.

When services or images change, Terraform executes backend_readiness_job and ocr_readiness_job. The
backend job checks the deployed API and worker image digests, canonical origin,
and database readiness over HTTPS. The OCR job sends a real image through the
registered private OCR endpoints. These jobs have no database, upload, or secret
access. A failed probe fails deployment.
The production workflow reports up to five recent OCR probe failure markers
after a plan or apply. Diagnostics contain only the failed stage, never tokens,
endpoint URLs, or inference responses.

## Operator SQL connection using IAM

Foundation grants `jjc223@lehigh.edu` `roles/cloudsql.viewer` for inspection
and `roles/cloudsql.client` for IAM-authorized Cloud SQL Auth Proxy connections.
Apply foundation before trying these commands. Use the pinned Cloud SQL Auth
Proxy version recorded in `terraform/managed_runtime.tf` and a MySQL client.

Run the proxy on an operator host with network access to the deployment's PSC
endpoint and resolution of its private Cloud DNS record. A normal laptop or
Cloud Shell session without that connectivity cannot reach this private-only
instance. IAM grants do not establish a network route; Scribe does not provision
an operator VPN or bastion.

Authenticate the CLI and the proxy's Application Default Credentials as the
same operator, then start the proxy bound to loopback:

```bash
gcloud auth login jjc223@lehigh.edu
gcloud auth application-default login
PROJECT=lehigh-lyrasis-catalyst
INSTANCE=scribe-mysql
CONNECTION_NAME=$(gcloud sql instances describe "$INSTANCE" \
  --project="$PROJECT" --format='value(connectionName)')
cloud-sql-proxy --psc --address=127.0.0.1 --port=13306 "$CONNECTION_NAME"
```

In another terminal, connect with an operator-provisioned MySQL account. The
password prompt keeps the password out of shell history and process arguments:

```bash
mysql --protocol=TCP --host=127.0.0.1 --port=13306 \
  --user=YOUR_DATABASE_USER --password scribe
```

Check the selected database with `SELECT DATABASE(), CURRENT_USER();` and stop
the proxy with Ctrl-C after use. Use a separately authorized account for the
`triplet` database. The foundation grant does not expose application passwords
or create a MySQL account.

This is [IAM-authorized proxy connectivity](https://docs.cloud.google.com/sql/docs/mysql/connect-auth-proxy).
Passwordless [IAM database login](https://docs.cloud.google.com/sql/docs/mysql/iam-logins)
additionally requires the `cloudsql_iam_authentication` flag, an instance IAM
database user, `roles/cloudsql.instanceUser`, and explicit SQL privileges.
Those are currently unconfigured: do not use `--auto-iam-authn` or an email
address as the MySQL username with the current deployment.

## Configuration and destruction

### Database sizing and commitment proposal

The default SQL tier is `db-custom-1-3840` (one dedicated vCPU, 3.75 GiB).
Production retains regional HA; dev and previews remain zonal. This replaces
the previous two-vCPU, 7.5-GiB default. The reported steady load of under
900 MiB and 10% CPU suggests this candidate has headroom, but verify peak
memory, CPU, connections, query latency, and processing concurrency against
live monitoring before applying. A tier change can interrupt MySQL for several
minutes. Verify backup/PITR health first, then check application readiness and
the same metrics after resizing. Restore `cloud_sql_tier=db-custom-2-7680`
through Terraform if the smaller instance cannot sustain the workload.

Commitment purchases must be restricted to the `prod` workspace. Dev and preview
plans must create no commitments, even when given production purchase inputs.
Do not put purchase resources in foundation or shared service modules. Any
future Terraform purchase implementation must gate resource creation directly
on `terraform.workspace == "prod"` and verify prod, dev, and preview plans.
No commitment purchase automation is currently configured.

Propose a one-year Cloud SQL commitment for the resized production instance's
continuous CPU and memory spend only, after confirming its live tier and
region, existing commitments, billing currency, and account-specific rates.
Do not include dev, previews, storage, backups, or networking. SQL CUDs give
a [25% one-year discount](https://docs.cloud.google.com/sql/docs/mysql/cud)
on eligible usage. At identical regional unit rates, halving both CPU and
memory halves compute cost; adding the CUD reduces that component to 37.5%
of the previous on-demand compute cost. Total invoice savings will be smaller
because storage and other charges remain.

For illustration only, using the pricing page's default Iowa HA rates of
$0.0826/vCPU-hour and $0.014/GiB-hour, with 730 hours/month:

| Production SQL compute | Hourly USD | Monthly USD | Annual USD |
| --- | ---: | ---: | ---: |
| Previous default, on demand | 0.270200 | 197.25 | 2,366.95 |
| Proposed default, on demand | 0.135100 | 98.62 | 1,183.48 |
| Proposed default, one-year CUD | 0.101325 | 73.97 | 887.61 |

The October 28, 2026 billing report confirms these unit rates in `us-east5`:
42 regional vCPU-hours cost $3.4692 and 150 regional GiB-hours cost $2.10.
The smaller HA instance therefore has a proposed new-model one-year commitment
of **$0.101325/hour**, or approximately **$887.61 over 8,760 hours**. This is
compute only; storage, backups, and networking remain additional. Confirm
existing commitments and the account's purchase model before ordering.
The new spend-based model uses discounted hourly spend as the purchase amount;
the legacy model uses on-demand equivalent spend. Confirm the account's model
before entering an amount. Commitments are billed monthly and cannot be
cancelled; they are not a prepaid credit balance.

Cloud Run's configured minimum instance counts are zero. The operator-approved
purchase sizing basis is the most recent ten complete calendar days in the
supplied report, October 18-27, 2026, rather than an hourly minimum. Exclude
GPU and network charges. The current
[Compute flexible CUD](https://docs.cloud.google.com/run/cud) offers 17% for
one-year request-based usage and 28% for instance-based usage and jobs. Size
the purchase using the observed billing-mode mix:

| Ten-day eligible usage | Net on-demand USD | One-year multiplier | Discounted USD |
| --- | ---: | ---: | ---: |
| Instance-based services and jobs | 14.069879 | 0.72 | 10.130313 |
| Request-based services | 5.095897 | 0.83 | 4.229594 |
| Total | 19.165776 | | 14.359907 |

Divide by 240 hours: the eligible on-demand average is $0.0798574/hour and
the new-model discounted commitment is $0.059832947/hour. Propose a one-year
Compute flexible commitment rounded down to **$0.0598/hour**, approximately
**$43.65/month or $523.85 over 8,760 hours**. The report also contains
$0.926129 of GPU charges in this window, which remain on demand.
Daily totals cannot prove continuous hourly utilization or distinguish runtime
workspaces; this sizing assumes the report was filtered to the intended project
and represents expected production use. Unused hourly commitment is still
charged, and bursts above coverage remain on demand. The commitment fee is not
a ceiling on total Cloud Run spend.

The supplied daily billing report covers September 29 through October 28,
2026, including a partial current day. Excluding October 28 leaves 29 calendar
days and $341.17 of net project charges, with recent usage potentially still
arriving. Cloud SQL accounts for $137.31, Cloud Run $131.24, Compute Engine
$38.19, Gemini API $21.64, Artifact Registry $8.26, and other services $4.53.
The empty CUD recommendations response is not an inventory of active orders.

Cloud Run daily charges fell from roughly $24/day on October 9-11 to roughly
$0.45/day on October 15-25, with later bursts. Historical instance-based spend
must not determine a new commitment after migration to request-based billing.
The operator selected the last ten days as the commitment sizing basis above.
GPU charges ($2.52 across the full report) are excluded from that commitment.

N4 VM CPU and memory account for $20.32 but have no reported charges after
October 8; do not buy a VM commitment for this historical footprint. Remaining
Compute Engine charges are principally disk and static IP charges. The report
does not establish another ongoing eligible service requiring a commitment.
Gemini API spend does not by itself prove eligibility for a Vertex AI/Gemini
Enterprise savings plan; verify exact eligible SKUs before proposing one.

CUD benefits apply automatically at the billing-account level; SQL is regional
and Compute flexible commitments can span projects and regions. A production
Terraform gate restricts purchase execution, not benefit allocation. If dev and
production share a billing account, production-only benefit attribution needs
separate billing-scope verification before purchase. The pinned Google provider
does not currently expose a spend-based procurement order resource; do not
substitute a Compute Engine regional resource commitment or an apply-time
purchase script.

### Purchase the production commitments manually

The pinned Google and Google Beta providers have no native resource for either
Cloud SQL spend-based CUDs or the Compute flexible CUD used by Cloud Run.
Purchase both once through Cloud Billing. Terraform applies in prod, dev, and
preview perform no commitment purchases and cannot duplicate or renew them.

Use a Billing Account Administrator identity. Find the billing account linked
to the production project:

```bash
gcloud billing projects describe lehigh-lyrasis-catalyst \
  --format='value(billingAccountName)'
```

1. Open **Billing** in Google Cloud console and select that linked account.
2. Open **Committed use discounts (CUDs)**. Inspect existing active and pending
   commitments first; purchase only coverage not already committed.
3. Confirm production SQL is running `db-custom-1-3840` with regional HA in
   `us-east5` before buying the smaller SQL commitment.
4. Select **Purchase CUD** and enter the SQL purchase below. Verify that the
   amount field uses the new model's **discounted hourly spend**, in USD.
5. Review the preview summary, region, one-year term, recurring commitment fee,
   and service-specific terms, then finalize the purchase.
6. Repeat for **Compute flexible** to cover Cloud Run. A new Cloud Run-specific
   regional commitment is not the product to select; Compute flexible covers
   eligible Cloud Run usage across regions.

| Purchase field | Cloud SQL | Cloud Run through Compute flexible |
| --- | --- | --- |
| Suggested name | `scribe-prod-sql-1yr` | `scribe-prod-run-1yr` |
| Product | Cloud SQL | Compute flexible |
| Term | 1 year | 1 year |
| Region | `us-east5` | Global / all regions |
| Discounted hourly commitment, USD | `0.101325` | `0.0598` |
| Approximate monthly commitment, 730 hours | $73.97 | $43.65 |
| Approximate annual obligation, 8,760 hours | $887.61 | $523.85 |

If the console identifies the account as using legacy on-demand-equivalent
amounts, do not paste discounted amounts into that field. SQL's corresponding
on-demand coverage is $0.1351/hour. Recalculate the Compute flexible purchase
using the account's offer and displayed pricing model before proceeding.
If the console rounds an amount, use its final displayed fee when recording
the purchase. These fees exclude storage, backups, GPUs, network charges, and
usage beyond hourly coverage. Unused hourly coverage does not carry forward.

After each purchase, verify the order is listed as pending or active, and
record its order ID, billing account, amount, currency, scope, start/end dates,
and renewal setting in the operator's billing record. The proposals above are
not evidence of a completed purchase. Recheck the CUD analysis report after
billing data arrives to confirm coverage and utilization. CUDs apply
automatically; no Cloud Run revision or SQL deployment setting attaches them.
Keep renewal manual so a later year is reviewed against current production
usage. An accidental purchase cannot be undone with Terraform; contact Cloud
Billing Support.

These are production-budget purchases. Billing-account-wide benefits may also
cover eligible dev or other-project usage sharing the account; the manual
purchase process does not enforce production-only benefit attribution.

See Google's [purchase instructions](https://docs.cloud.google.com/docs/cuds-spend-based)
and [Cloud Run Compute flexible CUD guide](https://docs.cloud.google.com/run/cud).

Allowed ingress CIDRs are enforced by the Cloud Run frontend. It accepts only
the reviewed direct run.app forwarding topology, establishes external HTTPS,
and forwards one validated client address to the loopback API. Custom load
balancers require a separate reviewed topology. Production requires nonempty allowed_ips before apply. Runtime quotas are decoded from config.yaml and may
be overridden with the bounded Terraform variables.

Production Cloud SQL and serving services have deletion protection. Preview
resources have independent names, buckets, queues, credentials, and database
instances, and can be removed with make tf-preview PR=N ACTION=destroy.
No preview teardown requires a shared Vault namespace.

See [configuration](configuration.md), [troubleshooting](troubleshooting.md),
and [backup and restore](backup-restore.md).

SQL connectivity uses a deployment-owned Private Service Connect endpoint and
private Cloud DNS record. It creates no producer VPC peering to retain after a
preview is deleted. Terraform removes the endpoint and DNS records before
removing its SQL instance and application network.

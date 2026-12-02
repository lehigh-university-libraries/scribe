# Architecture decisions

This page summarizes the decisions most often needed while navigating the
code. The complete authoritative set, including persistence, editor, security,
operations, and developer-experience invariants, is the
[engineering contract](../reference/engineering-contract.md).

## Canonical correction state

IIIF Presentation 3 AnnotationPage JSON is canonical. hOCR and other exports are
derived representations.

## Page identity and tenancy

The primary identity is workspace plus item image. Imported Canvas IDs remain
targets/provenance and can repeat across workspaces.

## Concurrency

Clients save complete pages with an expected revision. Conflicts are explicit
and require rebase or user resolution; last-write-wins is not accepted.

## Extensibility

Providers and segmentors implement registered interfaces and publish capability
descriptors. UI choices and defaults come from the registry rather than copied
switch statements.

## Deployment trust

Pull-request validation receives no cloud credentials. Automatic previews and
their merge requirement are disabled during active development. Production
deployment and manual preview cleanup execute trusted main code using the
protected `production` environment.

## Production topology and availability

The target topology places the frontend, API, database-polling workers,
MySQL 8.4, uploads, SQL-backed Triplet, and PDF converter on an on-prem VM using
Docker Compose. OCR/GPU inference stays on authenticated Cloud Run services.
Secret Manager continues to own deployment credentials. A dedicated VM service
account receives an explicitly provisioned ADC key and only inference invocation
and deployment-secret permissions. The host TLS proxy is the sole public edge;
the frontend listener joins a private edge network and validates normalized forwarding
headers. This consolidates application operations on the existing VM while
keeping accelerated inference independently managed.

The base `docker-compose.yaml` fully expresses production, and development adds
only an ignored `docker-compose.override.yaml`, so `make up` is one command in
every environment and environments differ only by `.env` values. Runtime
scripts and Make targets carry no cloud tooling; Terraform targets remain for
the Cloud Run inference services. Vault is removed: Secret Manager supplies
OAuth and provider credentials in dev and prod, and the local database password
is a generated Compose secret rather than a GCP value.

Cutover is staged: prepare the VM identity and restore, verify application
behavior, then disable cloud application compute/delivery through Terraform.
Cloud SQL, uploads, backups, and secrets remain available during the recovery
window. New VM data requires independent backups; the VM is a single failure
domain and does not inherit Cloud SQL regional HA. See
[deployment](../operations/deployment.md) for the executable procedure.

The VM keeps MySQL 8.4 because MariaDB has no supported migration path from
MySQL 8.x and the acceptance suite already covers MySQL 8.4. Restored IIIF IDs
are rewritten to the VM's public origin by a reviewed, idempotent Go migration.
Operators rotate the VM key manually; scheduled rotation is deferred. Moving an inference model between Cloud Run and on-prem
changes only its URL and optional audience; an empty audience means no
authentication. The [cutover decisions](../operations/deployment.md#cutover-decisions)
record status and constraints.

The retained cloud-only topology uses Cloud Run for the frontend, API,
worker, Triplet, PDF converter, and private OCR helpers. Cloud SQL for MySQL 8.4
stores Scribe and Triplet in separate databases on one instance. GCS stores
source uploads. Secret Manager stores OAuth, provider, database, and application
token credentials. It has no cloud VM, Cloud Compose, Traefik, or cloud Vault
server.

In that cloud-only topology, the frontend and API share a Cloud Run instance with the Triplet image helper,
PDF converter, and Private Service Connect Cloud SQL Auth Proxy. The worker is a separate
private Cloud Run service with request-based billing, a zero instance floor,
and authenticated Pub/Sub push delivery. Cloud Scheduler wakes it every thirty
minutes for bounded recovery, outbox delivery, and retention passes; committed
application events push immediate maintenance wake-ups. Its
source-serving API and Triplet sidecars use
the same SQL and GCS state, so every replica can resolve the exact localhost
source identifiers without exposing private uploads through another public
endpoint. Cloud workers process work inside requests; local workers retain
their polling loops. No cloud work depends on CPU between requests.

Triplet's pinned SQL store provides byte-preserving Presentation resources and
transactional ETag preconditions across replicas. Container filesystems contain
only disposable derivative caches. The migration jobs apply Scribe's versioned
schema and Triplet's schema before services start; neither runtime replays DDL.

Production Cloud SQL uses regional HA, daily backups retained for fourteen days,
and seven days of transaction logs for point-in-time recovery. Production keeps
a separate daily uploads copy, versioning, and soft deletion. These settings do
not establish a coordinated application RPO or serving-application RTO; an
isolated restoration must verify database state and compatible blob versions.

Vault and its Make targets are removed; bootstrap credentials live in Secret
Manager. Database-engine acceptance runs against pinned MySQL 8.4, the engine
used in every environment; publication tests exercise two Triplet replicas sharing MySQL.

See [deployment](../operations/deployment.md),
[backup and restore](../operations/backup-restore.md), and the provider contracts:
[Cloud SQL versions](https://docs.cloud.google.com/sql/docs/mysql/db-versions),
[Cloud Run billing](https://docs.cloud.google.com/run/docs/configuring/billing-settings),
and [Private Service Connect](https://docs.cloud.google.com/sql/docs/mysql/configure-private-service-connect).

## Editor durability and review provenance

Automatic saves use the one canonical full-page CAS path. Browser recovery is
an expiring, bounded draft journal and never another server persistence path.
The authenticated server supplies the browser draft namespace so externally
issued review sessions cannot recover their issuer's personal drafts.

Provider confidence belongs on OCR TextualBodies as an absolute extension IRI;
human reviewed state belongs in a separate, tenant-scoped fingerprint table.
Review writes fence against the canonical revision and account for workspace
storage quota. See [canonical IIIF](../concepts/canonical-iiif.md) and the
[approved editor proposal](../development/editor-autosave-review-proposal.md).

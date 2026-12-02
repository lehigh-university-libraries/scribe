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

The VM is a single failure domain. Back up both databases, source uploads,
`.env`, and secrets together to off-VM storage and prove an isolated restore.
The cloud inference deployment does not protect local application data.

MySQL 8.4 is the engine used in development, production, and acceptance tests.
Triplet stores published Presentation resources with transactional ETag
preconditions in its own database; derivative caches are disposable. API
migrations and the finite Triplet migration run before dependent services start.

Operators rotate the VM key manually. Moving an inference model between Cloud
Run and on-prem changes its registered URL and optional audience; an empty
audience means no authentication. See [deployment](../operations/deployment.md)
and [backup and restore](../operations/backup-restore.md).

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

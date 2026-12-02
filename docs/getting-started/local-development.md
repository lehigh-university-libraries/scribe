# Local development

The pinned host toolchain is recorded in `.go-version`, `.nvmrc`, and
`.tool-versions`. Backend containers and CI use the patched Go release from
`.go-version`; frontend builds use the Node release from `.nvmrc`.

The minimal local prerequisites are Git, jq, and Docker with the Compose v2
plugin. `make doctor` reports any missing requirement before startup.

Install repository-local generators and scanners:

```bash
make install-tools
make install-doc-tools
```

`make install-tools` verifies and installs checksum-pinned ripgrep and yq, then
uses the pinned host Go toolchain for the remaining binaries. Everything is
written under ignored `.tools/`. `make install-doc-tools` needs only Docker and
builds the pinned Zensical image; it does not modify the host Python
environment.

For a narrower install, use `make install-shell-tools` (ripgrep and yq),
`make install-codegen-tools` (Buf/sqlc), or `make install-security-tools`
(gosec/govulncheck).

Common loops:

```bash
# Fast pre-push loop: lint, generated drift, cached Go unit tests
make check

# Complete component checks
make generate
make lint
make test-backend

# Frontend and Mirador plugin
make test-frontend
make test-browser

# Persistence recovery and dependency safety
make backup-restore-smoke
make security
make dependency-scan

# Documentation
make docs-build
make docs-serve
```

`make check` is an iteration aid, not the release contract. Its backend step
uses the exact host Go version and race detector when they are available, runs
packages in parallel, and lets Go's build/test cache rerun affected packages.
It deliberately does not attach to MySQL. Use `make test-backend` for the
uncached full backend gate; when Compose MySQL is active, that target includes
the DB-backed tests. Both targets fall back to the prepared, pinned test-runner
image when the host toolchain is unavailable.

`make up` reuses existing service images and builds only missing ones. Set
`REBUILD=true` after changing an image input:

```bash
make up REBUILD=true
```

Copy `sample.env` and the example override explicitly before the first start,
and install the dev workspace VM key as described in the
[quick start](index.md). `make up` never creates an override or calls cloud tools.

The application runtime reads the `config.yaml` baked into its backend image;
Compose does not replace that file with a host bind mount. A `config.yaml`
change therefore requires the explicit rebuild above.

For Vite hot reload, start the Compose stack and run `npm --prefix web run dev`.
The dev proxy uses the Compose edge at `http://localhost`; set
`SCRIBE_DEV_BACKEND_ORIGIN` or `SCRIBE_DEV_PRESENTATION_ORIGIN` only when
running those services elsewhere. Image API requests go through the Compose
edge to Triplet; Triplet dereferences immutable originals through Scribe's
constrained source route, matching production.

## Cloud OCR from local development

Keep `docker-compose.override.yaml` for development: it supplies local image
builds and the frontend's plain-HTTP, port-80 `direct` edge. Removing it selects
the production runtime with a private Docker edge network and release images.

The example override also starts a local segmentor and overrides three
segmentation settings. To use Cloud Run models for all inference, edit your
ignored override once:

1. Remove the `segmentor` service.
2. Remove `depends_on.segmentor` from both `api` and `worker`.
3. Remove `SEGMENTATION_SERVICE_URL`, `SEGMENTATION_SERVICE_AUDIENCE`, and
   `SEGMENTATION_MODEL_ENDPOINTS_JSON` from `x-scribe-local-app-env`. Keep its
   IIIF settings, every build section, and the frontend `direct` edge.
4. Set the cloud segmentation URL, audience, and per-model endpoint maps in
   `.env`, together with your Ollama and Kraken model endpoint maps. Then run
   `make up REBUILD=true`.

With those local overrides removed, API and worker inherit the registered
inference endpoints from `.env`. Restore the example override to return to
local segmentation. A per-model URL and empty
audience selects an unauthenticated on-prem endpoint; an authenticated audience
must equal the endpoint's HTTPS origin. Both environments read OAuth and provider
credentials from Secret Manager using their own VM key and workspace.
See [deployment](../operations/deployment.md) for key provisioning and rotation.

`make docs-build` builds the Zensical site strictly into ignored `site/`;
`make docs` is an alias. `make docs-serve` starts the live-reload server at
<http://localhost:8000/>. Both targets build and use the pinned local Zensical
image without modifying the host Python environment.

Run the full release contract with `make ci`. The same component scripts are
used in GitHub Actions.

If only a database is needed, use `make up-db`. Database-backed Go tests detect
the Compose MySQL service and receive `TEST_DSN` automatically.

## Reset an obsolete local database

An existing local database correctly refuses startup when its checksummed
migration history does not match the permanently frozen migration files. This
can happen when an unreleased checkout created the volume before `0001` was
frozen. Reset only the local MySQL data with:

```bash
SCRIBE_CONFIRM_RESET_DEV_DB=delete-local-mysql-data make reset-dev-db
make up-db
```

The reset resolves the repository's exact Compose project, verifies the
generated MySQL data volume and container labels and mount, then stops only
services that transitively depend on MySQL. It does not delete uploads,
caches, or Triplet data. The target is intentionally unavailable in CI and is
not a shared-environment or production recovery command.

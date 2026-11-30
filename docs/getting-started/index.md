# Quick start

## Prerequisites

- Git
- jq
- Docker Engine with Docker Compose v2
- Enough disk space to build the frontend and OCR images

Check the workstation:

```bash
make doctor
```

Start the local stack:

```bash
cp sample.env .env
cp docker-compose.override-example.yaml docker-compose.override.yaml
# Configure Secret Manager and install the dev VM key first (see below).
make up
docker compose ps
```

Set `SECRET_MANAGER_PROJECT_ID`, the dev `SECRET_MANAGER_PREFIX`, and
`SCRIBE_DEPLOYMENT_WORKSPACE=dev` in `.env`. Obtain the `vm-scribe-dev` key
from an operator using the [deployment procedure](../operations/deployment.md),
and install it as `secrets/GOOGLE_APPLICATION_CREDENTIALS` (mode 0640, group
of the secrets directory). OAuth and provider credentials remain in Secret
Manager.

The first run creates missing local secrets. Locally owned secrets are random; only a missing Google credential
mount starts as an empty `{}` placeholder and cannot authenticate until the
operator installs the dev key. Compose builds any
missing API, worker, frontend, and local OCR images, so the first start can take
several minutes. Later starts reuse those images. After changing backend,
frontend, OCR, or `config.yaml` image inputs, rebuild explicitly:

```bash
make up REBUILD=true
```

Open <http://localhost/> after the services report healthy.

Stop the stack without deleting persistent volumes:

```bash
make down
```

## Reset an obsolete local database

Scribe maintains an ordered, checksummed migration ledger. The first production
ledger has been deployed, so `0001_initial.sql` is permanently immutable and
every schema change requires a new versioned file. If an older, unreleased
checkout left a local MySQL volume with a different `0001` checksum, reset
only that local database and start it clean:

```bash
SCRIBE_CONFIRM_RESET_DEV_DB=delete-local-mysql-data make reset-dev-db
make up
```

The target validates the exact project-owned MySQL container and volume,
stops services that transitively depend on MySQL, and removes only that
container and volume. Uploads, cache, and Triplet data remain intact. The
confirmation value is deliberately verbose because the database deletion is
permanent. The helper refuses to run in CI and must never be used against a
shared or production deployment.

New local stacks copy `sample.env` and default to the current `canonical-v2`
persistence namespace. Startup does not overwrite an existing `.env`; a
developer who intentionally cuts an older local stack over must stop it and
change `SCRIBE_DATA_GENERATION` to `canonical-v2` explicitly. The new namespace
starts empty. Its existing `canonical-v1` volumes are retained for explicit
recovery; changing the namespace does not migrate or delete them.

Provider credentials are not committed to the repository. See
[configuration](../operations/configuration.md) before testing hosted
transcription providers.

Continue with [local development](local-development.md) for the daily command
loops, learn when to [choose a processing context](using-contexts.md), then make
a tested [first change](first-change.md).

# Backup and restore

Back up the local MySQL 8.4 `scribe` and `triplet` databases, the uploads
volume, `.env`, and protected secret files together to storage outside the VM.
Caches are disposable. Stop writers for a coordinated snapshot, record the
image digests and canonical public origin, and test a restore into isolated
volumes before accepting the backup. Never use `docker compose down --volumes`
against production. See [deployment](deployment.md) for the running topology.

The VM is a single failure domain. Cloud inference and retained cloud storage
do not back up current VM writes. Secret Manager credentials and Terraform
state also need appropriate access control and recovery arrangements.

## Nightly database copies

`make pull up` starts the digest-pinned Buildkit `scribe-backup` and
`triplet-backup` containers alongside MySQL. Each runs at **02:00 UTC** every
night, using the existing application's database password as a file secret.
Neither receives cloud credentials or publishes ports. The MariaDB dump client
uses the same private Docker-network, unencrypted database transport as Scribe;
its client configuration is not suitable for a remote database endpoint.

Dumps appear under `/opt/scribe/backups/scribe/` and
`/opt/scribe/backups/triplet/`, with mode 600. Each keeps seven daily UTC dates
in `daily/YYYY-MM-DD.sql.gz`, plus the last successful dump from each of the
previous twelve completed months and the current month's latest in
`monthly/YYYY-MM.sql.gz`. Monthly copies share storage using hard links.
Partial failures preserve the last successful copy and report failure to logs.
These directories are excluded from Git and application Docker build contexts.

There is no startup dump. Run **`make backup`** after deployment to take and
verify the first copies, then inspect both containers' logs and confirm both
daily files advance after the next scheduled run. Health checks verify the cron
process; they do not prove that the most recent dump succeeded. Alert through
the host's monitoring if either latest successful dump is older than 26 hours.
Inspect capacity and restrict access to the backup directories.

These are independent transactional database snapshots, not a coordinated
snapshot across both databases and uploads. Avoid DDL while dumping. Arrange
encrypted off-VM copies of these files **and** uploads, `.env`, and secrets;
nightly local SQL files alone do not protect against VM loss. A coordinated
recovery point still requires stopping writers and capturing matching state.

For restore, use a compatible MariaDB client (the pinned backup image includes
one) to read its dump's sandbox directive. Decompress each SQL file into the
matching isolated database with credentials authorized to restore it. Never
test by dropping or importing over the live databases. The executable
`ci/nightly-backup_test.sh` verifies both database dumps and restores against
isolated pinned MySQL 8.4, including file-secret access and the scheduled jobs.

## Restore procedure

Restore into an isolated VM with its own Compose volumes and no public
admissions. Keep API, worker, frontend, and Triplet stopped while restoring
both databases and the source upload files. Preserve the migration ledgers,
immutable upload basenames, and upload ownership (UID 10001). Restore the
matching database passwords, application tokens, and `.env` volume generation.

Run the current schema migrations, verify canonical and published references
and upload hashes, and confirm expired job/outbox leases recover. Test a real
upload, correction/save/reload, transcription, publication, and export before
accepting the restore. Restore both databases: restoring only `scribe` can
leave Triplet publications stale. Use the same canonical origin for a recovery
of the existing deployment.

Record backup timestamps, integrity results, elapsed recovery time, and
remaining errors. Neither a bounded coordinated application RPO nor a
serving-application RTO is claimed until a timed isolated restore demonstrates
it. Container health alone is not restore evidence.

## Local acceptance

```bash
make test-mysql
make backup-restore-smoke
```

The full database suite proves migrations, tenancy, canonical revisions,
concurrent job claims, lease/revision fencing, outboxes, and cleanup against
pinned MySQL 8.4. The restore smoke uses independent source/restore databases,
a logical dump containing the migration ledger, and an independent blob archive.
It verifies canonical and published pages, derived indexes, blob hashes, and
expired-job recovery. Temporary resources are removed on every exit.

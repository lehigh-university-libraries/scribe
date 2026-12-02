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

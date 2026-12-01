# Operations

The on-prem Compose deployment hosts the frontend, API, database, workers,
uploads, Triplet, and PDF conversion on the VM. GCP retains OCR/GPU inference
and Secret Manager. The Cloud SQL application runtime and Terraform-managed alert policies are
retired; Terraform retains inference and VM identity resources. Availability settings alone do not establish a
coordinated recovery objective; isolated restore evidence remains required.

Before deployment:

```bash
make ci
```

Every push to `main` requests a production apply. The repository workflow binds
the credentialed job to the `production` GitHub environment; an operator must
configure that environment with required reviewers before release so the job
waits for approval.
Use manual dispatch with `mode=plan` for a non-mutating plan.
Pull requests run CI without automatic preview deployments or cloud credentials.
Preview deployment is not a merge requirement during active development.

Start with [configuration](configuration.md) and [deployment](deployment.md).
Use the bounded [production troubleshooting](troubleshooting.md) runbook for
Cloud Run, Cloud SQL, credential, and readiness failures. Then ensure the
[backup](backup-restore.md) and [job recovery](job-recovery.md) procedures have
been exercised. Use [observability](observability.md) for health, logs, metrics,
audit metadata, queue state, and alert response.

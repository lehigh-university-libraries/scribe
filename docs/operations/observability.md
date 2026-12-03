# Observability

For on-prem Compose, check `docker compose ps`, container readiness and restart
counts, worker queue age, database backups, and VM disk capacity. Use
`docker compose logs --tail 100 api worker` for application diagnostics.
The VM identity intentionally has no Cloud Monitoring/Trace writer grants;
Google telemetry is disabled by default. Cloud Run inference logs and its deep
readiness probe remain in GCP. Cloud application/queue alerts are removed when
`cloud_application_enabled=false`; they do not monitor the local database queue.

Structured logs use stable fields including operation, request or session ID,
workspace, provider, model, job ID, attempt, status, and latency. Never log
prompts, transcription previews, API keys, OAuth tokens, identity-token URLs,
cookies, or raw provider response bodies by default.

Exhausted IIIF upstream fetches log `IIIF upstream fetch failed` with `source`
set to `manifest` or `hocr`. HTTP failures include `status`; transport failures
include a fixed `reason` such as `dns`, `tls_certificate`, `timeout`, or
`transport`. These diagnostics omit URLs, response bodies, and exception text.

Each process uses a random telemetry instance ID so Cloud Run replicas cannot
write competing points to the same metric series. Export failures include the
categorical gRPC status code without recording provider error messages.

The API and worker install bounded OpenTelemetry SDK pipelines. Managed GCP
deployments push metrics directly to Cloud Monitoring and sampled spans to
Cloud Trace with Application Default Credentials; there is no public
`/metrics` endpoint or operator-configurable telemetry URL. Terraform enables
the fixed Google exporter, Cloud Trace API, and only
`roles/monitoring.metricWriter` plus `roles/cloudtrace.agent` on the application
identity. Local telemetry is disabled unless an operator explicitly selects
the Google exporter and provides ADC. PR previews neither enable Google export
nor receive those project-wide writer roles, so reviewed-but-unmerged code
cannot create production-project telemetry.

The application OpenTelemetry pipeline emits these Cloud Monitoring workload
metrics:

- `workload.googleapis.com/scribe.connect.server.requests`, a request counter;
- `workload.googleapis.com/scribe.connect.server.duration`, a seconds
  histogram;
- `workload.googleapis.com/scribe.transcription.queue.depth`, the number of
  jobs claimable now;
- `workload.googleapis.com/scribe.transcription.queue.oldest_age`, the age in
  seconds of the oldest claimable job;
- `workload.googleapis.com/scribe.transcription.queue.expired_leases`, the
  number of running jobs whose worker lease has expired; and
- `workload.googleapis.com/scribe.telemetry.queue.collection_errors`, a
  counter for failed queue sampling queries.

Connect request series use only compiled service, method, and bounded Connect
status-code labels. Unknown procedure paths collapse to `unknown`; workspace,
job, user, provider payload, and error strings are never metric labels or span
attributes. Server spans begin a new trace at the public Connect boundary and
record only the compiled RPC identity plus categorical outcome. The ratio
sampler keeps five percent by default; because the server generates the root
trace ID, public clients cannot choose an ID or `traceparent` flag that forces
export. It never records an exception event because those events can copy an
error string into the trace.

Only the worker samples the SQL queue, immediately on startup and every 30
seconds by default. The snapshot follows the worker claim predicate: due
pending jobs plus expired running leases. Healthy leased jobs and delayed
retries do not inflate actionable depth. The database clock supplies age, and
the deployment-wide gauges have no tenant labels. Every worker replica samples
the same values under its own `service.instance.id`; dashboards must reduce
queue gauges with `MAX`, never `SUM`. Additional replicas also add one bounded
`COUNT`/`MIN` query per poll interval, so elect a singleton collector before
that load becomes material. Every resource has a bounded
`deployment.environment.name` (`dev` or `prod`) label. Each query and export
has a fixed timeout. Initialization, export, sampling, and flush failures produce
only categorical, redacted diagnostics and never change `/livez` or `/readyz`.

The application metrics above support these dashboards and alerts directly:

- API request rate, latency, and Connect error code;
- readiness failures and container restarts;
- queue depth, oldest age, expired leases, and queue-collection failures.

Use the platform sources named below for container health, Pub/Sub delivery,
Cloud SQL, and backup signals. Provider audits and the diagnostic Connect APIs
are bounded per-item investigation data, not time-series metrics. Scribe does
not currently emit dedicated provider latency, save-conflict, publication-lag,
quota-rejection, or rate-limit-rejection metric series; do not create empty
dashboards that imply those signals exist.

Terraform does not manage alert policies or notification channels. The former
Pub/Sub, frontend, and readiness policies have been retired; applying Terraform
will not recreate them. Monitor the VM and inference services through the
operator dashboard and readiness execution results.

Every apply runs the backend and OCR readiness jobs and fails if either does;
see [production troubleshooting](troubleshooting.md) to
read their logs or rerun one. OCR readiness covers image normalization, the
default Scribe segmentation, Kraken transcription, and the production default
Ollama request. Segmentation and transcription each use a 240-second request
budget so a scale-to-zero CPU inference service can load its model and complete
useful work; handler and write deadlines keep bounded margins below the
300-second Cloud Run service request timeout. The frontend proxy caps upstream
inactivity at 270 seconds while charging backend wake time and upstream work to
one 285-second request budget below the platform cutoff. Startup rejects custom
values unless the upstream cap is below the frontend budget and the frontend
budget remains below the 300-second platform boundary.

A failed apply or readiness job fails the workflow; nothing is rolled back
automatically. Fix forward, or revert the commit on `main`.

Correlate one user operation through API, outbox, worker attempt, and provider
call using identifiers rather than captured content.

Use the generated Connect APIs for diagnostic data:
`ContextService.GetContextMetrics` reports context-quality metrics and
`ItemService.ListItemProviderCallAudits` reports per-item provider calls.
Provider audits contain bounded metadata and categorical errors, never prompts
or provider request bodies. Opt-in failed-response capture is described below.
Neither capability has a parallel REST route. Remote layout detection emits `operation=segment_image` with the
registered segmentation selection, duration, and (on failure) only a redacted
provider category and HTTP status. It never records the endpoint, image path,
response body, or detected document text.

## Advanced provider failure diagnostics

Set `audit.provider_failure_diagnostics: true` in `config.yaml` and its embedded
copy, rebuild the backend image, and recreate API and worker containers to enable
failed-response capture. It is off by default. Fixed failure descriptions such
as invalid response, no transcription, and output limit remain visible in normal
logs; `diagnostic_response_captured=true` identifies a captured failure.

In this mode, transcription adapters retain the first 4 KiB of each failed
HTTP response, including HTTP 200 responses rejected by the adapter or yielding
no usable transcription. Successful responses are discarded. The database
`provider_call_audits.diagnostic_response` column contains a JSON envelope with
`response` and `truncated`; malformed remote JSON is preserved as a string.
Request bodies, URLs, and headers are never captured. Known configured API keys
and outgoing authentication tokens are redacted. Responses can still contain
sensitive document text: this column is restricted to operators with database
access and is omitted from logs and the item audit API.

Inspect a specific workspace and image with a read-only SQL client:

```sql
SELECT id, created_at, provider, model, error_message, http_status,
       diagnostic_response
FROM provider_call_audits
WHERE workspace_id = 2 AND item_image_id = 34
  AND diagnostic_response IS NOT NULL
ORDER BY id DESC
LIMIT 20;
```

Capture shares audit storage quota accounting, item/workspace deletion, and
`audit.provider_call_retention` (default 30 days). Disable capture and recreate
the containers after investigation; existing captures expire through retention.
Audit writes use a separate five-second budget so job cancellation does not
immediately discard failure evidence. No response can be recovered for calls
made before capture was enabled, or for failures before an HTTP body is read.

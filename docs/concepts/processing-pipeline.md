# Processing pipeline

In the on-prem deployment, ingest and job coordination run in the VM's API
and database-polling worker containers. Inference requests go to the registered
on-prem Ollama server or authenticated Cloud Run OCR/GPU services. Local SQL, uploads, and
Triplet remain the durable application state; changing deployment topology
does not change revision fences, leases, or provider endpoint ownership. See
[deployment](../operations/deployment.md) for the Compose and IAM setup.

The web uploader accepts PDFs alongside images. It uses PDF.js in the browser
to render one page at a time as a JPEG at up to 216 dpi, capped at 8192 pixels
per side and about 16 megapixels. Scribe stores the page images. The original
PDF and any embedded text layer stay on the device. Each page follows the same
OCR context and job lifecycle as an uploaded image. PDFs must be unencrypted
and fit the 100 MiB input limit. After expansion, a batch can contain up to
1000 images totaling 2 GiB. The browser keeps all encoded page images in
memory until the batch is ready for hashing and upload. Large PDFs can use
the full 2 GiB plus rendering overhead. Split large documents into smaller
batches on devices with limited memory. Reselecting the same files resumes
an interrupted batch when the browser produces identical image bytes.

An ingest request creates an item and one or more item images. Each image moves
through explicit, observable stages:

```text
ingest -> validate -> segment -> transcribe -> build AnnotationPage -> review
       -> revisioned save -> derive exports/metrics -> publish
```

Long-running work is represented by idempotent jobs. A job records an immutable
snapshot of its selected processing context, the canonical input revision,
transient per-segment progress, its attempt count, and terminal status. Each
claim also creates an immutable attempt-history row containing the frozen
context and canonical input revision. Workers fence every write with the job,
attempt number, lease token, and input revision so a delayed attempt cannot
overwrite newer human corrections or silently pick up an edited model
configuration.

Cloud workers receive authenticated Pub/Sub pushes and can scale to zero when
idle. Each delivery finishes within its HTTP request and uses the same durable
claim and revision fence as local polling workers. Committed events push outbox
maintenance wake-ups; scheduled passes recover missed wake-ups, expired leases,
and delayed retries every thirty minutes. A transcription push attempt is
bounded to nine minutes and cancellation follows the existing bounded retry
policy. Private checkpoint rows persist the segmented page once and each
successful line separately, so later attempts resume unfinished lines without
rewriting the whole page or repeating checkpointed provider calls. Checkpoint
reads and writes enforce the current attempt, input revision, lease token, and
unexpired lease. Checkpoints are deleted transactionally on completion,
cancellation, permanent failure, supersession, exhausted retries, and job/item
deletion. Invalid checkpoints are
discarded and rebuilt from the original page. They never bypass the canonical
revision fence. If every allowed attempt hits its deadline, the job fails and
its checkpoints are removed; no partial canonical page is committed in that
case. Resuming reduces repeated work but does not guarantee completion within
the bounded attempt budget.

For every input source, the worker saves whole-page transcription assignments
in batches of up to 100 lines per transaction. Each successful line keeps its
own checkpoint. Progress and task events become visible together when the
transaction commits. A retry can repeat work from an uncommitted batch.
The worker takes a shared workspace lock before locking the job. Other
progress saves and upload quota checks can share that lock. Subscription
changes require exclusive access and wait for the batch to commit.

For queued Chandra and LightOnOCR jobs, the worker selects the configured
route for its worker number and model. Hosted routes accept one inference
request at a time per audience. Each job schedules one line at a time on
these routes so queued lines do not reserve extra processing slots. Local
endpoints without an audience use `llm.line_transcribe_concurrency` (default
five). Each call also counts toward global, workspace, and provider quotas.
These quotas apply per process. Size both the limits and the number of
instances for the provider's capacity. The current-line indicator shows one
active line until all calls finish. Cancellation stops scheduling new work
and waits for active calls to finish before the request returns.

Line transcription attempts every segment before deciding the page outcome;
no single line failure, including a permanent provider error, stops the job. If
at least one line succeeds, the worker commits the partial page once, records the failed
line count, and leaves each failed line's canonical subtree unchanged. A
retry after an interrupted attempt reuses checkpointed successes. An attempt
with no successful results fails or retries according to its first line
failure; a page whose lines were all unreadable completes with no text.
Cancellation still stops immediately. A call interrupted before
its result is checkpointed may run again; provider execution is not exactly-once.

Batch cancellation uses that same boundary: the batch, its active jobs, and
their current attempt outcomes change in one transaction. A worker holding a
pre-cancellation token is fenced from progress and canonical-page writes.

The successful worker transaction commits the canonical page, derived search
index, job completion, completion event, and webhooks together. That result is
still a draft. A later explicit publish verifies the expected canonical
revision and atomically commits the public snapshot, publication event,
webhooks, and coalescing Triplet mirror record. Triplet delivery happens after
commit and is revision-fenced, idempotent, and safe to retry.

Reprocessing requires the exact positive page revision the caller reviewed.
The workspace, image, and revision form an operation-level idempotency key, so
concurrent calls and retries after a lost response do not invoke segmentation
twice. The item image is read transiently from its canonical painting resource;
reprocessing never creates a second durable upload.

Every expensive foreground operation enters a global, per-workspace, and
per-capability concurrency gate before decoding images or invoking a model.
Segmentation-only work is keyed to its installed segmentor; transcription work
is keyed to its installed provider, even when the selected context names both.
The gate is cancellable and acquired atomically across all three quotas.
Reprocess idempotency records are bound to the item image from the moment they
are reserved, are deleted explicitly with that resource by the application
transaction, and are retained only for the configured audit/retry window after
they become terminal or abandoned.

Its post-provider transaction follows the global job-before-page lock order,
replaces only the expected page revision and derived index, inserts a new
append-only OCR baseline, advances the explicit `current_ocr_runs` pointer,
supersedes the old active transcription job and attempt, creates the successor
job, completes the operation reservation, and records the event/webhooks. Any
revision conflict or late database failure rolls back all of those effects. A
retry of a committed operation replays its persisted run, revision, and job
without provider work. The RPC returns the committed canonical revision and
successor job ID so clients can immediately follow the durable work.

## Supported OCR recipes

Segmentation and transcription are independent capabilities. Letters and
medieval manuscripts start with Kraken BLLA lines; newspapers additionally use
PP-DocLayoutV3 region reading order. Canonical line annotations and their
ordered revisions remain the input to editing, export, and retry recovery.

Each transcription provider uses that segmentation in one of four ways
(`internal/server/page_transcription.go`, `processTranscriptionJob`):

| Provider | Input | Uses Scribe segmentation |
| --- | --- | --- |
| Gemini, OpenAI, OpenAI-compatible, Mistral OCR | One full-page image plus the ordered line IDs and `[x,y,width,height]` boxes | Yes. The model returns only ID → text; geometry is never taken from the model. |
| GLM-OCR (`ollama`) | The same full-page request for up to 40 lines. Denser pages are sent as reading-order chunks of 40 lines, each cropped to the union of its boxes with chunk-local IDs and coordinates. Unique known IDs are accepted even if lines are missing or extra. An unusable full-page response is retried once in smaller chunks. | Yes, as above. |
| Chandra, LightOnOCR | One request per line, cropped to the line's bounding box (not its polygon). LightOn sends no prompt. | Yes, one crop per line. A crop is never widened to page width or joined with a neighboring column. |
| Kraken (CATMuS, McCATMuS), Tesseract | The full page | No. Existing line, word, and block annotations are replaced by the recognizer's own lines and words. |

Requesting a single selected line always sends that line's crop. The
assigned text replaces the line's text body; the segmented line keeps its ID,
target, hierarchy, and order.

The initial collection assumptions are Latin-script handwriting and historical
English newspapers. They determine the built-in presets, not the data model.
Additional scripts and collections use the existing trusted model registry,
workspace contexts, and selection rules. Evaluate segmentation completeness and
reading order on representative pages before adopting a collection default.

## Kraken native recognition

The Medieval manuscripts + Kraken CATMuS and Letters + Kraken McCATMuS
contexts run one full-page BLLA segmentation and recognition pass. Installed
recognition routes come from `config/ocr.yaml` and are checksum-verified at
build time. Kraken's custom JSON serialization retains reading order and
character cuts; word boxes come from the native cuts. Per-line LLM calls are
skipped. Whole-page results use the same checkpoint, input revision, lease
fence, commit, and completion event as LLM jobs. Foreground annotation
enrichment rejects these contexts; use explicit whole-page reprocessing.

CATMuS Medieval v1.6.2 is pinned to DOI 10.5281/zenodo.21488839 and McCATMuS
to DOI 10.5281/zenodo.13788177. Compare native recognition with the whole-page
LLM contexts on the same pages before choosing a collection default.

Letter presets explicitly use the `letter` document profile. After segmentation,
a landscape page with at least three lines on each side of a clear central
gutter can become two text regions, ordered left page then right page. The
same conservative detector applies to native Kraken letter recognition. It
retains a single image/Canvas and leaves ambiguous layouts in provider order.
See the [editor implementation review](../development/editor-2up-reorder-polish-proposal.md)
for thresholds and fixture limits.

Detected letter spreads replace the provider's region partition with two plain
text page regions. Heading, marginalia, and other provider region classifications
are therefore not retained on a detected spread; line/word content and geometry
are retained. Ambiguous pages and non-letter profiles keep the provider's regions.
Page 1 / Page 2 are annotation `label` metadata, never supplementing OCR text.
The detector uses a line's left edge to choose its physical page, and the editor
uses that same rule after geometry edits. Detection accuracy remains unproven
on representative real scans, margin notes, and fold-crossing handwriting.

Opt-in advanced provider diagnostics retain bounded failed transcription response
bodies in the existing workspace-scoped audit rows, outside canonical OCR state.
See [observability](../operations/observability.md#advanced-provider-failure-diagnostics)
for activation, restricted SQL inspection, redaction, and retention.

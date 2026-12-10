# Page classification and automatic context selection

**Status:** automatic classification and routing are implemented. The
evaluation plan below remains a proposal and needs locally verified labels.

The current HTR trial asks Gemini Flash-Lite for material (including printed
versus handwritten manuscript), page layout, and language. `manuscript` means
handwriting of any age; it does not imply a medieval date. The trial uses one
Gemini Flash-Lite request per page. Its output informs context selection and
the transcription instructions, and the resulting annotation records that
processing history. Explicitly supplied contexts take precedence. The intended
fallback is GLM-OCR; Latin manuscript pages use LightOnOCR, while other
handwriting uses Gemini Pro. Catalog language and Getty AAT genre identifiers
remain authoritative when available.

The earlier local-router proposal and its evaluation plan are retained below as
historical research. Their model choice, language policy, rollout sequence,
persistence layout, and reprocessing behavior are not current behavior. For
the implemented behavior, see [Contexts](contexts.md).

## Problem

Islandora operators now choose from twelve model-specific Scribe actions:
document type (letters, medieval manuscripts, newspapers) multiplied by model
(GLM-OCR, Gemini Pro, Kraken), eight for single images and four for paged
content. A thirteenth, generic action leaves the choice to Scribe. Choosing the
wrong one costs money or accuracy, and the choice is repeated for every
object.

Scribe can already choose a context itself. An action with `context_id: 0`
asks the selection-rule engine to resolve one from item metadata. That path is
not useful today, for two reasons:

1. **There are no signals.** `ScribeDerivative::generateData` sends only
   `external_identifier` and `title`. Catalog language, genre, resource type
   and Islandora model never reach Scribe.
2. **Nothing looks at the page.** Resolution happens once per request, before
   any image is read. A printed book with handwritten inserts, or a blank
   endpaper, gets the same context as every other page.

The goal is one "Transcribe with Scribe" action per derivative kind (single
image and paged). It should route each page to a good context, abstain when
it is unsure, and show its reasons. It must not add a second rule engine,
change the canonical-page invariants, or make a per-page call to a paid
model.

## Decision summary

1. **Two signal sources, one router.** Catalog metadata from Drupal and a
   small page classifier each write flat scalar fields into the metadata bag.
   The existing selection rules (priority order, first match wins, explicit
   default) choose the context. The rule engine does not change.
2. **Classify only what pixels show reliably.** The classifier reports
   whether a page has text, its material (printed, typewritten, handwritten,
   or mixed), and its layout. Language comes only
   from the catalog. The classifier does not decide "newspaper" or "letter":
   those are catalog facts, and layout is only weak evidence for them.
3. **Abstain instead of guessing.** Each head has a per-class probability
   threshold, tuned on local pages to reach a target precision. Below the
   threshold the field is `unknown`, which matches no classifier-specific
   rule. Catalog rules may still match; otherwise the page uses the GLM-OCR
   workspace default.
4. **Start with an existing open model.** The GlamScribe page router
   (MobileNetV4-small, Apache-2.0, about 35 ms per page on one CPU thread)
   runs as a registered, checksum-pinned capability in the segmentor service.
   Fine-tune it on Lehigh labels only if the local evaluation shows that it
   is needed.
5. **Shadow mode before routing.** Phase 1 classifies pages and records the
   proposed context next to the context the operator actually chose. Pages
   are routed automatically only after the proposal passes the evaluation
   gates below.
6. **The context is pinned before any provider call.** In automatic mode the
   worker classifies the page and resolves its context first. It then pins
   the context on the job, under the lease and revision fence, before any
   segmentation or transcription call. Retries reuse the pinned context.
   The canonical AnnotationPage records the classifier's output and the
   instructions supplied to the transcription model as processing provenance.
7. **Use GLM-OCR for the fallback and printed text.** Route Latin manuscripts
   to LightOnOCR and modern handwriting to Gemini Pro. After the evaluation gates pass, automatic routing is the
   default when a request omits a context; an explicitly supplied context wins.
8. **Identify genres by Getty AAT URI.** Preserve the URI in catalog metadata
   and use it for rules. Labels are useful for display but are not stable rule
   identifiers. Inventory the site's terms before writing the rules.

## Prior art

| Work | What it does | Relevance to Scribe |
|---|---|---|
| [GlamScribe router](https://github.com/tpendragon/glamscribe/tree/main/router) ([models](https://huggingface.co/tpendragon/ocr-runner-page-models)) | A 512 px MobileNetV4-small classifier with these heads: `has_text`, material (printed, typewritten, handwritten_modern, manuscript_premodern, woodblock, mixed_form, none), layout (simple, multi_column, complex, table_or_toc, image_only), script, and orientation. An Elixir `PageRouter` maps its output to OCR engines. | The closest match in purpose and cost. Its labels came from a Qwen VLM "teacher" applied mostly to Princeton pages. On 637 held-out pages, scored against those teacher labels, it reports material 0.874, layout 0.873 and has_text 0.970. On a 40-page hand-keyed set it scores material 0.875, layout 0.925 and script 0.60. The authors say to trust script only as a prior and to prefer catalog language. Material is decided by argmax with no threshold. Known confusions: typewritten↔printed, mixed_form, and manuscript_premodern↔handwritten_modern. A separate [crop-level script model](https://github.com/tpendragon/glamscribe/blob/main/router/SCRIPT_MODEL.md) fixes most script errors (38/40 pages), at about 56 ms per page. |
| [ATRIUM page classifier](https://arxiv.org/abs/2606.07558) (Charles University and Czech Academy of Sciences, 2026) | Fine-tuned eleven-class page classifiers for archival scans dated 1920–2020: text, handwritten, typed, photo and drawing, each with or without a table layout. Trained on 48,499 labeled pages. | In-domain fine-tuning reaches 98–99% top-1 with many backbones (RegNetY, ViT, fine-tuned CLIP). The backbone matters less than in-domain labels. Zero-shot CLIP was reported below 50%. Do not rely on zero-shot embeddings; plan for a few hundred local labels. |
| [Seuret et al., ICDAR 2023](https://arxiv.org/abs/2305.07131) and [ocrd-typegroups-classifier](https://pypi.org/project/ocrd-typegroups-classifier/) | Recognizes the font group of a line and selects (SelOCR) or blends (COCR) font-specific OCR models for early printed books. | Selecting a model by visual class is established prior art. It gave a modest overall gain: CER 1.92 → 1.82. Blending only paid off when fonts changed within a line (2.59 → 1.95), at higher cost. The authors recommend the cheap selection unless content is mixed within lines. This supports one context per page and argues against blending per line. |
| [Transkribus model guidance](https://help.transkribus.org/choosing-a-model) | Users pick a model by century, language, material and script, then test it on a sample. | The largest HTR platform still selects models by hand. The signals it uses (date, language, material, script) are the same ones this design uses. |
| GT-free quality estimation: [Springmann et al.](https://arxiv.org/abs/1606.05157), [HTR without ground truth](https://arxiv.org/abs/2201.06170) | Lexicality and confidence measures that correlate with CER, used to compare models without a transcription. | An alternative router runs a cheap model first and escalates when estimated quality is low. Deferred: it doubles OCR on hard pages, and the measures are weaker on handwriting. Still useful later as a post-hoc check on routing. |
| Language ID: [DocLangID](https://arxiv.org/abs/2305.02208), [GlotLID](https://arxiv.org/abs/2310.16248) | Identifies a document's language from extracted text. Accuracy falls on noisy text and between closely related languages. | Language ID needs OCR output, so it cannot route the first pass. Use catalog language for routing. Post-OCR language ID is at most a later consistency check. |
| Selective classification ([Geifman and El-Yaniv, 2017](https://arxiv.org/abs/1705.08500)); model cascades ([FrugalGPT](https://arxiv.org/abs/2305.05176)) | Reject low-confidence predictions to reach a target risk. Route to cheaper models first. | Basis for per-class thresholds that fall back to `unknown` and the default context, instead of forcing a label. |

What the prior art shows:

- A small CNN on a 512 px thumbnail is enough to tell print from handwriting
  and to find blank pages. A paid VLM call per page is not needed.
- Accuracy on unseen collections is the weak point. Teacher-label metrics
  overstate it. Measure on local hand-labeled pages.
- Script and language from pixels are unreliable. Every source prefers
  catalog metadata.
- Nobody routes between a newspaper context and a letter context from pixels
  alone. That decision belongs to the catalog.

## Design

### Signals

All signals are flat scalar strings, so they fit the existing `metadata_json`
limits (64 fields, 4 KiB values) and rule operators (`eq`, `neq`,
`contains`, `starts_with`, `ends_with`).

**Catalog** (supplied by Islandora, persisted on the item):

| Key | Source (Islandora node) | Example |
|---|---|---|
| `catalog.model` | `field_model` term name | `Newspaper`, `Paged Content`, `Page` |
| `catalog.resource_type` | `field_resource_type` | `Text` |
| `catalog.genre` | `field_genre` Getty AAT term URIs, pipe-joined | the URI for `letters (correspondence)` |
| `catalog.language` | `field_language` ISO 639-2 codes, pipe-joined | `eng`, `ger\|lat` |
| `catalog.year` | first year from `field_edtf_date_created`, otherwise `field_edtf_date_issued` | `1862` |

A paged item sends these on its parent node. A page node inherits them from
its parent unless the page sets its own value.

**Page classifier** (one record per item image and classifier version):

| Key | Values |
|---|---|
| `page.has_text` | `true`, `false`, `unknown` |
| `page.material` | `printed`, `typewritten`, `handwritten`, `mixed`, `unknown` |
| `page.layout` | `simple`, `multi_column`, `complex`, `table`, `image_only`, `unknown` |

Scribe maps the upstream labels onto this set and does not pass raw upstream
labels to rules. Both modern and premodern handwriting map to `handwritten`;
`woodblock` and `none` become `unknown`, and `mixed_form` becomes `mixed`.
This shields workspace rules from upstream renames.
Script stays out of v1. Lehigh's collections are almost all Latin script, and
a non-Latin `catalog.language` can route to the fallback through a rule.
GlamScribe's crop script model can be added later as `page.script` if needed.
Before implementation, verify the actual Drupal field mappings and how
multivalued URI lists interact with rule matching; avoid substring matches
that could mistake one URI for another. Do not assume every local term is AAT.

### Classifier capability

- Add a `classifier` section to `config/ocr.yaml` with the model URL, a
  SHA-256 pin, the label map and the per-class thresholds. Build and verify
  it like the Kraken and PP-DocLayout artifacts. Inference never downloads
  weights.
- Serve it from the existing segmentor service as `POST /classify`. That
  service already runs CPU-only Python with torch. It needs `onnxruntime`
  added to the hash-locked requirements, or the weights loaded through
  `timm`. Input is a `!512,512` thumbnail from the image service, not the
  full master.
- Go code in `internal/segmentor` exposes `Classify(ctx, image) (PageClass,
  error)`. The response carries the classifier ID, version, mapped labels and
  raw per-class probabilities. Thresholds are applied in Go from
  configuration, so retuning them does not require a new image.
- Thresholds are per class: report a label only when its probability is at
  least the threshold for that label. Choose each value on the validation
  split to reach ≥95% precision for that class, and record it with the
  classifier version.

### Routing

Routing reuses `ContextStore.ResolveForWorkspace`. The worker merges the
item's persisted catalog metadata with the page fields and calls the
resolver. Rules belong to the workspace. Scribe ships recommended example
rules in the operator guide, not hard-coded routes. Initial recommended rules:

| Priority | Conditions | Context |
|---|---|---|
| 100 | `page.has_text eq false` | workspace default (shadow only; see phase 3) |
| 90 | `page.material eq handwritten` and catalog metadata identifies a manuscript in Latin (`lat`) | Latin manuscripts + LightOnOCR |
| 80 | `page.material eq handwritten` | Letters + Gemini Pro |
| 70 | `catalog.model eq Newspaper` | Newspapers + GLM-OCR |
| 60 | `page.material eq printed` | printed-text context + GLM-OCR |
| 60 | `page.material eq typewritten` | printed-text context |
| — | no match (`unknown`, `mixed`, conflicts) | workspace default + GLM-OCR |

Rule priority determines how catalog and classifier signals interact. The
examples place confidently identified handwriting before newspaper metadata,
so a handwritten insert in a newspaper routes to handwriting. A conflict,
such as a letter classified as printed, still resolves to one context, and
both values stay in the evidence for review. Verify the priorities against
local pages during shadow mode.
Manuscripts without a cataloged Latin language do not match the LightOnOCR
rule; a page classified as handwritten can still match the Gemini Pro rule.

### Where it runs

Classification is a stage inside the existing transcription job. No new job
kind or queue is added.

```text
claim -> [classify -> resolve -> pin context]  -> segment -> transcribe -> commit
          (auto mode only changes the snapshot;
           shadow mode only records a proposal)
```

- **Shadow mode** (phase 1). The job keeps the operator's explicit context.
  After claiming, the worker classifies the page, resolves a proposed
  context, and stores both in `page_classifications`. A classifier failure is
  logged and never fails the job.
- **Automatic mode** (phase 2). A request with no explicit context and the
  workspace setting `auto_route` creates the job with the workspace default
  snapshot and `route_pending = 1`. On the first claim, the worker
  classifies, resolves, and replaces `context_snapshot` and `context_id` in
  one fenced transaction. That transaction also clears `route_pending`,
  writes the classification and routing evidence, and fixes the attempt
  row's frozen context. All of this happens before any provider call. Later
  attempts see `route_pending = 0` and use the pinned snapshot. If the
  classifier is unavailable, the job retries under the existing retry policy.
  When retries run out, the job routes to the default with the reason
  `classifier_unavailable`; it does not fail.
- **Reprocess** keeps its current rule: an explicit context is required. The
  editor shows the proposal as the preselected option. Today `ReprocessItemImage`
  resolves with empty metadata. In automatic mode it should reuse the
  persisted item metadata and latest classification instead.
- **Explicit context always wins.** An operator override is the existing
  explicit context ID. No separate override field is added.

After the gates pass, automatic routing is the default for requests without a
context. Roll out deliberately by workspace; shadow mode remains available
before a workspace passes its gates. Configure the default to use GLM-OCR,
and add a printed-text context using GLM-OCR for printed and typewritten pages.

Granularity is per page, because jobs already are. Smoothing across an item
(for example, routing every page to the book's majority material unless a
page is confidently different) needs every page classified before any page
is routed. Add it only if shadow mode shows that per-page routing flips
between contexts within books often enough to matter.

### Persistence

#### Provenance and hOCR

Scribe intends to align its classification provenance with the [AI4LAM
Transcript Provenance Metadata Elements, version 1.0](https://doi.org/10.5281/zenodo.21287085)
(TPME). TPME describes provenance elements and leaves serialization to local
implementations; it does not prescribe a specific hOCR encoding or a dedicated
field for a classifier's output. Do not treat an unreviewed language prediction
as the authoritative language of a transcript.

Classification is an input to the resulting transcription because its output
is used to choose a context and supplied as part of the transcription prompt.
The canonical IIIF AnnotationPage is the artifact whose provenance Scribe
intends to align with TPME. Record classification as a distinct processing step
linked to the transcription it influenced, and record the classifier's
provider, effective model, prompt or prompt version, processing time, and
validated material, layout, and language predictions. Record the actual
instructions supplied to the transcription model, including the classifier
output, as transcription application parameters. Distinguish that input from
the classifier's own prompt. Also record the selected context and catalog
metadata, keeping catalog language distinct from the model's prediction.
Retries must reuse or accurately attribute the result, and reprocessing must
not make a newer result appear to describe an older transcript.

Project this canonical provenance into the exported hOCR head and other export
formats when they support it, using TPME processing terms and explicitly
documented Scribe serialization. Escape metadata values and do not include API
credentials. This is an intended alignment, not a claim of TPME conformance.
Classification is not yet implemented in Scribe, and neither the canonical
provenance nor the hOCR projection described here exists yet.

The following proposed derived table can support reporting and retry handling;
it does not replace the processing provenance in the canonical IIIF artifact:

```sql
CREATE TABLE page_classifications (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  workspace_id BIGINT UNSIGNED NOT NULL,
  item_image_id BIGINT UNSIGNED NOT NULL,
  transcription_job_id BIGINT UNSIGNED NOT NULL,
  classifier_id VARCHAR(64) NOT NULL,        -- e.g. glamscribe-router
  classifier_version VARCHAR(64) NOT NULL,   -- artifact sha256 prefix
  has_text VARCHAR(16) NOT NULL,
  material VARCHAR(32) NOT NULL,
  layout VARCHAR(32) NOT NULL,
  scores JSON NOT NULL,                      -- bounded raw probabilities
  proposed_context_id BIGINT UNSIGNED NULL,
  matched_rule_id BIGINT UNSIGNED NULL,      -- NULL = default fallback
  mode ENUM('shadow','auto') NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY (transcription_job_id),
  INDEX (workspace_id, item_image_id)
);
```

Plus `transcription_jobs.route_pending TINYINT NOT NULL DEFAULT 0`. Rows are
deleted with their item image, like checkpoints. The evidence the working
notes asked for maps to columns: classifier ID and version, scores, selected
context, matched rule, and the catalog values snapshotted in the job's
existing metadata.

### API and UI

- `ItemImage` gains a read-only `PageClassification` message. It carries the
  labels, the proposed context, the matched rule, the mode and whether the
  proposal equals the context used.
- The editor header shows "Routed: Letters + Gemini Pro (handwritten,
  rule 80)" or "Proposed: … (operator chose …)". In shadow mode a mismatch is
  a visible badge. Reprocess preselects the proposal.
- `GetContextMetrics` gains no new fields. A small report (an SQL view or
  CLI) joins `page_classifications` to correction distance and token usage,
  per proposed versus chosen context. This is the phase 1 evaluation
  instrument.

### Islandora

- `ScribeDerivative::generateData` and the paged-content import add the
  `catalog.*` keys to their base64 metadata. Drupal resolves taxonomy terms
  to codes and Getty AAT URIs, retaining labels for display as needed. Scribe
  never queries Drupal.
- Ship two actions, "Transcribe with Scribe (automatic)" for single images
  and for paged content, both with `context_id: 0`. Keep the
  model-specific actions while shadow mode runs. Delete them once automatic
  routing passes the gates. This is greenfield work, so no compatibility shim
  is needed.

## Evaluation and gates

The aim is lower routing regret, not classifier accuracy for its own sake.

1. **Labeled set.** About 400 local pages, stratified across newspapers,
   letters and diaries, medieval manuscripts, printed books, typescripts,
   blank and illustration pages, mixed pages, and non-English material. Label
   has_text, material and layout by hand. A second labeler covers 100 pages
   to measure agreement. Split by item: 50% validation (threshold tuning),
   50% test.
2. **Weak labels for free.** Existing jobs record the context each operator
   chose, and their correction distance shows how well it worked. Use them
   to pick pages for the labeled set and as a sanity check, not as ground
   truth.
3. **Routing oracle.** For a 60-page subset with corrected transcriptions,
   run every candidate context. The oracle is the context with the lowest
   CER. Use htr's `ocreval` scorer when it is available, or line-aligned CER
   until then. Record the cost of each run.
4. **Gates for enabling automatic mode**, measured on the test split and
   then on four weeks of shadow traffic:
   - material precision ≥ 0.95 on every class that has a route;
   - abstention (routed to default) ≤ 25% of pages;
   - mean CER regret against the operator's choice ≤ 1 point, and against
     the oracle no worse than the operator's;
   - cost per page no higher than the operator's choice;
   - no page that has text classified `has_text = false` at the chosen
     threshold.

If the off-the-shelf model misses the material gate, fine-tune its material
head using a separate training split and evaluate it on held-out items; do not
train on the test set. The number of labels needed is unknown. Train outside
this repository, then pin the artifact the same way as the original.

### What to label

Each row identifies one page by stable item and page identifier, with a link
to its image. Record the labels independently of the model's suggestions:

| Field | What the labeler records |
|---|---|
| Text present | `yes`, `no`, or `uncertain`; visible handwriting, marginal notes and text in illustrations count as text. |
| Material | `printed`, `typewritten`, `handwritten`, `mixed`, `none`, or `uncertain`. Use `mixed` when meaningful text spans more than one material. |
| Layout | `simple`, `multi_column`, `complex`, `table`, `image_only`, or `uncertain`; select the dominant layout and note ambiguities. |
| Notes | Illegibility, faint or cropped text, conflicting materials, or other reasons for uncertainty. |

Preserve catalog language, genre URIs, and operator-selected context alongside
each page as evaluation evidence; do not ask labelers to infer language or
document genre from the image. Use pages from different items and collections,
including difficult scans, blank-looking pages, and mixed pages. Select the
100 double-labeled pages from the same 400 and have both people label them
independently before reconciling disagreements. Keep all pages from the same
item in one split. Record class counts and uncertainty intervals: 400 pages
may not contain enough examples to establish 95% precision for every class.

The separate 60-page OCR comparison needs reliable corrected transcriptions,
not merely the three visual labels. Existing corrections can be used if they
are suitable; otherwise someone must transcribe and review those pages. The
60 can be selected from the 400. Zero observed false blank predictions is an
evaluation result, not proof that a future text page can never be missed;
blank skipping needs continued monitoring and its own approval.

## Phases

1. **Signals and shadow mode.** Islandora sends catalog metadata. Add the
   classifier capability, the `page_classifications` table, shadow
   classification in the worker, the editor badge, and the evaluation
   report. Routing does not change.
2. **Automatic routing.** Add `route_pending`, workspace `auto_route`, the
   two Islandora automatic actions, and the recommended rules in the
   operator guide. Enable automatic mode by default after each workspace passes
   the gates; a supplied context always takes precedence.
   Remove the model-specific actions.
3. **Skip blank pages.** Once `page.has_text = false` has shown zero false
   negatives over a meaningful shadow volume, complete such jobs with an
   empty page and no provider call. The existing all-unreadable outcome
   records this, with the reason in the classification row. This is where
   most of the direct cost saving is, because covers, endpapers and plates
   are common in paged content.
4. **Optional, driven by data.** Item-level smoothing; `page.script` from
   the crop model; post-OCR quality or language checks that flag routing
   mistakes for review.

## Alternatives considered

- **A VLM call per page** (for example Gemini Flash with an enum schema).
  It needs no new infrastructure, but it adds cost, latency and
  nondeterminism to every page, plus another provider outage path. It is
  still useful offline, as GlamScribe used it, to pre-label pages for
  annotators to confirm.
- **Representative-page sampling per item.** Cheaper, but per-page
  classification already costs about 35 ms on a CPU, and sampling misses
  inserts and blank pages. Rejected.
- **Cascade by OCR quality** (cheap model first, escalate on low estimated
  quality). Two OCR passes on hard pages, and weak GT-free metrics for
  handwriting. Deferred to phase 4, as a check rather than a router.
- **Per-line model selection or blending** (SelOCR or COCR). A small gain
  except where fonts change within a line, and it conflicts with Scribe's
  whole-page transcription calls. Rejected.
- **A new routing DSL, numeric confidence operators, or a classifier inside a
  transcription context.** Thresholding into `unknown` keeps the rule engine
  as it is. A context's output updates the canonical page, so a context
  cannot serve as a classifier. Rejected.

## Risks

- **Domain shift.** Princeton-trained labels on Lehigh scans. Mitigated by
  local gates and optional fine-tuning.
- **Silent bad routes.** Mitigated by abstention, recorded evidence, the
  editor badge, and the shadow comparison report.
- **Lost text from blank-page skipping.** Phase 3 is gated separately, with a
  zero-false-negative requirement.
- **Catalog quality.** Missing or wrong `field_language` or `field_genre`
  sends the decision back to the classifier or the default. Nothing breaks,
  but these gaps should appear in the report.

## Open questions

1. Which Getty AAT URIs are actually used locally for letters, diaries and
   newspapers, and how should local or unmapped terms be handled?
2. Who will label the 400 pages, and who can independently label 100 of the
   same pages? Are suitable corrected transcriptions available for 60 pages?
3. What sample sizes and uncertainty bounds are needed for each class before
   the proposed precision gate can support rollout?

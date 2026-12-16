# Contexts

A context is a first-class resource that selects and configures one segmentation
model and one transcription model. Contexts let users reuse a processing setup
across items without embedding provider switches throughout the UI.

A context may include selection metadata used to resolve the best context for
an image. Provider endpoints and credential policy remain administrator-owned;
workspaces select registered capabilities rather than arbitrary authenticated
network destinations.

`ContextService.GetModelCatalog` is the client discovery contract. Its
descriptors intentionally contain only safe selection metadata. The server
builds the catalog from trusted configuration, validates every context against
it on create/update, and resolves endpoint, audience, and credentials only when
executing a job. Context protobuf fields for client-controlled provider URLs or
audiences are reserved and must not be reintroduced.

Optional sampling controls are model capabilities, not provider-wide guesses.
Clients show temperature only when the selected model descriptor advertises it;
the server validates the same capability when a context is written.

Transcription responses that repeat the complete sent prompt, return only the
context's custom instructions, or contain the full standard task instructions
are rejected as having no usable transcription. Billed token usage is retained
in the metadata-only audit, with a fixed error message instead of the prompt or
response. Partial phrases such as "not legible" within ordinary prose are
preserved. Existing annotations are not replaced by rejected region responses.

Context quality is read through the generated Connect
`ContextService.GetContextMetrics` RPC. It summarizes committed processing and
correction data; there is no parallel REST metrics route.

Context and selection-rule discovery uses signed workspace-bound keyset pages;
see [context catalogs and selection rules](../api/contexts.md). Resolution is
deliberately finite: workspace rule admission, rule conditions, and flat scalar
metadata all have explicit ceilings so adding contexts cannot turn a processing
request into an unbounded database scan or string-matching workload.

## Page classification and automatic context selection

When a request omits a context, Scribe asks Gemini Flash-Lite to classify each
page's material, layout, and language. It combines that result with available
catalog metadata and evaluates workspace selection rules. Catalog language
takes precedence over the model's language guess. An explicitly supplied
context bypasses classification.

If no workspace rule matches, handwriting in Latin selects the built-in
LightOnOCR manuscript context; other handwriting selects Gemini Pro. Other
pages use the workspace default, which should be configured for GLM-OCR. The
workspace must have a Gemini credential and the selected providers configured.
The choice and classifier output are pinned before segmentation and reused on
retry. The canonical IIIF AnnotationPage records the classifier model, prompt,
output, and any instructions passed to transcription; hOCR exports include
that evidence using TPME element names. LightOnOCR accepts image-only requests,
so its recorded transcription instructions are empty.

Classification is a model prediction, not a catalog assertion. The local
[evaluation notes](page-classification-ideas.md) describe the research and
remaining validation work; the included example labels are provisional.

When adding a context field:

1. define its semantics and default in the protobuf contract;
2. validate it at the API boundary;
3. prove the runtime consumes it;
4. expose it from the provider or segmentor capability descriptor;
5. add an API and UI round-trip test.

Do not add configuration-shaped fields that the processing pipeline ignores.

For practical workflows, see [use processing contexts](../getting-started/using-contexts.md).
For catalog extensions, see [add a transcription model](../development/adding-transcription-model.md),
[add a segmentation model](../development/adding-segmentation-model.md), and
[add a system context](../development/adding-system-context.md).

## Page transcription and diplomatic prompts

All instruction-following transcription models send one full-page image plus a compact list of the
existing line IDs and pixel boxes. The response contains only line IDs and
text; Scribe retains the canonical geometry, hierarchy, language and extension
properties. The same path serves whole-page enrichment. A request to enrich a
single selected line still sends its crop. Mistral uses structured document
annotations. GLM-OCR sends pages with more than 40 lines as reading-order
chunks, each cropped to its lines' union with local IDs and boxes. Chandra and LightOn
transcribe each line crop separately; LightOn uses image-only transcription
with deterministic decoding. Kraken and Tesseract ignore existing segmentation
and replace it with their own lines and words. In automatic mode,
printed pages without a matching workspace rule use the **Printed text + Tesseract**
context. Tesseract performs layout detection and OCR locally in one CPU pass
with the installed language pack selected from the classifier’s ISO 639-3
code. Unknown, mixed, and unavailable languages fall back to English.
Classification still runs before selecting the context. Native Kraken retains
its full-page OCR path.

LightOn figure elements and their generated descriptions are removed from each
response before transcription. An unfinished opening figure element is dropped
through the end of that response. Untagged text is retained.

The shared task asks for visible text without modernizing character forms,
correcting spelling, adding unwritten diacritics, or completing familiar text
from memory. Partly illegible text uses `[?]`. An entirely unreadable line is
empty in a page response; its existing canonical subtree is preserved. A missing,
duplicate or unknown line ID, missing text field, malformed JSON, or returned
geometry rejects the page response before any result is applied. There is no
automatic per-line fallback that would multiply provider calls after a bad
page response. The one exception is GLM-OCR: an invalid full-page response is
retried once as chunks of at most 20 lines.

Context instructions still control collection-specific inclusion conventions.
The defaults do not globally exclude stamps, marginalia, library marks or
struck-through text. Inclusion and paragraph-joining rules belong to each
collection's transcription policy. Scribe keeps
text associated with its detected physical lines instead of joining paragraphs.

Gemini's default output ceiling is 16,384 tokens rather than the old per-line
1,024-token budget. A higher ceiling permits complete pages; it does not force
the model to generate that many tokens. Exact cost depends on image resolution,
prompt, output, thinking and retries. Compare billed usage and correction accuracy
on the same checked pages before claiming a measured saving. The model's internal
image resizing can still reduce tiny-text accuracy on dense pages.

LightOnOCR is configured for Cloud Run; its endpoint and cutover procedure are
documented in [deployment](../operations/deployment.md#cloud-run-lightonocr).

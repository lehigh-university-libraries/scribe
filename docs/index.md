# Scribe

Scribe ingests handwritten documents, couples segmentation and transcription
models through reusable contexts, and stores correctable OCR as IIIF
Presentation 3 AnnotationPages with the IIIF Text Granularity Extension.

## Processing a page

When a context is omitted, Scribe classifies each page and chooses a context.
An explicitly supplied context takes precedence.

```mermaid
flowchart TD
    A[Page image and catalog metadata] --> B{Context supplied?}
    B -- Yes --> C[Use the selected context]
    B -- No --> D[Classify material, layout, and language]
    D --> E[Select a context using classification and catalog metadata]
    C --> F[Segment and transcribe the page]
    E --> F
    D -->|Classification guides supported transcription prompts| F
    F --> G[IIIF AnnotationPage with transcription and provenance]
    G --> H[Review and correct in the editor]
    H --> I[Export hOCR or other formats]
```

See the [classification proposal](concepts/page-classification-ideas.md) for
routing and provenance details.

Use this documentation according to the task in front of you:

- [Run Scribe locally](getting-started/index.md).
- [Choose and configure a processing context](getting-started/using-contexts.md).
- [Understand the canonical IIIF model](concepts/canonical-iiif.md).
- [Mark ground truth and compare segmentation](concepts/segmentation-evaluation.md).
- [Add a provider, segmentor, or RPC](development/index.md).
- [Integrate an external editor](api/index.md).
- [Deploy and operate Scribe](operations/index.md).
- [Review release criteria and engineering invariants](reference/release-criteria.md).

The repository favors a modular monolith plus a worker. Connect schemas are the
application API contract; IIIF Presentation 3 is the document interchange and
persistence contract. Generated files and documentation are checked in and CI
verifies that they match their sources.

## Project status

Scribe is greenfield software under active hardening. Do not infer production
readiness from the presence of a UI or a checked box. The current acceptance
criteria live in [release criteria](reference/release-criteria.md), the durable
rules live in the [engineering contract](reference/engineering-contract.md),
and executable checks live behind `make ci`. `AGENTS.md` is a concise
repository entry point to those published sources.

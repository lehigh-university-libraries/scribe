# Editor: 2-up letters, reading order, and polish

Status: implemented with the scope adjustments below, authorized 2026-11-14.
Focused validation passes; the full repository contract remains blocked by the
local OCR image/runtime environment.
Builds on the [editor UX review](editor-ux-review.md).

## Review of the original proposal

The proposed priorities were sound: repair selection and geometry first, make
image + transcript the default, and keep reading order in canonical `items`.
Inspection found several opportunities to reduce the implementation:

- Document profiles and ordered region-aware OCR pages already exist. Letters
  presets now explicitly select the `letter` profile; a second page-layout
  configuration system is unnecessary for automatic spread detection.
- HTR already exports canonical line order. Its generic word matcher considers
  vertical overlap, however, so two columns sharing a baseline could mix words.
  The Scribe export boundary now applies full spatial/explicit ownership.
- Native Kraken output already uses word `partOf` links to line annotations.
  The save path now makes that ownership durable independently of item order,
  instead of moving new lines behind committed lines.
- Line resize already scales owned words on the server. Applying the same
  transform in the draft avoids a surprising geometry change on save. This
  replaces the proposed resize warning/leave-words-behind behavior.
- The reducer already handles reading-order rebases and conflict presentation;
  reordering needs neither a new persistence path nor a business RPC.

## Implemented behavior

The first textual result opens Transcript once per Canvas. An explicit mode
choice wins. Basic exposes Transcript, Read, and Off; Advanced reveals Edit,
Outline, Add word, Split to words, and Join words. The Advanced preference is
local to the browser. Keyboard shortcuts can explicitly open advanced editing.
Transcript retains line handles and hides word hit targets and markers.

Deleting a word selects the previous surviving word in its owning line, then
the next word, then the owning line. Structural selection fallback never picks
a block region. Moving a line translates its owned words in one history entry;
resizing scales them together. Drag origins are captured in image coordinates
at pointerdown, and preview and release use the same clamped image geometry.
Pointer cancellation discards the drag.

The transcript pane is a separate component. Grips support dragging and
Shift-click range selection. Drop above/below a row inserts before/after it;
Alt+ArrowUp/Down moves a line and announces the change. Word-only imported
transcript rows also move as bundles rather than remaining anchored among moved lines. Reorder is an ordinary
undoable draft edit, subject to the normal save/revision/rebase fences. Lines
and owned words travel together; unknown annotations remain present. Metrics
count the minimum moved surviving transcript rows (common rows minus a longest
increasing subsequence), separately from additions and deletions.

Letter segmentation uses a conservative central-gutter detector: landscape
image, at least three lines on each side, a clear gutter at least 4% of image
width, with its midpoint between 35% and 65% of image width. Crossing lines or
insufficient evidence retain provider order. Detection groups lines into two
text regions in left-page/right-page order and retains one Canvas. Native
Kraken recognition and line-based segmentation use the same detector.

Detected regions have Page 1 and Page 2 annotation labels, separate from their
supplementing text bodies. Transcript shows page headings
and Fit spread / Fit page 1 / Fit page 2 controls. Initial fit favors a page;
row selection uses the existing ensure-visible pan without re-fitting or losing
manual zoom. Explicit fit controls still fit a page or the spread.

## Validation

Focused evidence covers deletion focus, line/word transforms, clamped preview
and commit, viewport movement during dragging, keyboard and range dragging,
explicit ownership after a second save, column words and non-geometric order
in text/hOCR/ALTO/PAGE exports, and conservative detection fixtures.

Validation recorded on 2026-11-14:

- Frontend contract: 233 web tests and production build pass; the plugin's
  final suite has 174 passing tests and its build/package/type checks pass.
- All 14 Chromium scenarios pass against real Connect/MariaDB, including the
  new mounted keyboard/drag/undo reorder scenario.
- Go acceptance covers manual order and ownership through two real Connect
  saves and reloads; focused reconciliation/export tests and the layout,
  context, and hOCR suites pass.
- Strict documentation build and diff whitespace checks pass. Repository lint
  reported zero issues.
- `make ci` was attempted. Disk exhaustion first interrupted lint; after
  cache cleanup lint passed. The amd64 segmentor image then failed with an
  illegal instruction under QEMU on this ARM host. The normal Compose browser
  setup also could not bind the host secret path; an isolated MariaDB with
  copied test secrets allowed the complete real-browser run to pass. No cloud
  credentials were used. Full CI/release approval is not claimed.

A one-line empty-value quoting fix in the existing uncommitted
`ci/onprem-compose_test.sh` cleared ShellCheck before the full contract ran.

## Remaining limits

Detector fixtures are synthetic. Representative real spreads, margin notes,
and fold-crossing handwriting are still needed before claiming detection
accuracy. Portrait spreads and pages with fewer than three lines per side
intentionally retain provider order.

This pass does not add a SetPageLayout RPC, split Canvases, or make dragging
change a line's physical region. Detected-spread reordering is restricted to
the same physical page, so the transcript and region-based exports agree. A line's image geometry determines its page
heading. Fit spread remains available for ambiguous cases. A manual layout
mutation should be designed with real misdetection examples and preserve
unknown region properties; it must remain a backend operation shared by
external editors. Arbitrary inter-region reading-order changes also need
explicit export acceptance before being treated as region reassignment.

## Follow-up implementation review (2026-11-16)

- Mixed-granularity exports replace every canonical line's word assignment,
  including an empty assignment. Synthetic word-only rows and safe per-line
  inference on pages without canonical words retain their existing exports.
  Legacy hOCR views keep wordless line text in its own full-line box.
- Spread identification uses annotation labels rather than transcribed content.
  Headings, reorder restrictions, and derived export region membership share
  the detector's left-edge page rule, including boxes moved across the fold.
- Kraken letter results have both page blocks first, followed by left-page and
  right-page line/word bundles. Provider-response tests exercise this path,
  word identity/ownership retention, and unchanged non-letter results. An hOCR
  provider-response test exercises letter-only detection and unchanged regions
  and hints for non-letter contexts.
- Reorder counts use `n − LIS`; accepted history edits announce their resulting
  position. Blocked/no-op requests do not announce success. Deletion can select
  a remaining word-only row when the last line disappears.
- Manuscript context profiles retain their previous behavior for both LLM and
  native Kraken presets. Provider-region classification loss on detected spreads
  is explicitly documented in the processing pipeline.

Real-scan detector validation and a fully passing repository contract remain
required; synthetic tests do not establish recognition or detection accuracy.

Follow-up validation: all 178 plugin tests, 233 web tests, frontend/package builds,
the strict documentation build, and all 14 browser scenarios against real
Connect/MariaDB pass. The server, hOCR, context, and layout suites pass with the
Go race detector, including the new mixed-column export, label/blank-spread,
provider-response wiring, profile, focus, zoom, and announcement regressions.
The full `make ci` retry passed lint, installed the pinned dependencies and
models (the Zenodo direct-download fallback succeeded), then failed the OCR
image smoke test: Paddle layout inference exited with illegal instruction
(code 132) under amd64 QEMU emulation. End-to-end CI remains unapproved.
No real-scan accuracy claim is made.

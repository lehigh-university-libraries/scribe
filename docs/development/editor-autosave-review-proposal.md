# Editor review: auto-save, flow editing, and fast review

Status: approved for implementation, 2026-11-26. Release approval still requires
the repository quality gates. Builds on the
[editor UX review](editor-ux-review.md) and the
[2-up/reorder implementation review](editor-2up-reorder-polish-proposal.md).

## Goal

Someone checking OCR should be able to open a page, read it against the image,
fix the few wrong words, and go to the next page. They should never press Save,
never lose a keystroke, and never be pulled out of the text by the editor. Power
users should be able to review a 300-page item from the keyboard.

## Method

This review follows three tasks through the current source: (1) correcting
text in the transcript pane, (2) reviewing many pages in sequence, and (3)
recovering from a crash, a closed tab, a network failure, or a second editor.
The code paths are `TranscriptPane.jsx`, `useInlineEditorBridge.js`,
`ScribeCompanionWindow.jsx`, `useEditorPersistence.js`,
`editor/sessionPersistence.ts`, `editor/session.js`, `editor/keyboard.ts`, the
`web/src/pages/editor.ts` shell, and the Go save path
(`connect_annotations.go` → `saveCanonicalAnnotationPage`). The findings come
from reading the code. Nothing here was measured in a browser, and the
performance points below are hypotheses to profile.

## Findings

### Saving and durability (highest risk)

| # | Finding | Evidence | Impact |
| --- | --- | --- | --- |
| S1 | Saving is manual only: Ctrl/Cmd+S, Ctrl+Enter in the transcript pane, Enter in the inline editor, or the leave dialog. There is no auto-save. | `useEditorPersistence.performSave` has no timer or idle trigger | Edits are lost whenever the person forgets to save, or `beforeunload` is bypassed (crash, OS kill, mobile tab discard). |
| S2 | The draft exists only in React memory. Nothing is written to IndexedDB or storage. | No storage use besides the Advanced toggle and theme | A renderer crash or closed laptop loses the whole draft, including unsaved pages in the session cache. |
| S3 | A save in progress blocks editing. `editingIsBlocked()` returns true while `saveInFlightRef` is set, `changeText` returns early, and the transcript inputs get `disabled={editorIsBusy}`. | `ScribeCompanionWindow.jsx:179`, `useInlineEditorBridge.js:69`, `TranscriptPane.jsx` | Keystrokes typed during a save are **dropped**, and a disabled input **loses focus**. This is tolerable for a rare manual save. Under auto-save it would break typing, so it must be fixed first. |
| S4 | A revision conflict stops work and asks for a manual reload ("Reload to rebase your draft, then save again"). The reducer can already rebase. | `useEditorPersistence.js` conflict branch, `rebaseSession` | Under auto-save every background save by another tab or job would interrupt the person. |
| S5 | A failed save (network, 5xx) only shows a status message. There is no retry or backoff, and no offline indicator. | `save-error` branch | A brief network drop leaves the page silently dirty until the next manual save. |
| S6 | Unsaved state is shown only as status text. There is no persistent "Saving… / Saved 12:04 / Offline, 3 changes queued" indicator. | Status messages are transient | People can't tell whether their work is safe, so they keep pressing Ctrl+S just in case. |

The persistence layer already has the right shape for auto-save. Its comments
note that "edits made while a save is in flight remain dirty".
`saveCachedEditorSessions` compares against the settled session after
acceptance, and the reducer keeps `saving` status through `edit`. The block in
S3 is a UI guard on top of a layer that already supports concurrent edits. It
is not a limit of the layer itself.

### Text editing flow

| # | Finding | Evidence | Impact |
| --- | --- | --- | --- |
| T1 | Every keystroke adds one undo entry, and `HISTORY_LIMIT = 100`. | `editSession` pushes a patch per `edit` | Undo walks back one character at a time and remembers only about 100 characters of typing, so a structural edit made a minute ago can't be undone. |
| T2 | Ctrl/Cmd+Z in a text field goes to the browser. `editorKeyboardCommand` returns `null` for editable targets, so the input's native undo handles it, not the reducer. | `keyboard.ts` | There are two undo histories that disagree. Native undo on a controlled React input is unreliable, and the reducer's undo can't be reached while typing. |
| T3 | Each keystroke records a `text-edit` operation. | `changeText` → `recordOperation('text-edit')` | The `scribe:edit-metrics` operation counts measure keystrokes, not edits. |
| T4 | Each keystroke runs `createPagePatch` over every item, with a deep `same` comparison. It also dispatches the whole page to Mirador's Redux store (`receiveAnnotation`), which re-renders the overlay. | `session.js`, `ScribeCompanionWindow.jsx:173` | Hypothesis: typing lags on pages with more than about 1,000 lines plus words. This needs profiling before any change. |
| T5 | Transcript rows are single-line `<input>`s with a fixed 32px height and no image of the line beside the text. Checking a row means looking across to the image on the left. | `TranscriptPane.jsx` | Most of a reviewer's time goes to these eye movements. Transkribus, eScriptorium, and ScribeAPI-style tools put a strip of the line image directly above its text. |
| T6 | There is no way to enter special characters (ſ, þ, ꝑ, combining macron, ⁊), even though the release adds Kraken CATMuS/McCATMuS medieval contexts. | — | Manuscript correctors have to switch to OS tools. |
| T7 | Enter in the inline (Edit-mode) editor saves the page, while Enter in the transcript pane moves to the next row. | Earlier review, kept for compatibility | Muscle memory differs by mode. With auto-save, the Enter-to-save binding is no longer needed. |
| T8 | No find/replace exists, and there is no "select next occurrence". | — | A systematic OCR error such as `rn`→`m` or long-s read as `f` has to be fixed by hand, line by line. |

### Reviewing many pages

| # | Finding | Evidence | Impact |
| --- | --- | --- | --- |
| R1 | Word and line confidence are dropped at the IIIF crosswalk. hOCR `x_wconf` and Kraken confidences are parsed (`hocr/parser.go`, `ocradapter`) but never reach the canonical annotation. | No `confidence` in `annotation_crosswalk.go` | Without this, the editor can't offer "jump to the next doubtful word", which is the single biggest speed-up for reviewing. |
| R2 | There is no reviewed/unreviewed state per line or per page. | — | Reviewers can't tell what they have already checked, and an item can't show "212 / 300 pages reviewed". |
| R3 | There is no keyboard shortcut for the next or previous page. Page turns use Mirador's toolbar, and nothing saves on a page turn. | No canvas-navigation command in `keyboard.ts` | Dirty pages build up in the session cache. They are never evicted, which is safe, but they are only saved through the leave dialog. |
| R4 | The shortcut legend lists 18 bindings but doesn't cover row navigation in the transcript pane (Enter/↑/↓) or reordering (Alt+↑/↓). There is also no `?` overlay. | `shortcutLegendEntries` | Power users can't find the fast paths. |

### Things that are already right (keep)

Keep these: revision-fenced CAS saves, the per-Canvas session cache that never
evicts dirty sessions, attempt-scoped progress, scoped bridge events, the
gesture guard, Transcript as the default mode, structural edits owned by the
RPCs, and the server-side baseline metric.

## Proposal

The phases are ordered by risk to people's work. Phases 1 and 2 are the
"reliable auto-save" ask. Phases 3 and 4 are the power-user ask. Each phase can
ship on its own.

### Phase 1: never lose a keystroke (client only)

1. **Edit while saving.** Remove `saveInFlightRef` and `status === 'saving'`
   from `editingIsBlocked` for text and geometry edits. Structural RPCs, reload,
   and reprocess stay blocked. Transcript and inline inputs are no longer
   `disabled` during a save. The reducer and `saveCachedEditorSessions` already
   keep later edits dirty. Add a reducer test with the sequence "edit → save-start
   → edit → saved", and check that the second edit stays in the draft and stays
   dirty.
2. **Coalesce typing into undo groups.** Consecutive `text-edit` patches on the
   same annotation merge into one history entry until the person pauses
   (about 1 s), moves to another row, or makes a non-text edit. `recordOperation`
   counts groups, not keystrokes, which fixes T3. Raise `HISTORY_LIMIT` to 200
   groups.
3. **One undo.** When the reducer has history, Ctrl/Cmd+Z and Shift+Z inside
   transcript and inline inputs go to the reducer (`preventDefault`), and the
   caret is restored afterwards. This gives one history instead of two (T2).
4. **Local draft journal.** Write each dirty session's `{basePage revision,
   PagePatch[] since base}` to IndexedDB, keyed by workspace + item image. Write
   on idle, at most every 2 s, and on `visibilitychange: hidden`. Clear the entry
   when a save is accepted. On load, if the journal's base revision matches the
   server revision, offer "Restore N unsaved changes from <time>". If the server
   has moved on, run the existing rebase, which marks conflicts as usual. Use
   patches, not full pages, to keep writes small. Unknown-property round-trip
   still goes through the IIIF JSON wrappers, because `structuredClone` is
   already compatible. Storage stays in the browser, so it adds no server or
   tenant surface. The journal is cleared on sign-out and limited to 7 days.

### Phase 2: auto-save

1. **Policy.** Auto-save a dirty Canvas after 1.5 s of no edits, and at most
   every 10 s while the person keeps typing. Also save straight away on page
   turn, on `visibilitychange: hidden`, before publish, and before reprocess
   (those two already save first). Only one save per Canvas runs at a time, and
   a new trigger during a save sets a "save again" flag. All of this lives in
   one `useAutoSave` hook on top of the existing `persistCachedSessions`. It adds
   no second persistence path.
2. **Failures.** On a network or 5xx error, retry with backoff
   (2, 4, 8 … 60 s) and show "Offline, changes kept locally". The Phase 1
   journal makes waiting safe. A 4xx validation error stops the retries and
   names the annotation that failed.
3. **Conflicts.** When the save comes back `aborted`, load the new server
   revision and rebase automatically. If the rebase has no conflicting IDs,
   save again without telling the person; they only see "Merged changes from
   another editor". Only a real overlap (`pendingRemoteIds` or `conflictIds`
   non-empty) pauses auto-save and shows the existing conflict presentation,
   with the affected rows highlighted in the transcript.
4. **Status indicator.** Show a persistent, `aria-live="polite"` chip in the
   header: *All changes saved · Saving… · Saved 12:04 · Offline, 3 changes
   kept locally · Conflict on 2 lines*. Edit metrics still go out per save,
   but the header shows a session total instead of a message after each save.
5. **Keybindings.** Ctrl/Cmd+S stays as "save now". Enter in the inline
   editor moves to the next row (T7), the same as the transcript pane. The
   browser suite's Enter-to-save assertions are updated.
6. **Server cost.** Each save rewrites the page and `annotations` rows and
   reruns reconciliation and the baseline Levenshtein (pages up to 8 MiB). At
   the policy above, one person makes about 6 saves a minute at most. That is
   acceptable, but it needs to be confirmed by measuring p95 save latency on the
   largest fixture. If it is too slow, the server fix is to skip unchanged
   annotation rows inside the existing transaction. It is not a patch API,
   because AGENTS.md says to prefer one persistence path.
7. **Server reconciliation while typing.** A save may return a reconciled page
   with re-derived word IDs. The draft is rebased onto that page. The focused
   row's caret and focus must survive when the line ID is stable and word IDs
   change. A browser test types through an auto-save on a word-granularity line
   to check this.

### Phase 3: fast review

1. **Line image strip in the transcript pane** (T5). Show each row as a crop of
   its line image (a IIIF Image API region request at row height, lazy-loaded
   as it comes into view), with the text input directly below in a matching
   font size. Add a "compact" toggle that brings back the current text-only
   rows. Crops come from the item's own image service, so no new endpoint is
   needed.
2. **Confidence in canonical annotations** (R1). The crosswalk keeps provider
   word and line confidence on the `TextualBody` as a namespaced extension
   property (`scribe:confidence`, 0..1). It is derived OCR provenance: it is
   preserved by round-trips, never edited, and dropped from a body the person
   retypes. Providers without confidence (most LLMs) leave it out. This needs
   a decision recorded in `docs/architecture/decisions.md` and an update to
   `canonical-iiif.md`.
3. **Review navigation.** `F8` / `Shift+F8` jumps to the next or previous
   low-confidence word (threshold set per workspace, default 0.8) or, when no
   confidence exists, the next unreviewed line. The row focuses and the image
   pans with the existing ensure-visible logic. Low-confidence words get a
   subtle underline in the transcript and the overlay.
4. **Reviewed state.** Moving past a row marks it reviewed (a local draft edit
   saved like any other change), and so does `Ctrl/Cmd+Enter`. Pages show
   *reviewed / total lines*. "Mark page reviewed and go to the next page"
   (`Ctrl/Cmd+Shift+Enter`) saves, then turns the page. Whether reviewed state
   belongs in the canonical page or in a separate review table is open
   question 2.
5. **Page navigation.** `Alt+PageDown` / `Alt+PageUp` (outside text fields,
   and also inside them) turns the page through Mirador's `setNextCanvas` /
   `setPreviousCanvas` after an immediate auto-save.

### Phase 4: correction power tools

1. **Special-character palette** (T6). A small popover (`Ctrl/Cmd+.`) with
   per-context character sets (CATMuS: ſ ꝑ ꝓ ꝗ ⁊ ̄ ꝰ; Latin; German blackletter)
   and recently used characters. The sets come from the processing context's
   registered capabilities, so the editor never hard-codes model knowledge.
2. **Find and replace on the page** (T8). `Ctrl/Cmd+F` opens find within the
   transcript, with match highlights on the image. Replace-all is one undo group
   and one metrics operation. Replacing across pages is out of scope (it would
   be a backend operation).
3. **Shortcut overlay.** `?` opens a grouped cheat sheet built from the same
   `shortcutLegendEntries`, which gain the transcript row and reorder bindings
   (R4).

### Performance (alongside Phase 1)

Profile typing on a large fixture (2,000 lines plus words) before changing
anything. If T4 is confirmed: (a) for a text edit, compute the patch from the
single annotation that changed instead of diffing the whole page; (b) throttle
`receiveAnnotation` into Mirador to one animation frame, because the overlay
reads the reducer draft through the bridge anyway. Budget: under 16 ms per
keystroke on the fixture in CI Chromium.

## Out of scope

This proposal adds no real-time multi-user co-editing (CRDT/OT). Revision CAS
plus automatic rebase covers the realistic case of one editor and background
jobs. It adds no patch-based save RPC, and no per-line foreground
retranscription, which stays removed.

## Verification plan

- Vitest: reducer edits during a save, undo grouping, journal write, restore
  and expiry, the auto-save scheduler (fake timers: debounce, max interval,
  single in-flight save, retry backoff, conflict auto-merge versus pause), and
  keyboard routing for the new bindings.
- `make test-browser`: type continuously through three auto-saves without
  losing characters or focus; kill and reopen the page and restore the draft; a
  second tab saves an unrelated line and the first auto-merges; a second tab
  saves the same line and the first shows a conflict; go offline, edit, come
  back online, and confirm the edits save; F8 review navigation; the line-strip
  crops' requests stay within the workspace image service.
- Go: crosswalk confidence round-trip, retyped-body confidence removal, and p95
  save latency on the largest fixture.
- `make ci` as the definition of done for each phase. The docs to update are
  `mirador-plugin.md`, `editor-ux-review.md`, `canonical-iiif.md`, and
  `decisions.md` (confidence).

## Approved decisions

Auto-save is always on. Reviewed state belongs in a separate table. Provider
confidence may be retained in canonical annotation bodies. Browser drafts may
remain recoverable for seven days, with a storage budget below 500 MB. The
work need not ship in phases. Enter moves to the next row in Edit mode.

## Implementation evidence and limits

The implementation reuses the existing revision-fenced full-page save path.
Focused persistence tests exercise delayed saves with continued typing,
transient retry/backoff, validation rejection, and automatic conflict rebasing.
History tests cover grouped typing, focus boundaries, undo/redo through word-ID
reconciliation, and typing during normalization.
The browser suite exercises IndexedDB persistence, scope isolation, lossless
extension numbers, cleanup, and mounted editor focus/navigation.

Review markers use a separate table and fingerprints of complete canonical
lines. A changed line becomes unreviewed; unrelated line corrections retain
markers. The mutation checks the current page revision and workspace inside a
transaction, including quota admission. Native line annotations are the review
unit. The character palette comes from read-only processing-context metadata derived
from the server’s registered provider/model capabilities. The browser contains
no model-name logic. Failed review markers queue for retry; subsequent changes
to a queued line’s text or geometry invalidate that marker.

The local journal admits at most 450 MB of conservatively accounted serialized
records across scopes and tabs, reserving headroom below the requested 500 MB.
Browser database bookkeeping, image caches, and browser process memory are not
controlled by this budget; an exact physical-disk ceiling cannot be promised by
IndexedDB. Quota failures remain visible and never evict another live draft.
Each tab owns its journal record, so a successful save in one tab cannot erase
another tab’s draft. Expired entries are not restored and are removed during
reads and writes.
Storage is asynchronous, so a crash before the latest journal transaction
commits can still lose that interval's changes.

The 12,000-annotation reducer benchmark (2,000 lines and 10,000 words) measured
18.8 ms median and 29.2 ms p95 on the development runner. It checks bounded
history storage; it is not browser typing or server-save latency evidence.
A subsequent 100-edit Node profile after composing grouped patches directly
and avoiding patches in dirty checks measured 3.3 ms median and 9.8 ms p95.
These are reducer timings, not end-to-end browser input or server-save latency.
Mirador projection updates are limited to one animation frame. Representative
end-to-end browser and server measurements are still required for latency claims.

Completion validation on 2026-11-30 passed 196 plugin tests, 233 web tests,
focused Go race tests against MariaDB, frontend builds, lint, security scans,
strict documentation, generated contracts, and the real Connect-backed Chromium
suite (17 passed, no skips). Gosec and both npm audits report zero findings. Chromium coverage includes independent journal
writers, quota rejection without draft eviction, seven-day expiry, and typing
through three delayed saves that regenerate word IDs. Correction-tool coverage
checks F8 navigation in canonical column order, find-next selection, replace-all
undo, and insertion from the server-provided palette.

The full repository contract was attempted again but the pinned AMD64
segmentor image smoke build exited 132 (illegal instruction) under QEMU on
this ARM64 runner. This work is not release-approved until every
required gate passes.

## Ponytail audit

The implementation keeps the existing save/rebase path, native IndexedDB,
HTML controls, and no new dependencies. Recovery now happens in the existing
bootstrap instead of maintaining a second restoration loop. Sign-out advances
a journal generation so older open tabs cannot repopulate cleared drafts.

The wider repository scan found these optional cuts; they are outside this
editor change and were not applied:

- `delete:` unused `CalculateFileHash`; remove it and its two exclusive imports. `internal/utils/files.go`.
- `yagni:` `scribePath` delegates to `workspaceAwarePath` for one caller; call the existing helper directly. `web/src/api/http.ts`.
- `stdlib:` `CalculateDataHash` can use `sha256.Sum256` instead of a streaming hash. `internal/utils/files.go`.

Net: approximately 22 lines and zero dependencies could be removed separately.

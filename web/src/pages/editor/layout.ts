import { html, setHTML } from "../../lib/util";

export function renderEditorLayout(app: HTMLElement): void {
  setHTML(app, html`
    <main class="flex h-dvh min-h-0 w-screen flex-col overflow-hidden bg-background text-foreground">
      <header class="relative z-40 flex flex-none flex-wrap items-center justify-between gap-2 border-b border-border bg-background/95 px-4 py-2">
        <div class="flex flex-wrap items-center gap-4">
          <a id="brand-nav" href="/" class="text-lg font-bold tracking-tight">Scribe</a>
          <nav class="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
            <button id="home-nav" class="inline-flex items-center gap-2 rounded-md border bg-background px-3 py-2 text-sm font-medium text-foreground shadow-xs transition hover:bg-accent hover:text-accent-foreground disabled:pointer-events-none disabled:opacity-50">Home</button>
            <label for="reprocess-context" class="sr-only">Processing context for reprocessing</label>
            <select id="reprocess-context" aria-label="Processing context for reprocessing" title="Choose a document type, transcription model, and line segmentation method. Page regions uses layout detection before finding lines." class="h-9 max-w-56 rounded-md border border-input bg-background px-2 text-sm text-foreground shadow-xs" disabled>
              <option value="0">Current context</option>
            </select>
            <details id="reprocess-menu" class="relative" name="reprocess-actions">
              <summary class="inline-flex cursor-pointer list-none items-center gap-2 rounded-md border bg-background px-3 py-2 text-sm font-medium text-foreground shadow-xs transition hover:bg-accent hover:text-accent-foreground">Reprocess ▾</summary>
              <div class="absolute left-0 top-full z-50 mt-1 grid min-w-64 gap-0.5 rounded-md border border-border bg-card p-1 shadow-lg">
                <button id="retranscribe-nav" type="button" class="flex w-full items-center rounded px-3 py-1.5 text-left text-sm hover:bg-accent hover:text-accent-foreground disabled:pointer-events-none disabled:opacity-50" title="Keep the current lines and transcribe every line again with the selected context. Pending edits are saved first.">Retranscribe lines</button>
                <button id="reprocess-nav" type="button" class="flex w-full items-center rounded px-3 py-1.5 text-left text-sm hover:bg-accent hover:text-accent-foreground disabled:pointer-events-none disabled:opacity-50" title="Re-segment the whole page and transcribe every line again with the selected context. Pending edits are saved first.">Reprocess page</button>
                <button id="reprocess-all-nav" type="button" class="hidden w-full items-center rounded px-3 py-1.5 text-left text-sm hover:bg-accent hover:text-accent-foreground disabled:pointer-events-none disabled:opacity-50" title="Re-segment and transcribe every page in this item. Pending edits are saved first.">Reprocess all pages</button>
              </div>
            </details>
            <button id="ground-truth-nav" class="rounded-md border px-3 py-2 text-sm text-foreground" type="button">Ground truth…</button>
            <a id="editor-source" class="hidden rounded-md border px-3 py-2 text-sm text-foreground" target="_blank" rel="noopener noreferrer">Open repository item ↗</a>
          </nav>
        </div>
        <div class="ml-auto text-right">
          <h1 id="editor-item-title" class="text-xl font-bold">Editor</h1>
          <p id="editor-meta" class="text-xs text-muted-foreground"></p>
          <p id="editor-edit-metrics" role="status" aria-live="polite" class="mt-1 text-xs text-muted-foreground"></p>
          <p id="editor-transcription-status" role="status" aria-live="polite" class="mt-1 text-xs text-destructive"></p>
        </div>
      </header>
      <section class="relative min-h-0 flex-1 overflow-hidden">
        <div id="editor-batch-banner" role="status" aria-live="polite" class="hidden pointer-events-none absolute inset-x-0 top-0 z-40 px-4 py-4">
          <div class="mx-auto flex max-w-6xl items-start justify-between gap-4 rounded-lg border border-destructive/30 bg-background/95 px-4 py-3 shadow-2xl backdrop-blur">
            <div>
              <p id="editor-batch-banner-title" class="text-sm font-semibold text-destructive"></p>
              <p id="editor-batch-banner-detail" class="mt-1 text-sm text-destructive/80"></p>
            </div>
          </div>
        </div>
        <div id="mirador-viewer" class="h-full min-h-0 w-full"></div>
      </section>
      <div id="leave-dialog" role="dialog" aria-modal="true" aria-labelledby="leave-dialog-title" class="hidden fixed inset-0 z-50 items-center justify-center bg-foreground/20">
        <div class="w-full max-w-md rounded-lg border border-border bg-card p-6 text-card-foreground shadow-2xl">
          <h2 id="leave-dialog-title" class="text-lg font-semibold">Leave editor?</h2>
          <p class="mt-2 text-sm text-muted-foreground">You have unsaved changes. Save before returning home?</p>
          <div class="mt-5 flex justify-end gap-2">
            <button type="button" id="leave-cancel" class="inline-flex items-center gap-2 rounded-md border bg-background px-3.5 py-2 text-sm font-medium text-foreground shadow-xs transition hover:bg-accent hover:text-accent-foreground disabled:pointer-events-none disabled:opacity-50">Cancel</button>
            <button type="button" id="leave-discard" class="inline-flex items-center gap-2 rounded-md border bg-background px-3.5 py-2 text-sm font-medium text-destructive shadow-xs transition hover:bg-destructive/10 disabled:pointer-events-none disabled:opacity-50">Discard</button>
            <button type="button" id="leave-save" class="inline-flex items-center gap-2 rounded-md bg-primary px-3.5 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary/90 disabled:pointer-events-none disabled:opacity-50">Save</button>
          </div>
        </div>
      </div>
    </main>
  `);
}

import { useEffect } from 'react';
import { readDraft } from '../editor/draftJournal';
import { createEditorSession, editSession, rebaseSession, sessionIsDirty } from '../editor/session';

/** @typedef {import('../types/scribe').EditorSessionAction} EditorSessionAction */
/** @typedef {import('../types/scribe').EditorSessionCache} EditorSessionCache */
/** @typedef {import('../types/scribe').IIIFAnnotationPage} IIIFAnnotationPage */
/** @typedef {import('../types/scribe').ScribeAdapterFactory} ScribeAdapterFactory */
/** @typedef {import('../types/scribe').ScribeAdapterLike} ScribeAdapterLike */

/**
 * Loads one canonical page exactly once per active Canvas. The caller retains
 * session-cache ownership; this hook owns only the asynchronous bootstrap
 * lifecycle and stale-response fence.
 *
 * @param {Object} options
 * @param {ScribeAdapterFactory | null | undefined} options.adapterFactory
 * @param {string} options.canvasId
 * @param {(canvasId: string, action: EditorSessionAction) => EditorSessionCache} options.dispatchSessionForCanvas
 * @param {{ current: boolean }} options.didInitialSnapRef
 * @param {{ current: string }} options.loadedCanvasRef
 * @param {(canvasId: string) => ScribeAdapterLike} options.requireAdapter
 * @param {(canvasId: string, pageId: string, page: IIIFAnnotationPage) => unknown} options.receiveAnnotation
 * @param {(id: string) => void} options.setFocusedWordAnnotationId
 * @param {(message: string) => void} options.setStatusMessage
 */
export function useAnnotationBootstrap({
  adapterFactory,
  canvasId,
  didInitialSnapRef,
  dispatchSessionForCanvas,
  loadedCanvasRef,
  receiveAnnotation,
  requireAdapter,
  setFocusedWordAnnotationId,
  setStatusMessage,
}) {
  useEffect(() => {
    let cancelled = false;
    let settled = false;

    async function bootstrapPage() {
      if (!adapterFactory || !canvasId || loadedCanvasRef.current === canvasId) return;
      loadedCanvasRef.current = canvasId;
      dispatchSessionForCanvas(canvasId, { type: 'load-start' });

      try {
        const adapter = requireAdapter(canvasId);
        const snapshot = await adapter.loadSnapshot();
        let stored = null;
        let recoveryError = '';
        if (adapter.draftScope) {
          try { stored = await readDraft(`${adapter.draftScope}:${canvasId}`); }
          catch { recoveryError = 'Local recovery unavailable. Keep this tab open until changes are saved.'; }
        }
        if (cancelled) return;
        const cache = dispatchSessionForCanvas(canvasId, {
          page: snapshot.page,
          revision: snapshot.revision,
          type: 'loaded',
        });
        let draft = cache.sessions.get(canvasId)?.draftPage || snapshot.page;
        if (stored && !sessionIsDirty(cache.sessions.get(canvasId))) {
          const restored = rebaseSession(editSession(createEditorSession(stored.basePage, stored.revision), stored.page), snapshot.page, snapshot.revision);
          dispatchSessionForCanvas(canvasId, { type: 'restore', session: restored });
          draft = restored.draftPage || snapshot.page;
        }
        settled = true;
        if (!snapshot.page.id) throw new Error('The annotation service returned a page without an ID.');
        receiveAnnotation(canvasId, snapshot.page.id, draft);
        setStatusMessage(recoveryError || (stored ? 'Recovered unsaved browser draft.' : ''));
        setFocusedWordAnnotationId('');
        didInitialSnapRef.current = false;
      } catch (error) {
        loadedCanvasRef.current = '';
        if (!cancelled) {
          const message = error instanceof Error ? error.message : 'Failed to load annotations.';
          dispatchSessionForCanvas(canvasId, { error: message, type: 'load-error' });
          setStatusMessage(message);
        }
      }
    }

    void bootstrapPage();
    return () => {
      cancelled = true;
      if (!settled && loadedCanvasRef.current === canvasId) {
        loadedCanvasRef.current = '';
      }
    };
  }, [
    adapterFactory,
    canvasId,
    didInitialSnapRef,
    dispatchSessionForCanvas,
    loadedCanvasRef,
    receiveAnnotation,
    setFocusedWordAnnotationId,
    setStatusMessage,
  ]);
}

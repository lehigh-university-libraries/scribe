import { useEffect, useRef, useState } from 'react';
import { sessionIsDirty } from '../editor/session';
import { writeDraft } from '../editor/draftJournal';
import {
  dirtyEditorSessions,
  editorSessionForCanvas,
} from '../editor/sessionCache';
import { saveCachedEditorSessions } from '../editor/sessionPersistence';
import { annotationCanvasId } from '../utils/iiif';

/** @typedef {import('../types/scribe').AnnotationCorrectionMetric} AnnotationCorrectionMetric */
/** @typedef {import('../types/scribe').EditorSessionAction} EditorSessionAction */
/** @typedef {import('../types/scribe').EditorSessionCache} EditorSessionCache */
/** @typedef {import('../types/scribe').IIIFAnnotation} IIIFAnnotation */
/** @typedef {import('../types/scribe').IIIFAnnotationPage} IIIFAnnotationPage */
/** @typedef {import('../types/scribe').ScribeAdapterFactory} ScribeAdapterFactory */
/** @typedef {import('../types/scribe').ScribeAdapterLike} ScribeAdapterLike */

/**
 * Owns save/reload orchestration for the per-Canvas session cache. Canonical
 * session reduction remains in the reducer; this hook only sequences adapter
 * I/O and maps failures back to reducer actions and accessible status text.
 *
 * @param {Object} options
 * @param {ScribeAdapterFactory | null | undefined} options.adapterFactory
 * @param {string} options.canvasId
 * @param {(canvasId: string, action: EditorSessionAction) => EditorSessionCache} options.dispatchSessionForCanvas
 * @param {(canvasId?: string) => boolean} options.editingIsBlocked
 * @param {(canvasId: string, saved: { basePage: IIIFAnnotationPage | null, correction: AnnotationCorrectionMetric | null, revision: string, savedPage: IIIFAnnotationPage | null }) => string} [options.onSaved] Returns a summary appended to the success message.
 * @param {{ current: boolean }} options.saveInFlightRef
 * @param {IIIFAnnotation | null} options.selectedAnnotation
 * @param {{ current: EditorSessionCache }} options.sessionCacheRef
 * @param {(busy: boolean) => void} options.setOperationBusy
 * @param {(message: string) => void} options.setStatusMessage
 * @param {(page: IIIFAnnotationPage | null | undefined, canvasId: string) => Promise<void>} options.syncPage
 */
export function useEditorPersistence({
  adapterFactory,
  canvasId,
  dispatchSessionForCanvas,
  editingIsBlocked,
  onSaved,
  saveInFlightRef,
  selectedAnnotation,
  sessionCacheRef,
  setOperationBusy,
  setStatusMessage,
  syncPage,
}) {
  const [persistenceStatus, setPersistenceStatus] = useState('');
  const journal = useRef(/** @type {Map<string, import('../types/scribe').EditorSession>} */ (new Map()));
  const journalBusy = useRef(false);
  const latestJournal = useRef(async () => {});
  latestJournal.current = async () => {
    if (journalBusy.current) return;
    journalBusy.current = true;
    try {
      for (const [id, session] of sessionCacheRef.current.sessions) {
        const scope = adapterFactory?.(id)?.draftScope;
        if (!scope || (!session.revision || session.status === 'loading') || journal.current.get(id) === session) continue;
        await writeDraft(`${scope}:${id}`, session);
        journal.current.set(id, session);
      }
    } catch {
      setStatusMessage('Local recovery unavailable. Keep this tab open until changes are saved.');
    } finally { journalBusy.current = false; }
  };
  useEffect(() => {
    const timer = window.setInterval(() => { void latestJournal.current(); }, 1000);
    const hidden = () => { if (document.visibilityState === 'hidden') void latestJournal.current(); };
    document.addEventListener('visibilitychange', hidden);
    return () => { window.clearInterval(timer); document.removeEventListener('visibilitychange', hidden); };
  }, [adapterFactory, canvasId, sessionCacheRef, dispatchSessionForCanvas]);
  const rejectedDrafts = useRef(/** @type {Map<string, IIIFAnnotationPage | null>} */ (new Map()));
  const autoSave = useRef({ retryAt: 0, failures: 0, changedAt: 0, startedAt: 0, drafts: /** @type {unknown[]} */ ([]) });
  const savePromise = useRef(/** @type {Promise<import('../editor/sessionPersistence').SaveCachedEditorSessionsResult> | null} */ (null));
  const latestSave = useRef(() => persistCachedSessions());
  latestSave.current = async () => {
    const targetCanvasIds = dirtyEditorSessions(sessionCacheRef.current)
      .filter(({ canvasId: id, session }) => !session.pendingRemoteIds.length && session.status !== 'conflict'
        && rejectedDrafts.current.get(id) !== session.draftPage)
      .map(({ canvasId: id }) => id);
    if (!targetCanvasIds.length) return { error: null, failedCanvasId: '', ok: true, remainingCanvasIds: [], snapshots: new Map() };
    return persistCachedSessions({ targetCanvasIds });
  };
  useEffect(() => {
    const flush = () => {
      const dirty = dirtyEditorSessions(sessionCacheRef.current);
      if (!saveInFlightRef.current && dirty.length) void latestSave.current();
    };
    const timer = window.setInterval(() => {
      const state = autoSave.current;
      const dirty = dirtyEditorSessions(sessionCacheRef.current);
      const drafts = dirty.map(({ session }) => session.draftPage);
      const now = Date.now();
      if (drafts.length !== state.drafts.length || drafts.some((draft, index) => draft !== state.drafts[index])) {
        state.drafts = drafts;
        state.changedAt = now;
        if (!state.startedAt) state.startedAt = now;
      }
      if (!dirty.length) { state.startedAt = 0; return; }
      if (now >= state.retryAt && (now - state.changedAt >= 1500 || now - state.startedAt >= 10000)) flush();
    }, 250);
    const visibility = () => { if (document.visibilityState === 'hidden') flush(); };
    document.addEventListener('visibilitychange', visibility);
    window.addEventListener('online', flush);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', visibility);
      window.removeEventListener('online', flush);
    };
  }, [saveInFlightRef, sessionCacheRef]);
  useEffect(() => {
    if (!saveInFlightRef.current) void latestSave.current();
  }, [canvasId]);
  function blockedSaveResult(message = 'A save is already in progress.') {
    setStatusMessage(message);
    return {
      error: new Error(message),
      failedCanvasId: '',
      ok: false,
      remainingCanvasIds: dirtyEditorSessions(sessionCacheRef.current)
        .map(({ canvasId: dirtyCanvasId }) => dirtyCanvasId),
      snapshots: new Map(),
    };
  }

  /**
   * @param {{ requireAllClean?: boolean, successMessage?: string, targetCanvasIds?: string[] }} [options]
   */
  async function persistCachedSessions(options = {}) {
    while (savePromise.current) {
      const previous = await savePromise.current;
      if (previous.error) return previous;
    }
    const request = runPersistCachedSessions(options);
    savePromise.current = request;
    try { return await request; }
    finally { if (savePromise.current === request) savePromise.current = null; }
  }

  /**
   * @param {{ requireAllClean?: boolean, successMessage?: string, targetCanvasIds?: string[] }} [options]
   * @returns {Promise<import('../editor/sessionPersistence').SaveCachedEditorSessionsResult>}
   */
  async function runPersistCachedSessions({
    requireAllClean = false,
    successMessage = 'Saved page.',
    targetCanvasIds,
  } = {}) {
    const factory = adapterFactory;
    if (!factory) return blockedSaveResult('The annotation adapter is unavailable.');
    if (saveInFlightRef.current) return blockedSaveResult();
    if (editingIsBlocked()) {
      return blockedSaveResult('Finish the current editor operation before saving.');
    }

    saveInFlightRef.current = true;
    const requestedCanvasIds = targetCanvasIds?.length
      ? [...targetCanvasIds]
      : dirtyEditorSessions(sessionCacheRef.current).map(({ canvasId: dirtyCanvasId }) => dirtyCanvasId);
    const savingCanvasIds = requestedCanvasIds.filter((targetCanvasId) => (
      sessionIsDirty(editorSessionForCanvas(sessionCacheRef.current, targetCanvasId))
    ));
    if (savingCanvasIds.length) setPersistenceStatus('Saving…');
    /** @type {string[]} */
    const savedSummaries = [];
    setStatusMessage(savingCanvasIds.length > 0
      ? (requireAllClean ? 'Saving all page changes...' : 'Saving page changes...')
      : successMessage);
    try {
      const result = await saveCachedEditorSessions({
        acceptSaved: (targetCanvasId, action) => {
          // The base page must be read before the reducer adopts the saved
          // page as the new base, otherwise the diff is always empty.
          const basePage = editorSessionForCanvas(sessionCacheRef.current, targetCanvasId).basePage;
          dispatchSessionForCanvas(targetCanvasId, action);
          if (!onSaved) return;
          const summary = onSaved(targetCanvasId, {
            basePage,
            correction: action.correction ?? null,
            revision: String(action.revision || ''),
            savedPage: action.page,
          });
          if (summary) savedSummaries.push(summary);
        },
        adapterFactory: factory,
        beginSave: (targetCanvasId) => {
          dispatchSessionForCanvas(targetCanvasId, { type: 'save-start' });
        },
        canvasIds: targetCanvasIds,
        getCache: () => sessionCacheRef.current,
        requireAllClean,
        syncPage,
      });

      const resultError = /** @type {(Error & { code?: unknown, cause?: { code?: unknown } }) | null | undefined} */ (result.error);
      const code = String(resultError?.code || resultError?.cause?.code || '').toLowerCase();
      const conflict = resultError?.name === 'RevisionConflict' || code === 'aborted' || code === '10';
      if (result.ok) {
        setPersistenceStatus('All changes saved');
        Object.assign(autoSave.current, { failures: 0, retryAt: 0, startedAt: 0 });
        setStatusMessage(savedSummaries.length > 0
          ? `${successMessage.replace(/\.$/, '')}: ${savedSummaries.join('; ')}.`
          : successMessage);
      } else if (conflict) {
        setPersistenceStatus('Merging server changes…');
        if (result.failedCanvasId) {
          const snapshot = await factory(result.failedCanvasId)?.loadSnapshot();
          if (snapshot) {
            const cache = dispatchSessionForCanvas(result.failedCanvasId, { ...snapshot, type: 'loaded' });
            const merged = editorSessionForCanvas(cache, result.failedCanvasId);
            if (merged.pendingRemoteIds.length) dispatchSessionForCanvas(result.failedCanvasId, { type: 'save-conflict', error: 'Overlapping changes need review before saving.' });
            if (merged.pendingRemoteIds.length) setPersistenceStatus(`Conflict on ${merged.pendingRemoteIds.length} annotations`);
            await syncPage(merged.draftPage, result.failedCanvasId);
            setStatusMessage(merged.pendingRemoteIds.length
              ? `Conflict on ${merged.pendingRemoteIds.length} annotations. Review overlapping changes before saving.`
              : 'Merged changes from another editor. Saving…');
          }
        }
      } else if (result.error) {
        const state = autoSave.current;
        state.failures += 1;
        state.retryAt = Date.now() + Math.min(60000, 2000 * 2 ** Math.min(state.failures - 1, 5));
        const rejected = ['invalid_argument', '3', 'permission_denied', '7', 'unauthenticated', '16', 'not_found', '5', 'failed_precondition', '9'].includes(code);
        if (rejected && result.failedCanvasId) {
          rejectedDrafts.current.set(result.failedCanvasId, editorSessionForCanvas(sessionCacheRef.current, result.failedCanvasId).draftPage);
          state.retryAt = 0;
        }
        setPersistenceStatus(rejected ? 'Save rejected. Correct the draft before saving again.' : 'Offline or save unavailable · Retrying');
        const message = result.error.message || 'Save failed.';
        if (result.failedCanvasId) {
          dispatchSessionForCanvas(result.failedCanvasId, { error: message, type: 'save-error' });
        }
        setStatusMessage(rejected ? message : 'Offline or save unavailable. Retrying…');
      } else {
        setPersistenceStatus('Newer edits queued for auto-save');
        setStatusMessage('Newer edits remain queued for auto-save. You can keep typing.');
      }
      return result;
    } catch (error) {
      const state = autoSave.current;
      state.failures += 1;
      state.retryAt = Date.now() + Math.min(60000, 2000 * 2 ** Math.min(state.failures - 1, 5));
      setPersistenceStatus('Offline or save unavailable · Retrying');
      const message = error instanceof Error ? error.message : 'Save failed.';
      savingCanvasIds.forEach((targetCanvasId) => {
        dispatchSessionForCanvas(targetCanvasId, { error: message, type: 'save-error' });
      });
      setStatusMessage(message);
      return blockedSaveResult(message);
    } finally {
      saveInFlightRef.current = false;
    }
  }

  async function performSave() {
    const targetCanvasId = canvasId || annotationCanvasId(selectedAnnotation);
    const targetSession = editorSessionForCanvas(sessionCacheRef.current, targetCanvasId);
    if (!targetCanvasId || !targetSession.draftPage) return false;

    const result = await persistCachedSessions({ targetCanvasIds: [targetCanvasId] });
    if (!result.ok) return false;
    return result.snapshots.get(targetCanvasId) || {
      page: targetSession.draftPage,
      revision: targetSession.revision,
    };
  }

  async function performSaveAllDirty() {
    return persistCachedSessions({
      requireAllClean: true,
      successMessage: 'All page changes saved.',
    });
  }

  async function handleSave() {
    await performSave();
  }

  async function reloadAnnotations(
    adapter = adapterFactory?.(canvasId),
    targetCanvasId = canvasId,
  ) {
    if (!adapter || !targetCanvasId || saveInFlightRef.current || editingIsBlocked(targetCanvasId)) return false;
    dispatchSessionForCanvas(targetCanvasId, { type: 'load-start' });
    setOperationBusy(true);
    setStatusMessage('Reloading server updates...');
    try {
      const snapshot = await adapter.loadSnapshot();
      const nextCache = dispatchSessionForCanvas(targetCanvasId, {
        page: snapshot.page,
        revision: snapshot.revision,
        type: 'loaded',
      });
      const nextSession = editorSessionForCanvas(nextCache, targetCanvasId);
      await syncPage(nextSession.draftPage || snapshot.page, targetCanvasId);
      setStatusMessage(sessionIsDirty(nextSession)
        ? 'Server updates loaded; your unsaved edits were preserved.'
        : 'Server updates loaded.');
      return true;
    } catch (error) {
      const message = error instanceof Error ? error.message : 'Reload failed.';
      dispatchSessionForCanvas(targetCanvasId, { error: message, type: 'load-error' });
      setStatusMessage(message);
      return false;
    } finally {
      setOperationBusy(false);
    }
  }

  return {
    persistenceStatus,
    handleSave,
    performSave,
    performSaveAllDirty,
    persistCachedSessions,
    reloadAnnotations,
  };
}

// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useEditorPersistence } from './useEditorPersistence';
import { createEditorSessionCache, editorSessionCacheReducer } from '../editor/sessionCache';
globalThis.IS_REACT_ACT_ENVIRONMENT = true;
const canvasId = 'canvas-1';
const page = (one = 'one', two = 'two') => ({ id: 'page-1', type: 'AnnotationPage', items: [
  { id: 'line-1', type: 'Annotation', body: [{ type: 'TextualBody', value: one }] },
  { id: 'line-2', type: 'Annotation', body: [{ type: 'TextualBody', value: two }] },
] });
let root;
let container;
afterEach(async () => {
  await act(async () => root?.unmount()); container?.remove(); vi.useRealTimers();
});
async function mount(adapter) {
  vi.useFakeTimers();
  const cache = { current: createEditorSessionCache(canvasId, page(), '1') };
  const busy = vi.fn();
  const status = vi.fn();
  let api;
  const flight = { current: false };
  const dispatch = (id, action) => (cache.current = editorSessionCacheReducer(cache.current, { ...action, canvasId: id }));
  function Fixture() {
    api = useEditorPersistence({ adapterFactory: () => adapter, canvasId, dispatchSessionForCanvas: dispatch,
      editingIsBlocked: () => false, saveInFlightRef: flight, selectedAnnotation: null,
      sessionCacheRef: cache, setOperationBusy: busy, setStatusMessage: status, syncPage: vi.fn() });
    return null;
  }
  container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container);
  await act(async () => root.render(<Fixture />));
  return { api, busy, cache, dispatch, status };
}
const advance = async (ms) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
describe('always-on editor persistence', () => {
  it('waits for idle, keeps typing enabled during a save, then saves newer edits', async () => {
    let finish;
    const adapter = { savePage: vi.fn().mockImplementationOnce((submitted) => new Promise((resolve) => {
      finish = () => resolve({ page: submitted, revision: '2' });
    })).mockImplementation(async (submitted) => ({ page: submitted, revision: '3' })) };
    const fixture = await mount(adapter);
    fixture.dispatch(canvasId, { type: 'edit', page: page('first') });
    await advance(1500); expect(adapter.savePage).not.toHaveBeenCalled();
    await advance(250); expect(adapter.savePage).toHaveBeenCalledOnce(); expect(fixture.busy).not.toHaveBeenCalled();
    fixture.dispatch(canvasId, { type: 'edit', page: page('second') });
    await act(async () => finish());
    expect(fixture.cache.current.sessions.get(canvasId).dirty).toBe(true);
    expect(fixture.cache.current.sessions.get(canvasId).draftPage.items[0].body[0].value).toBe('second');
    await advance(2000); expect(adapter.savePage).toHaveBeenCalledTimes(2);
    expect(fixture.cache.current.sessions.get(canvasId).dirty).toBe(false);
  });
  it('backs off transient failures and stops retrying invalid drafts', async () => {
    const adapter = { savePage: vi.fn().mockRejectedValueOnce(new Error('network'))
      .mockRejectedValue(Object.assign(new Error('invalid'), { code: 'invalid_argument' })) };
    const fixture = await mount(adapter);
    fixture.dispatch(canvasId, { type: 'edit', page: page('changed') });
    await advance(1750); expect(adapter.savePage).toHaveBeenCalledTimes(1);
    await advance(1750); expect(adapter.savePage).toHaveBeenCalledTimes(1);
    await advance(250); expect(adapter.savePage).toHaveBeenCalledTimes(2);
    await advance(60000); expect(adapter.savePage).toHaveBeenCalledTimes(2);
    expect(fixture.cache.current.sessions.get(canvasId).dirty).toBe(true);
  });
  it('rebases a conflict and saves unrelated edits without manual reload', async () => {
    const adapter = { loadSnapshot: vi.fn(async () => ({ page: page('one', 'remote'), revision: '2' })),
      savePage: vi.fn().mockRejectedValueOnce(Object.assign(new Error('conflict'), { code: 'aborted' }))
        .mockImplementation(async (submitted) => ({ page: submitted, revision: '3' })) };
    const fixture = await mount(adapter);
    fixture.dispatch(canvasId, { type: 'edit', page: page('local') });
    await advance(4000); expect(adapter.savePage).toHaveBeenCalledTimes(2);
    expect(fixture.cache.current.sessions.get(canvasId).draftPage).toEqual(page('local', 'remote'));
    expect(fixture.cache.current.sessions.get(canvasId).dirty).toBe(false);
  });
  it('pauses on overlapping conflicts', async () => {
    const adapter = { loadSnapshot: vi.fn(async () => ({ page: page('remote'), revision: '2' })),
      savePage: vi.fn().mockRejectedValue(Object.assign(new Error('conflict'), { code: 'aborted' })) };
    const fixture = await mount(adapter);
    fixture.dispatch(canvasId, { type: 'edit', page: page('local') });
    await advance(60000); expect(adapter.savePage).toHaveBeenCalledOnce();
    expect(fixture.cache.current.sessions.get(canvasId).pendingRemoteIds).toEqual(['line-1']);
  });
});

it('continues saving other Canvases when one has overlapping remote changes', async () => {
  const adapter = {
    loadSnapshot: vi.fn(async () => ({ page: page('remote'), revision: '2' })),
    savePage: vi.fn().mockRejectedValueOnce(Object.assign(new Error('conflict'), { code: 'aborted' }))
      .mockImplementation(async (submitted) => ({ page: submitted, revision: '2' })),
  };
  const fixture = await mount(adapter);
  fixture.dispatch(canvasId, { type: 'edit', page: page('local') });
  fixture.dispatch('canvas-2', { type: 'reset', page: page(), revision: '1' });
  fixture.dispatch('canvas-2', { type: 'edit', page: page('second Canvas edit') });
  await advance(5000);
  expect(fixture.cache.current.sessions.get(canvasId).pendingRemoteIds).toEqual(['line-1']);
  expect(fixture.cache.current.sessions.get('canvas-2').dirty).toBe(false);
  expect(adapter.savePage).toHaveBeenCalledTimes(2);
});

import { expect, it } from 'vitest';
import { createEditorSession, editorSessionReducer, undoSession } from './session';

it('keeps grouped history small on a 2,000-line, 10,000-word page', () => {
  const items = Array.from({ length: 2000 }, (_, line) => [
    { id: `line-${line}`, type: 'Annotation', textGranularity: 'line', body: [{ type: 'TextualBody', value: 'five words on this line' }] },
    ...Array.from({ length: 5 }, (_, word) => ({ id: `word-${line}-${word}`, type: 'Annotation', textGranularity: 'word', body: [{ type: 'TextualBody', value: 'word' }] })),
  ]).flat();
  const base = { id: 'page', type: 'AnnotationPage', items };
  let session = createEditorSession(base, '1');
  const timings = [];
  for (let key = 0; key < 30; key++) {
    const next = { ...base, items: [{ ...items[0], body: [{ type: 'TextualBody', value: `correction ${key}` }] }, ...items.slice(1)] };
    const start = performance.now();
    session = editorSessionReducer(session, { type: 'edit', page: next, typing: { key: 'line-0', time: key * 100 } });
    timings.push(performance.now() - start);
  }
  timings.sort((a, b) => a - b);
  console.info(`12,000-annotation reducer: median ${timings[15].toFixed(1)}ms, p95 ${timings[28].toFixed(1)}ms`);
  expect(session.undoStack).toHaveLength(1);
  expect(JSON.stringify(session.undoStack).length).toBeLessThan(10000);
  expect(undoSession(session).draftPage).toEqual(base);
});

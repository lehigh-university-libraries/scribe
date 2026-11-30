import { expect, it } from 'vitest';
import { annotationConfidence, confidenceProperty, nextReviewAnnotation } from './review';
const line = (id, confidence) => ({ id, type: 'Annotation', textGranularity: 'line', body: [{ type: 'TextualBody', value: id, ...(confidence === undefined ? {} : { [confidenceProperty]: confidence }) }] });
it('cycles doubtful lines in both directions and skips reviewed lines', () => {
  const page = { items: [line('a', .1), line('b', .9), line('c', .3)] };
  expect(nextReviewAnnotation(page, '', [], -1).id).toBe('c');
  expect(nextReviewAnnotation(page, '', [], 1).id).toBe('a');
  expect(nextReviewAnnotation(page, 'a', [], 1).id).toBe('c');
  expect(nextReviewAnnotation(page, '', ['a', 'c'], 1)).toBeUndefined();
  expect(nextReviewAnnotation({ items: [line('a', .9)] }, '', [], 1)).toBeUndefined();
});
it('uses unreviewed rows only when confidence is absent and validates provenance', () => {
  expect(nextReviewAnnotation({ items: [line('a'), line('b')] }, '', ['a'], 1).id).toBe('b');
  expect(annotationConfidence(line('a', 0))).toBe(0);
  expect(annotationConfidence(line('a', NaN))).toBeUndefined();
  expect(annotationConfidence(line('a', 2))).toBeUndefined();
});
it('follows canonical transcript order across columns and manual reordering', () => {
  const page = { items: [
    { ...line('z-first', .1), target: 'https://example.test/canvas#xywh=0,50,100,10' },
    { ...line('y-second', .1), target: 'https://example.test/canvas#xywh=0,70,100,10' },
    { ...line('a-last', .1), target: 'https://example.test/canvas#xywh=200,50,100,10' },
  ] };
  expect(nextReviewAnnotation(page, 'z-first', [], 1).id).toBe('y-second');
  expect(nextReviewAnnotation(page, '', [], -1).id).toBe('a-last');
});
it('uses line confidence when derived words have no score', () => {
  const native = { ...line('native', .2), target: 'https://example.test/canvas#xywh=0,0,100,20' };
  const word = { ...line('word'), textGranularity: 'word', target: 'https://example.test/canvas#xywh=10,2,30,10' };
  expect(nextReviewAnnotation({ items: [native, word] }, '', [], 1).id).toBe('native');
});

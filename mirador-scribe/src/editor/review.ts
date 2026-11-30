import { transcriptRowsInPageOrder, isWordAnnotation } from '../utils/iiif';
import type { IIIFAnnotation, IIIFAnnotationPage } from '../types/scribe';

export const confidenceProperty = 'https://github.com/lehigh-university-libraries/scribe/ns#confidence';
export function annotationConfidence(annotation: IIIFAnnotation): number | undefined {
  for (const body of Array.isArray(annotation.body) ? annotation.body : [annotation.body]) {
    const value = body && typeof body === 'object' ? body[confidenceProperty] : undefined;
    if (typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 1) return value;
  }
  return undefined;
}

/** Canonical row order, words before line fallback, and no fallback for confident OCR. */
export function nextReviewAnnotation(page: IIIFAnnotationPage | null, selectedId: string, reviewedIds: string[], direction: number, threshold = .8): IIIFAnnotation | undefined {
  const rows = transcriptRowsInPageOrder(page);
  const hasConfidence = (page?.items || []).some((annotation) => annotationConfidence(annotation) !== undefined);
  const candidates = rows.flatMap((row) => {
    if (reviewedIds.includes(row.lead?.id || row.id || '')) return [];
    if (!hasConfidence) return [row.lead || row.fields[0]];
    const words = row.fields.filter(isWordAnnotation);
    return (words.some((word) => annotationConfidence(word) !== undefined) ? words : [row.lead || row.fields[0]])
      .filter((annotation) => (annotationConfidence(annotation) ?? 1) < threshold);
  });
  const current = candidates.findIndex((annotation) => annotation.id === selectedId);
  const index = current < 0 ? (direction > 0 ? 0 : candidates.length - 1)
    : (current + direction + candidates.length) % candidates.length;
  return candidates[index];
}

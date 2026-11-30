import { describe, expect, it } from 'vitest';
import { draftBudgetBytes, draftRetentionMs, retainedDraftBytes } from './draftJournal';
describe('local draft retention', () => {
  it('counts live drafts across scopes, expires at seven days, and leaves quota headroom', () => {
    const now = draftRetentionMs + 1000;
    expect(retainedDraftBytes([
      { bytes: 10, savedAt: now }, { bytes: 20, savedAt: 1001 }, { bytes: 30, savedAt: 1000 },
    ], now)).toBe(30);
    expect(draftBudgetBytes).toBeLessThan(500 * 1000 * 1000);
  });
});

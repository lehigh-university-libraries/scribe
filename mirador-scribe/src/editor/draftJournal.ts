import type { EditorSession, IIIFAnnotationPage } from '../types/scribe';
import { createPagePatch, applyPagePatch } from './session';
import { stringifyIIIFJSON } from '../utils/json';

export const draftRetentionMs = 7 * 24 * 60 * 60 * 1000;
// Leave substantial headroom for IndexedDB's implementation overhead.
export const draftBudgetBytes = 450 * 1000 * 1000;
const generationKey = '__generation';
let journalGeneration = '';
// Reloads keep their own journal; duplicated/new tabs get an independent writer.
const navigation = typeof performance !== 'undefined' ? performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming | undefined : undefined;
let journalOwner: string = crypto.randomUUID();
try {
  if (navigation?.type === 'reload') journalOwner = sessionStorage.getItem('scribe-draft-writer') || journalOwner;
  sessionStorage.setItem('scribe-draft-writer', journalOwner);
} catch { /* IndexedDB remains usable when sessionStorage is disabled. */ }
interface DraftRecord {
  key: string;
  scope: string;
  savedAt: number;
  bytes: number;
  basePage: IIIFAnnotationPage;
  patch: ReturnType<typeof createPagePatch>;
  revision: string;
}

function database(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open('scribe-editor-drafts', 1);
    request.onupgradeneeded = () => {
      request.result.createObjectStore('drafts', { keyPath: 'key' });
      request.result.createObjectStore('usage', { keyPath: 'key' });
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

/** Called after authentication; old open tabs cannot resume writes after sign-out. */
export async function startDraftJournal(): Promise<void> {
  const db = await database();
  try {
    journalGeneration = await new Promise<string>((resolve, reject) => {
      const request = db.transaction('usage').objectStore('usage').get(generationKey);
      request.onsuccess = () => resolve(request.result?.generation || '');
      request.onerror = () => reject(request.error);
    });
  } finally { db.close(); }
}

export function retainedDraftBytes(records: Pick<DraftRecord, 'savedAt' | 'bytes'>[], now = Date.now()): number {
  return records.filter((record) => now - record.savedAt < draftRetentionMs)
    .reduce((total, record) => total + record.bytes, 0);
}

/** One read/write transaction serializes budget admission across tabs. Never evict a live draft. */
export async function writeDraft(scope: string, session: EditorSession, owner = journalOwner): Promise<void> {
  if (!session.basePage || !session.draftPage) return;
  const key = JSON.stringify([scope, owner]);
  const record = session.dirty ? {
    key, scope, savedAt: Date.now(), basePage: session.basePage,
    revision: session.revision, patch: createPagePatch(session.basePage, session.draftPage), bytes: 0,
  } : null;
  if (record) {
    const encoded = stringifyIIIFJSON(record);
    record.bytes = Math.max(new Blob([encoded]).size, encoded.length * 2) + key.length * 2 + 4096;
  }
  const db = await database();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(['drafts', 'usage'], 'readwrite');
      const store = tx.objectStore('drafts');
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error || new Error('Local draft storage is full. Save before closing this tab.'));
      const usage = tx.objectStore('usage');
      const request = usage.getAll();
      request.onsuccess = () => {
        const records: (DraftRecord & { generation?: string })[] = request.result;
        if ((records.find((entry) => entry.key === generationKey)?.generation || '') !== journalGeneration) { tx.abort(); return; }
        records.filter((entry) => Date.now() - entry.savedAt >= draftRetentionMs)
          .filter((entry) => entry.key !== generationKey)
          .forEach((entry) => { store.delete(entry.key); usage.delete(entry.key); });
        if (!record) { store.delete(key); usage.delete(key); return; }
        if (retainedDraftBytes(records.filter((entry) => entry.key !== key)) + record.bytes > draftBudgetBytes) {
          tx.abort(); return;
        }
        store.put(record);
        usage.put({ key, scope, savedAt: record.savedAt, bytes: record.bytes });
      };
    });
  } finally { db.close(); }
}

export async function readDraft(scope: string, owner = journalOwner): Promise<{ page: IIIFAnnotationPage; basePage: IIIFAnnotationPage; revision: string } | null> {
  const db = await database();
  try {
    return await new Promise((resolve, reject) => {
      const tx = db.transaction(['drafts', 'usage'], 'readwrite');
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error);
      const metadata = tx.objectStore('usage').getAll();
      metadata.onsuccess = () => {
        const entries: DraftRecord[] = metadata.result;
        const candidates = entries.filter((entry) => (entry.scope || entry.key) === scope && Date.now() - entry.savedAt < draftRetentionMs);
        const selected = candidates.find((entry) => entry.key === JSON.stringify([scope, owner]))
          || candidates.sort((a, b) => b.savedAt - a.savedAt)[0];
        // Expiry is enforced on reads too, including pages with no new edits.
        for (const entry of entries) {
          if (entry.key !== generationKey && Date.now() - entry.savedAt >= draftRetentionMs) {
            tx.objectStore('drafts').delete(entry.key); tx.objectStore('usage').delete(entry.key);
          }
        }
        if (!selected) { resolve(null); return; }
        const request = tx.objectStore('drafts').get(selected.key);
        request.onsuccess = () => {
          const record: DraftRecord | undefined = request.result;
          resolve(record ? { page: applyPagePatch(record.basePage, record.patch, 'forward'),
            basePage: record.basePage, revision: record.revision } : null);
        };
      };
    });
  } finally { db.close(); }
}

export async function clearDrafts(): Promise<void> {
  const db = await database();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(['drafts', 'usage'], 'readwrite');
      tx.objectStore('drafts').clear();
      tx.objectStore('usage').clear();
      tx.objectStore('usage').put({ key: generationKey, generation: crypto.randomUUID(), savedAt: Date.now(), bytes: 0 });
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error);
    });
  } finally { db.close(); }
}

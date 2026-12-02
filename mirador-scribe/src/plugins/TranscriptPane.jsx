import { annotationConfidence } from '../editor/review';
import { annotationBBox, annotationText, groupAnnotationsForEditor, spreadRegionForBBox } from '../utils/iiif';
import { useEffect, useMemo, useRef, useState } from 'react';
import { scribeTheme } from '../theme';
export const TRANSCRIPT_FONT_FAMILY = '"IBM Plex Sans", "Helvetica Neue", sans-serif';
export const TRANSCRIPT_FONT_SIZE_PX = 15;
const TRANSCRIPT_ROW_MIN_HEIGHT_PX = 32;

/** @typedef {import('../types/scribe').IIIFAnnotation} IIIFAnnotation */
/** @typedef {{ id: string, text: string, selected: boolean }} TranscriptRow */
/** @param {{ canvasId: string, windowId: string, transcriptRows: TranscriptRow[], paneWidth: number,
 * editorIsBusy: boolean, transcriptInputRefs: import('react').MutableRefObject<Map<string, HTMLInputElement>>,
 * onFindChange?: (text: string) => void,
 * page: import('../types/scribe').IIIFAnnotationPage | null, imageService?: string, characters?: string[], reviewedIds?: string[],
 * regions: { id: string, label: string, bbox: import('../types/scribe').ImageBBox }[],
 * fitRegionId: string, onFitRegion: (id: string) => void,
 * focusTranscriptRow: (index: number, direction: number) => void }} props */
export function TranscriptPane({ canvasId, windowId, transcriptRows, paneWidth, editorIsBusy, transcriptInputRefs, focusTranscriptRow, regions, fitRegionId, onFitRegion, page, imageService = '', characters = [], reviewedIds = [], onFindChange = () => {} }) {
  const [compact, setCompact] = useState(false);
  const [find, setFind] = useState('');
  const matchCursor = useRef({ row: '', offset: -1 });
  const reviewRows = useMemo(() => new Map(groupAnnotationsForEditor(page).map((row) => [row.id, row])), [page]);
  const [replacement, setReplacement] = useState('');
  const [showFind, setShowFind] = useState(false);
  const [recentCharacters, setRecentCharacters] = useState(/** @type {string[]} */ ([]));
  const palette = useRef(/** @type {HTMLDetailsElement | null} */ (null));
  const findInput = useRef(/** @type {HTMLInputElement | null} */ (null));
  const pane = useRef(/** @type {HTMLElement | null} */ (null));
  const annotations = useMemo(() => new Map((page?.items || []).map((item) => [item.id, item])), [page]);
  useEffect(() => {
    /** @param {KeyboardEvent} event */
    const keydown = (event) => {
      if (!(event.ctrlKey || event.metaKey) || !pane.current?.contains(document.activeElement)) return;
      if (event.key === '.') {
        event.preventDefault();
        if (palette.current) { palette.current.open = true; palette.current.querySelector('button')?.focus(); }
        return;
      }
      if (event.key.toLowerCase() !== 'f') return;
      event.preventDefault(); setShowFind(true);
      window.setTimeout(() => findInput.current?.focus(), 0);
    };
    window.addEventListener('keydown', keydown);
    return () => window.removeEventListener('keydown', keydown);
  }, []);
  const [selectedIds, setSelectedIds] = useState(/** @type {string[]} */ ([]));
  const [announcement, setAnnouncement] = useState('');
  const regionByLine = useMemo(() => new Map((page?.items || []).map((annotation) => [annotation.id,
    spreadRegionForBBox(regions, annotationBBox(annotation)) || null,
  ])), [page, regions]);
  const anchorId = useRef('');
  const dragging = useRef(/** @type {string[]} */ ([]));
  /** @param {string[]} annotationIds @param {boolean} reviewed @param {boolean} [nextPage] */
  function review(annotationIds, reviewed, nextPage = false) {
    document.dispatchEvent(new CustomEvent('scribe:review-lines', { detail: { canvasId, windowId, annotationIds, reviewed, nextPage } }));
  }
  /** @param {string[]} ids @param {string} targetId */
  function reorder(ids, targetId, after = false) {
    if (editorIsBusy || !ids.length || ids.includes(targetId)) return;
    if (regions.length === 2 && ids.some((id) => regionByLine.get(id)?.id !== regionByLine.get(targetId)?.id)) {
      setAnnouncement('Reorder within a page. Page membership follows the image.');
      return;
    }
    document.dispatchEvent(new CustomEvent('scribe:reorder-lines', { detail: { canvasId, windowId, annotationIds: ids, targetId, after } }));
    // The session bridge announces only accepted history edits.
  }
  /** @param {import('react').KeyboardEvent<HTMLElement>} event @param {number} index */
  function moveByKey(event, index) {
    if (!event.altKey || !['ArrowUp', 'ArrowDown'].includes(event.key)) return false;
    event.preventDefault(); event.stopPropagation();
    const row = transcriptRows[index];
    const previous = transcriptRows[index - 1];
    const next = transcriptRows[index + 1];
    if (event.key === 'ArrowUp' && previous) reorder([row.id], previous.id);
    if (event.key === 'ArrowDown' && next) reorder([row.id], next.id, true);
    return true;
  }
  return (
        <section
          ref={pane}
          aria-label="Transcript"
          data-scribe-interactive="true"
          data-scribe-transcript-pane="true"
          style={{
            background: scribeTheme.surface,
            borderLeft: `1px solid ${scribeTheme.border}`,
            boxShadow: `-8px 0 20px ${scribeTheme.shadowSoft}`,
            boxSizing: 'border-box',
            height: '100%',
            overflowY: 'auto',
            pointerEvents: 'auto',
            position: 'absolute',
            right: 0,
            top: 0,
            width: paneWidth,
            zIndex: 210,
          }}
        >
          {regions.length === 2 ? <div role="group" aria-label="Fit image" style={{ display: 'flex', gap: 4, padding: 8 }}>
            <button type="button" aria-pressed={fitRegionId === 'spread'} onClick={() => onFitRegion('spread')}>Fit spread</button>
            {regions.map((region) => <button key={region.id} type="button" aria-pressed={fitRegionId === region.id}
              onClick={() => onFitRegion(region.id)}>Fit {region.label.toLowerCase()}</button>)}
          </div> : null}
          <p style={{ margin: 8, fontSize: 12 }}>Drag a line grip to reorder. Alt+↑/↓ moves a line. Shift-click grips to select a range.</p>
          <label><input type="checkbox" checked={compact} onChange={(event) => setCompact(event.target.checked)} />Compact transcript</label>
          <p aria-live="polite">{transcriptRows.filter((row) => reviewedIds.includes(row.id)).length} / {transcriptRows.length} lines reviewed</p>
          <button type="button" disabled={editorIsBusy || !transcriptRows.length} onClick={() => review(transcriptRows.map((row) => row.id), true, true)}>Mark page reviewed and continue</button>
          <button type="button" onClick={() => setShowFind(!showFind)}>Find and replace</button>
          {showFind ? <div role="group" aria-label="Find and replace on page">
            <input ref={findInput} aria-label="Find text" maxLength={10000} value={find} onChange={(event) => { setFind(event.target.value); onFindChange(event.target.value); matchCursor.current = { row: '', offset: -1 }; }} />
            <input aria-label="Replace with" maxLength={10000} value={replacement} onChange={(event) => setReplacement(event.target.value)} />
            <button type="button" disabled={!find || editorIsBusy} onClick={() => {
              document.dispatchEvent(new CustomEvent('scribe:replace-text', { detail: { canvasId, windowId, find, replacement } }));
            }}>Replace all on page</button>
            <button type="button" disabled={!find} onClick={() => {
              const matches = transcriptRows.flatMap((row) => {
                const result = []; let offset = row.text.indexOf(find);
                while (offset >= 0) { result.push({ row: row.id, offset }); offset = row.text.indexOf(find, offset + find.length); }
                return result;
              });
              const current = matches.findIndex((match) => match.row === matchCursor.current.row && match.offset === matchCursor.current.offset);
              const next = matches[(current + 1) % matches.length];
              if (!next) return;
              matchCursor.current = next;
              dispatchOverlaySelection({ id: next.row, isWord: false }, windowId, canvasId, 'transcript');
              requestAnimationFrame(() => {
                const input = transcriptInputRefs.current.get(next.row);
                input?.focus(); input?.setSelectionRange(next.offset, next.offset + find.length);
              });
            }}>Next match</button>
            <span>{find ? transcriptRows.reduce((count, row) => count + row.text.split(find).length - 1, 0) : 0} matches</span>
          </div> : null}
          <details ref={palette}><summary>Special characters</summary><div role="group" aria-label="Special characters">
            {[...new Set([...recentCharacters, ...characters])].map((character) => <button key={character} type="button"
              aria-label={`Insert ${character}`} onMouseDown={(event) => event.preventDefault()}
              onClick={() => {
                const row = transcriptRows.find((candidate) => candidate.selected);
                const input = row && transcriptInputRefs.current.get(row.id);
                if (!row || !input || editorIsBusy) return;
                setRecentCharacters((recent) => [character, ...recent.filter((value) => value !== character)].slice(0, 8));
                const start = input.selectionStart ?? row.text.length;
                const end = input.selectionEnd ?? start;
                document.dispatchEvent(new CustomEvent('scribe:inline-change-text', { detail: {
                  canvasId, windowId, annotationId: row.id, text: row.text.slice(0, start) + character + row.text.slice(end), selectionStart: start + character.length,
                } }));
                window.requestAnimationFrame(() => { input.focus(); input.setSelectionRange(start + character.length, start + character.length); });
              }}>{character}</button>)}
          </div></details>
          <span role="status" style={{ position: 'absolute', width: 1, height: 1, overflow: 'hidden' }}>{announcement}</span>
          {transcriptRows.length === 0 ? (
            <p
              style={{
                color: scribeTheme.mutedForeground,
                fontFamily: '"IBM Plex Sans", "Helvetica Neue", sans-serif',
                fontSize: 13,
                margin: 0,
                padding: 16,
              }}
            >
              No transcribed lines on this page.
            </p>
          ) : null}
          {transcriptRows.map((row, index) => {
            const rowHeight = TRANSCRIPT_ROW_MIN_HEIGHT_PX;
            const region = regionByLine.get(row.id);
            const annotation = annotations.get(row.id);
            const box = annotationBBox(annotation);
            const [x, y, width, height] = [box.x, box.y, box.w, box.h].map(Math.round);
            const crop = !compact && imageService && width > 0 && height > 0
              ? `${imageService.replace(/\/$/, '')}/${[x, y, width, height].join(',')}/!${Math.min(800, width)},${Math.min(80, height)}/0/default.jpg` : '';
            const heading = region && (index === 0 || regionByLine.get(transcriptRows[index - 1].id)?.id !== region.id) ? region.label : '';
            return (
              <div key={row.id}>
              {heading ? <h3 style={{ margin: 0, padding: '12px 10px 4px', fontSize: 13 }}>{heading}</h3> : null}
              {crop ? <img src={crop} alt={`Image of line ${index + 1}`} loading="lazy" referrerPolicy="no-referrer" style={{ display: 'block', maxWidth: '100%', maxHeight: 80, marginLeft: 28 }} /> : null}
              <div style={{ display: 'flex', alignItems: 'center', background: selectedIds.includes(row.id) ? scribeTheme.selected : undefined }}
                onDragOver={(event) => { if (!editorIsBusy && dragging.current.length) event.preventDefault(); }}
                onDrop={(event) => { event.preventDefault(); const bounds = event.currentTarget.getBoundingClientRect(); reorder(dragging.current, row.id, event.clientY > bounds.top + bounds.height / 2); dragging.current = []; }}>
              <button type="button" draggable={!editorIsBusy} disabled={editorIsBusy}
                aria-label={`Reorder line ${index + 1}`} aria-pressed={selectedIds.includes(row.id)}
                aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown"
                onClick={(event) => {
                  const anchor = transcriptRows.findIndex((candidate) => candidate.id === anchorId.current);
                  setSelectedIds(event.shiftKey && anchor >= 0
                    ? transcriptRows.slice(Math.min(anchor, index), Math.max(anchor, index) + 1).map((candidate) => candidate.id)
                    : [row.id]);
                  if (!event.shiftKey) anchorId.current = row.id;
                }}
                onDragStart={(event) => {
                  dragging.current = selectedIds.includes(row.id) ? selectedIds : [row.id];
                  event.dataTransfer.effectAllowed = 'move';
                  event.dataTransfer.setData('text/plain', row.id);
                }} onDragEnd={() => { dragging.current = []; }}
                onKeyDown={(event) => moveByKey(event, index)}
                style={{ cursor: 'grab', border: 0, color: scribeTheme.mutedForeground, background: 'transparent', minWidth: 28, minHeight: TRANSCRIPT_ROW_MIN_HEIGHT_PX }}>⠿</button>
              <input
                aria-label={`Transcript line ${index + 1}: ${row.text || 'empty text'}`}
                data-scribe-transcript-row={row.id}
                disabled={editorIsBusy}
                key={row.id}
                ref={(node) => {
                  if (node) transcriptInputRefs.current.set(row.id, node);
                  else transcriptInputRefs.current.delete(row.id);
                }}
                value={row.text}
                onBlur={() => document.dispatchEvent(new CustomEvent('scribe:end-typing', { detail: { canvasId, windowId } }))}
                onFocus={() => {
                  if (row.selected) return;
                  dispatchOverlaySelection({ id: row.id, isWord: false }, windowId, canvasId, 'transcript');
                }}
                onChange={(event) => {
                  if (editorIsBusy) return;
                  document.dispatchEvent(new CustomEvent('scribe:inline-change-text', {
                    detail: {
                      annotationId: row.id,
                      canvasId,
                      selectionStart: event.target.selectionStart,
                      text: event.target.value,
                      windowId,
                    },
                  }));
                }}
                onKeyDown={(event) => {
                  if (editorIsBusy) return;
                  if (moveByKey(event, index)) return;
                  if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
                    event.preventDefault();
                    review(event.shiftKey ? transcriptRows.map((candidate) => candidate.id) : [row.id], true, event.shiftKey);
                    return;
                  }
                  if (event.key === 'Enter' || event.key === 'ArrowDown') {
                    event.preventDefault();
                    review([row.id], true);
                    focusTranscriptRow(index, 1);
                    return;
                  }
                  if (event.key === 'ArrowUp') {
                    event.preventDefault();
                    review([row.id], true);
                    focusTranscriptRow(index, -1);
                    return;
                  }
                  if (event.key === 'Tab') {
                    event.preventDefault();
                    review([row.id], true);
                    focusTranscriptRow(index, event.shiftKey ? -1 : 1);
                  }
                }}
                style={{
                  background: row.selected ? scribeTheme.selected : find && row.text.includes(find) ? scribeTheme.selected : 'transparent',
                  border: 0,
                  borderBottom: `1px solid ${scribeTheme.border}`,
                  borderLeft: `3px solid ${row.selected ? scribeTheme.word : 'transparent'}`,
                  boxSizing: 'border-box',
                  color: row.selected ? scribeTheme.selectedForeground : scribeTheme.foreground,
                  fontFamily: TRANSCRIPT_FONT_FAMILY,
                  fontSize: `${TRANSCRIPT_FONT_SIZE_PX}px`,
                  fontWeight: 500,
                  height: `${rowHeight}px`,
                  left: 0,
                  lineHeight: 1.1,
                  margin: 0,
                  outlineOffset: -2,
                  padding: '0 10px',
                  display: 'block',
                  position: 'relative',
                  flex: '1 1 auto',
                  minWidth: 0,
                  width: '100%',
                }}
              />
              <input type="checkbox" aria-label={`Line ${index + 1} reviewed`} checked={reviewedIds.includes(row.id)} disabled={editorIsBusy} onChange={(event) => review([row.id], event.target.checked)} />
              </div>
              <div aria-label={`Doubtful words in line ${index + 1}`} style={{ paddingLeft: 38, fontSize: 12 }}>
                {(reviewRows.get(row.id)?.fields || []).filter((word) => (annotationConfidence(word) ?? 1) < .8).map((word) => (
                  <button type="button" key={word.id} title={`OCR confidence ${Math.round((annotationConfidence(word) || 0) * 100)}%`}
                    style={{ background: 'transparent', border: 0, textDecoration: 'underline dotted', color: 'inherit' }}
                    onClick={() => document.dispatchEvent(new CustomEvent('scribe:select-annotation', { detail: { canvasId, windowId, annotationId: row.id, focusAnnotationId: word.id, overlayMode: 'transcript' } }))}>
                    {annotationText(word)}
                  </button>
                ))}
              </div>
              </div>
            );
          })}
        </section>
  );
}

/** @param {{ id: string, isWord: boolean }} target @param {string} windowId @param {string} canvasId @param {'transcript'} mode */
function dispatchOverlaySelection(target, windowId, canvasId, mode) {
  document.dispatchEvent(new CustomEvent('scribe:select-annotation', { detail: { annotationId: target.id, focusAnnotationId: '', canvasId, windowId, overlayMode: mode } }));
}

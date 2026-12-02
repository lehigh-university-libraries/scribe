import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { TranscriptPane } from './TranscriptPane';

describe('transcript line previews', () => {
  it.each([
    [331, 48, '!331,48'],
    [600, 120, '!600,80'],
    [1600, 160, '!800,80'],
  ])('bounds the preview for a %i × %i crop', (width, height, size) => {
    const html = renderToStaticMarkup(<TranscriptPane
      canvasId="https://example.org/canvas/1" windowId="window-1"
      transcriptRows={[{ id: 'line-1', text: 'A line', selected: false }]}
      paneWidth={800} editorIsBusy={false} transcriptInputRefs={{ current: new Map() }}
      focusTranscriptRow={() => {}} regions={[]} fitRegionId="" onFitRegion={() => {}}
      imageService="https://example.org/iiif/3/page/"
      page={{ id: 'page-1', type: 'AnnotationPage', items: [{
        id: 'line-1', type: 'Annotation', motivation: 'supplementing',
        target: `https://example.org/canvas/1#xywh=149,1088,${width},${height}`,
        body: { type: 'TextualBody', value: 'A line' },
      }] }}
    />);
    expect(html).toContain(`/149,1088,${width},${height}/${size}/0/default.jpg`);
  });
});

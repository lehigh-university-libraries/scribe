import ScribeAnnotationAdapter from './annotationAdapter/ScribeAnnotationAdapter';
import scribeMiradorPlugin from './plugins';

export { ScribeAnnotationAdapter };
export { clearDrafts, startDraftJournal } from './editor/draftJournal';

export const annotationAdapters = {
  ScribeAnnotationAdapter,
};

export default scribeMiradorPlugin;

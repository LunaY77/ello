export {
  apiHunksToSimpleHunks,
  buildFallbackHunkLines,
  buildFallbackSplitRows,
  computeDiffStats,
  computeGutterCh,
  countDiffRenderedLines,
  ELLO_PIERRE_UNSAFE_CSS,
  formatHunkHeader,
  hunksToUnifiedPatch,
  LARGE_DIFF_VIRTUALIZE_THRESHOLD,
  MAX_DIFF_WORD_LENGTH,
  normalizePatchPath,
  parsePatchToSimpleHunks,
  safeParsePierreFileDiff,
  singleHunkToPatch,
  type DiffTextSegment,
  type FallbackDiffLine,
  type SimpleDiffHunk,
  type SplitDiffRow,
} from './diff-model';
export {
  acquireDiffWorkerPool,
  canUseDiffWorkerPool,
  ELLO_DIFF_SHIKI_THEMES,
  getDiffWorkerPoolSnapshot,
  isPierreDiffsRuntimeSupported,
  releaseDiffWorkerPool,
  resetDiffWorkerPool,
  useDiffWorkerPool,
} from './diff-worker-pool';
export {
  DiffStats,
  PierreDiffViewer,
  type DiffHunkActions,
  type DiffViewMode,
  type PierreDiffViewerProps,
} from './PierreDiffViewer';
export { useDomTheme } from './use-dom-theme';

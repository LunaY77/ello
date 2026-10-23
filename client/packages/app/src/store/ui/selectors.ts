import { EMPTY_DRAFT } from './slices/drafts/initial-state';
import type { UiStore } from './store';

export const uiSelectors = {
  draft: (key: string) => (state: UiStore) => state.drafts[key] ?? EMPTY_DRAFT,
  draftParams: (connectionId: string) => (state: UiStore) =>
    state.draftParams[connectionId],
  draftCwd: (connectionId: string) => (state: UiStore) =>
    state.draftCwd[connectionId],
  expanded: (key: string) => (state: UiStore) => state.expanded[key],
  paletteOpen: (state: UiStore) => state.palette.open,
  dialog: (state: UiStore) => state.dialog,
};

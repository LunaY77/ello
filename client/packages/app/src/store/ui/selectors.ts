import { EMPTY_DRAFT } from './slices/drafts/initial-state';
import type { UiStore } from './store';

export const uiSelectors = {
  draft: (key: string) => (state: UiStore) => state.drafts[key] ?? EMPTY_DRAFT,
  expanded: (key: string) => (state: UiStore) => state.expanded[key],
  dialog: (state: UiStore) => state.dialog,
};

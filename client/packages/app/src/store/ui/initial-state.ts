import {
  initialDraftsState,
  type UiDraftsState,
} from './slices/drafts/initial-state';
import {
  initialOverlaysState,
  type UiOverlaysState,
} from './slices/overlays/initial-state';
import {
  initialViewState,
  type UiViewState,
} from './slices/view/initial-state';

/** 界面内存：不持久化。 */
export type UiState = UiDraftsState & UiViewState & UiOverlaysState;

export const initialState: UiState = {
  ...initialDraftsState,
  ...initialViewState,
  ...initialOverlaysState,
};

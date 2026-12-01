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
import {
  initialWorkbenchState,
  type UiWorkbenchState,
} from './slices/workbench/initial-state';

/** 界面内存：不持久化。 */
export type UiState = UiDraftsState &
  UiViewState &
  UiOverlaysState &
  UiWorkbenchState;

export const initialState: UiState = {
  ...initialDraftsState,
  ...initialViewState,
  ...initialOverlaysState,
  ...initialWorkbenchState,
};

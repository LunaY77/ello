import {
  initialAppearanceState,
  type PrefsAppearanceState,
} from './slices/appearance/initial-state';
import {
  initialHistoryState,
  type PrefsHistoryState,
} from './slices/history/initial-state';
import {
  initialLayoutState,
  type PrefsLayoutState,
} from './slices/layout/initial-state';

/** 界面偏好：全部 slice 的状态。 */
export type PrefsState = PrefsAppearanceState &
  PrefsLayoutState &
  PrefsHistoryState;

export const initialState: PrefsState = {
  ...initialAppearanceState,
  ...initialLayoutState,
  ...initialHistoryState,
};

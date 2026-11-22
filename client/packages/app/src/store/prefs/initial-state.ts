import {
  initialAppearanceState,
  type PrefsAppearanceState,
} from './slices/appearance/initial-state';
import {
  initialConnectionState,
  type PrefsConnectionState,
} from './slices/connection/initial-state';
import {
  initialLayoutState,
  type PrefsLayoutState,
} from './slices/layout/initial-state';

/** 界面偏好：全部 slice 的状态。 */
export type PrefsState = PrefsAppearanceState &
  PrefsLayoutState &
  PrefsConnectionState;

export const initialState: PrefsState = {
  ...initialAppearanceState,
  ...initialLayoutState,
  ...initialConnectionState,
};

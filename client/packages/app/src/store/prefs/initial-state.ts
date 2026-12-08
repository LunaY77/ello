import {
  initialAppearanceState,
  type PrefsAppearanceState,
} from './slices/appearance/initial-state';
import {
  initialComposerState,
  type PrefsComposerState,
} from './slices/composer/initial-state';
import {
  initialConnectionState,
  type PrefsConnectionState,
} from './slices/connection/initial-state';
import {
  initialLayoutState,
  type PrefsLayoutState,
} from './slices/layout/initial-state';
import {
  initialNotificationsState,
  type PrefsNotificationsState,
} from './slices/notifications/initial-state';
import {
  initialTerminalState,
  type PrefsTerminalState,
} from './slices/terminal/initial-state';

/** 界面偏好：全部 slice 的状态。 */
export type PrefsState = PrefsAppearanceState &
  PrefsComposerState &
  PrefsLayoutState &
  PrefsConnectionState &
  PrefsNotificationsState &
  PrefsTerminalState;

export const initialState: PrefsState = {
  ...initialAppearanceState,
  ...initialComposerState,
  ...initialLayoutState,
  ...initialConnectionState,
  ...initialNotificationsState,
  ...initialTerminalState,
};
